package dynamicgi

import (
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Track both sides of a move. For broad changes a rolling sweep gives
// better coverage than favoring any one of the affected regions.
type edits struct {
	points [8]mgl32.Vec3
	count  int
}

func (e *edits) add(p mgl32.Vec3) {
	if e.count > len(e.points) {
		return
	}
	for _, v := range e.points[:e.count] {
		if v == p {
			return
		}
	}
	if e.count < len(e.points) {
		e.points[e.count] = p
	}
	e.count++
}

func (s *Scene) changedRegions(lights []gfx.Light) (e edits) {
	for i := 0; i < max(len(lights), len(s.world.lamps)) && e.count <= len(e.points); i++ {
		if i < len(lights) && i < len(s.world.lamps) && lights[i] == s.world.lamps[i].Light {
			continue
		}
		if i < len(lights) {
			e.add(lights[i].Position)
		}
		if i < len(s.world.lamps) {
			e.add(s.world.lamps[i].Position)
		}
	}
	for i := 0; i < max(len(s.parts), len(s.staging)) && e.count <= len(e.points); i++ {
		if i < len(s.parts) && i < len(s.staging) && s.parts[i] == s.staging[i] {
			continue
		}
		if i < len(s.staging) {
			e.add(s.staging[i].Transform.Col(3).Vec3())
		}
		if i < len(s.parts) {
			e.add(s.parts[i].Transform.Col(3).Vec3())
		}
	}
	return
}

// The order is a permutation, so every sweep visits each probe exactly
// once. Reserve part of the first dispatch for the oldest work even when
// something moves every frame. A one-probe budget alternates priorities.
type probeQueue struct {
	order, scratch []uint32
	rank           []uint8
	dirty, fair    bool
}

func (q *probeQueue) init(n int) {
	if len(q.order) == n {
		return
	}
	q.order = make([]uint32, n)
	for i := range q.order {
		q.order[i] = uint32(i)
	}
	q.dirty = true
}

func (q *probeQueue) prioritize(g *Grid, e edits, budget int) {
	n := len(g.base)
	if e.count == 0 || e.count > len(e.points) || budget >= n {
		return
	}
	q.init(n)
	quota := budget - max(1, budget/4)
	if budget == 1 {
		q.fair = !q.fair
		if !q.fair {
			return
		}
		quota = 1
	}
	v := g.current
	var step mgl32.Vec3
	for axis, res := range v.Res {
		if res > 1 {
			step[axis] = float32(res-1) / (v.Max[axis] - v.Min[axis])
		}
	}
	q.rank = slices.Grow(q.rank[:0], n)[:n]
	for i, k := range q.order {
		pos := probe(v, int(k))
		best := float32(16)
		for _, p := range e.points[:e.count] {
			d := pos.Sub(p)
			delta := mgl32.Vec3{d[0] * step[0], d[1] * step[1], d[2] * step[2]}
			best = min(best, delta.LenSqr())
		}
		// Quarter-cell squared distance bins. Keep far probes in age order.
		q.rank[i] = uint8(min(float32(16), best*4))
	}
	q.scratch = slices.Grow(q.scratch[:0], n)[:n]
	used := 0
	for rank := uint8(0); rank < 16 && used < quota; rank++ {
		for j := range n {
			i := (g.next + j) % n
			if q.rank[i] != rank {
				continue
			}
			q.scratch[(g.next+used)%n] = q.order[i]
			q.rank[i] = math.MaxUint8
			used++
			if used == quota {
				break
			}
		}
	}
	if used == 0 {
		return
	}
	for j := range n {
		i := (g.next + j) % n
		if q.rank[i] != math.MaxUint8 {
			q.scratch[(g.next+used)%n] = q.order[i]
			used++
		}
	}
	if !slices.Equal(q.order, q.scratch) {
		q.order, q.scratch = q.scratch, q.order
		q.dirty = true
	}
}
