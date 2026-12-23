package render

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// WorldKey identifies an independently editable scenery layer in an XZ cell.
type WorldKey struct {
	X, Z  int64
	Layer uint8
}

// WorldFocus uses absolute metres. Prediction follows the velocity segment,
// including intermediate cells even at high speed.
type WorldFocus struct {
	Position, Velocity [3]float64
	Radius             int // square radius in cells
}

// CellSource is polled on the render thread. Acquire may start a background
// read on its first call and return ready=false until its resources exist.
// Release cancels pending reads as well as retiring owned GPU resources.
type CellSource interface {
	Acquire(WorldKey) (items []gfx.Instance, ready bool, err error)
	Release(WorldKey)
}

// CellBytes accounts for a working set of decoded assets and GPU payloads.
// A zero limit on either axis means unrestricted use of that pool.
type CellBytes struct {
	CPU, GPU uint64
}

// Reserve charges both pools together. On overflow or rejection neither changes.
func (used *CellBytes) Reserve(cost, limit CellBytes) bool {
	next := CellBytes{CPU: used.CPU + cost.CPU, GPU: used.GPU + cost.GPU}
	if next.CPU < used.CPU || next.GPU < used.GPU ||
		limit.CPU != 0 && next.CPU > limit.CPU || limit.GPU != 0 && next.GPU > limit.GPU {
		return false
	}
	*used = next
	return true
}

// CellCollisions receives one lifecycle event per populated, validated
// cell, independent of Append, visual LOD or rebasing. Instances are borrowed
// read-only, local to the absolute cell origin. UnloadCell must undo even a
// partially failed LoadCell. Callbacks run synchronously on the stream owner.
type CellCollisions interface {
	LoadCell(WorldKey, [3]float64, []gfx.Instance) error
	UnloadCell(WorldKey)
}

type WorldStreamConfig struct {
	Size            float64
	Lookahead       float64 // seconds
	Capacity, Polls int
	// Estimate gives per-cell reservations, including decoding and uploading.
	// Budget requires Estimate. Shared, permanently resident resources should
	// be deducted from the available budget once, outside the stream.
	Budget     CellBytes
	Estimate   func(WorldKey) CellBytes
	Collisions CellCollisions
	// Optional axis-aligned proxy geometry with bounds [-1,+1] on each axis.
	Proxy                gfx.MeshID
	Near, Far, GroupSize float32
}

type WorldStream struct {
	r          *Renderer
	source     CellSource
	cfg        WorldStreamConfig
	active     map[WorldKey]*worldChunk
	order      []WorldKey
	placements []CellPlacement
	last       []WorldFocus
	mask       uint64
	requested  int
	reserved   CellBytes
	replan     bool
	polling    []WorldKey
	attempted  map[WorldKey]uint64
	tick       uint64
}
type worldChunk struct {
	cell *StaticCell
}
type WorldStreamStats struct {
	Requested, Resident, Pending, Evicted, Polled int
	// Denied counts cells excluded by capacity or memory. Pending only
	// counts admitted cells so a bounded stream can reach a settled state.
	Denied   int
	Reserved CellBytes
}

func (r *Renderer) NewWorldStream(cfg WorldStreamConfig, src CellSource) (*WorldStream, error) {
	if src == nil || !(cfg.Size >= .01 && cfg.Size <= 1e6 && cfg.Lookahead >= 0 && cfg.Lookahead <= 60) || cfg.Capacity < 1 || cfg.Capacity > 65536 || cfg.Polls < 1 {
		return nil, errors.New("render: invalid cell stream settings")
	}
	if cfg.Proxy != 0 && !(cfg.Near > 0 && cfg.Far > cfg.Near && cfg.GroupSize > 0 && finite(cfg.Near, cfg.Far, cfg.GroupSize)) {
		return nil, errors.New("render: invalid cell proxy settings")
	}
	if cfg.Estimate == nil && cfg.Budget != (CellBytes{}) {
		return nil, errors.New("render: a cell budget requires an estimate")
	}
	return &WorldStream{r: r, cfg: cfg, source: src, active: make(map[WorldKey]*worldChunk), attempted: make(map[WorldKey]uint64)}, nil
}

// SetBudget also refreshes changed cost estimates on the next Update.
func (s *WorldStream) SetBudget(budget CellBytes) error {
	if s.cfg.Estimate == nil && budget != (CellBytes{}) {
		return errors.New("render: a cell budget requires an estimate")
	}
	s.cfg.Budget, s.replan = budget, true
	return nil
}

// Invalidate retires the old record and requests fresh data on the next update.
func (s *WorldStream) Invalidate(key WorldKey) {
	if chunk, ok := s.active[key]; ok {
		delete(s.active, key)
		delete(s.attempted, key)
		if chunk != nil && s.cfg.Collisions != nil && len(chunk.cell.levels[0].batch.instances) != 0 {
			s.cfg.Collisions.UnloadCell(key)
		}
		s.source.Release(key)
	}
}
func (s *WorldStream) Close() {
	for _, key := range s.order {
		s.Invalidate(key)
	}
	s.order, s.last, s.mask, s.requested = nil, nil, 0, 0
	s.reserved = CellBytes{}
	clear(s.placements)
	s.placements = nil
}

type cellRank struct{ step, distance int }

// Walking inside a cell does not change a non-predictive plan. Skip map
// building, sorting, estimates and cancellations during these frames.
func (s *WorldStream) samePlan(foci []WorldFocus) bool {
	if len(foci) != len(s.last) {
		return false
	}
	for i, f := range foci {
		last := s.last[i]
		if f == last {
			continue
		}
		if s.cfg.Lookahead != 0 || f.Radius != last.Radius {
			return false
		}
		for j := 0; j < 3; j += 2 {
			if !(math.Abs(f.Velocity[j]) <= math.MaxFloat64) ||
				math.Floor(f.Position[j]/s.cfg.Size) != math.Floor(last.Position[j]/s.cfg.Size) {
				return false
			}
		}
	}
	return true
}

func (a cellRank) compare(b cellRank) int {
	return cmp.Or(cmp.Compare(a.step, b.step), cmp.Compare(a.distance, b.distance))
}

func (s *WorldStream) plan(foci []WorldFocus, layers uint64) ([]WorldKey, error) {
	ranks := map[WorldKey]cellRank{}
	var keys []WorldKey
	// Bound work even for an invalid input containing many overlapping paths.
	remaining := 1 << 20
	for _, f := range foci {
		if f.Radius < 0 || f.Radius > 64 {
			return nil, errors.New("render: invalid streaming radius")
		}
		x, z := f.Position[0]/s.cfg.Size, f.Position[2]/s.cfg.Size
		dx, dz := f.Velocity[0]*s.cfg.Lookahead/s.cfg.Size, f.Velocity[2]*s.cfg.Lookahead/s.cfg.Size
		if !(math.Abs(x) < 1<<48 && math.Abs(z) < 1<<48 && math.Abs(dx) <= 4096 && math.Abs(dz) <= 4096) {
			return nil, errors.New("render: invalid streaming trajectory")
		}
		cx, cz := int64(math.Floor(x)), int64(math.Floor(z))
		endX, endZ := int64(math.Floor(x+dx)), int64(math.Floor(z+dz))
		crossing := func(x, delta float64) (float64, int64) {
			if delta == 0 {
				return math.Inf(1), 0
			}
			if delta < 0 {
				return (math.Floor(x) - x) / delta, -1
			}
			return (math.Floor(x) + 1 - x) / delta, 1
		}
		tx, sx := crossing(x, dx)
		tz, sz := crossing(z, dz)
		for step := 0; ; step++ {
			for j := -f.Radius; j <= f.Radius; j++ {
				for i := -f.Radius; i <= f.Radius; i++ {
					remaining--
					if remaining < 0 {
						return nil, errors.New("render: too many predicted cells")
					}
					rank := cellRank{step, i*i + j*j}
					for left := layers; left != 0; left &= left - 1 {
						layer := uint8(bits.TrailingZeros64(left))
						k := WorldKey{cx + int64(i), cz + int64(j), layer}
						prev, ok := ranks[k]
						if !ok {
							if len(keys) == 65536 {
								return nil, errors.New("render: cell plan exceeds 65536 records")
							}
							keys = append(keys, k)
						}
						if !ok || rank.compare(prev) < 0 {
							ranks[k] = rank
						}
					}
				}
			}
			if cx == endX && cz == endZ {
				break
			}
			if cz == endZ || cx != endX && tx < tz {
				cx += sx
				tx += 1 / math.Abs(dx)
			} else {
				cz += sz
				tz += 1 / math.Abs(dz)
			}
		}
	}
	slices.SortFunc(keys, func(a, b WorldKey) int {
		return cmp.Or(ranks[a].compare(ranks[b]), cmp.Compare(a.Z, b.Z), cmp.Compare(a.X, b.X), cmp.Compare(a.Layer, b.Layer))
	})
	return keys, nil
}

// Update admits the nearest current cells before predictive loads. A layer
// can be toggled independently by changing its bit in layers.
func (s *WorldStream) Update(foci []WorldFocus, layers uint64) (WorldStreamStats, error) {
	var stats WorldStreamStats
	if s.r.closed {
		return stats, gfx.ErrClosed
	}
	if finish := s.r.BeginStreamingProfile("World streaming"); finish != nil {
		defer func() {
			finish(Residency{Resident: stats.Resident, Pending: stats.Pending, Evicted: stats.Evicted, Denied: stats.Denied})
		}()
	}
	if s.replan || layers != s.mask || !s.samePlan(foci) {
		keys, err := s.plan(foci, layers)
		if err != nil {
			return stats, err
		}
		s.requested = len(keys)
		s.reserved, s.replan = CellBytes{}, false
		keep := make(map[WorldKey]bool, min(len(keys), s.cfg.Capacity))
		selected := keys[:0]
		for _, k := range keys {
			if len(selected) == s.cfg.Capacity {
				break
			}
			if s.cfg.Estimate != nil && !s.reserved.Reserve(s.cfg.Estimate(k), s.cfg.Budget) {
				continue
			}
			keep[k] = true
			selected = append(selected, k)
		}
		for _, k := range s.order {
			if !keep[k] {
				if _, ok := s.active[k]; ok {
					stats.Evicted++
				}
				s.Invalidate(k)
			}
		}
		s.order = selected
		s.last = append(s.last[:0], foci...)
		s.mask = layers
	}
	keys := s.order
	stats.Requested = s.requested
	stats.Denied, stats.Reserved = stats.Requested-len(keys), s.reserved
	s.polling = s.polling[:0]
	for _, k := range keys {
		if s.active[k] == nil {
			s.polling = append(s.polling, k)
		}
	}
	// Unstarted cells first, then oldest outstanding requests. Equal ages
	// retain the geometric priority of the current path.
	if len(s.polling) > s.cfg.Polls {
		slices.SortStableFunc(s.polling, func(a, b WorldKey) int { return cmp.Compare(s.attempted[a], s.attempted[b]) })
	}
	s.tick++
	for _, k := range s.polling[:min(len(s.polling), s.cfg.Polls)] {
		s.attempted[k] = s.tick
		s.active[k] = nil
		stats.Polled++
		items, ready, err := s.source.Acquire(k)
		if err != nil {
			s.Invalidate(k)
			return stats, err
		}
		if !ready {
			continue
		}
		cell, err := s.build(items)
		if err != nil {
			s.Invalidate(k)
			return stats, fmt.Errorf("cell %v: %w", k, err)
		}
		s.active[k] = &worldChunk{cell}
		if s.cfg.Collisions != nil && len(items) > 0 {
			origin := [3]float64{float64(k.X) * s.cfg.Size, 0, float64(k.Z) * s.cfg.Size}
			if err := s.cfg.Collisions.LoadCell(k, origin, cell.levels[0].batch.instances); err != nil {
				s.Invalidate(k)
				return stats, fmt.Errorf("cell %v collisions: %w", k, err)
			}
		}
	}
	for _, k := range keys {
		if s.active[k] != nil {
			stats.Resident++
		}
	}
	stats.Pending = len(keys) - stats.Resident
	return stats, nil
}

// Append uses an absolute double-precision origin. All packet cameras and
// other draws must already be relative to this origin. Collision consumers
// receive the original transforms regardless of the visual LOD or frustum.
func (s *WorldStream) Append(p *gfx.FramePacket, origin [3]float64, collision func(WorldKey, gfx.Instance)) (CellStats, error) {
	for _, v := range origin {
		if !(math.Abs(v) < 1e21) {
			return CellStats{}, errors.New("render: nonfinite world origin")
		}
	}
	clear(s.placements)
	s.placements = s.placements[:0]
	for _, k := range s.order {
		chunk := s.active[k]
		if chunk == nil {
			continue
		}
		offset := mgl32.Vec3{float32(float64(k.X)*s.cfg.Size - origin[0]), float32(-origin[1]), float32(float64(k.Z)*s.cfg.Size - origin[2])}
		if collision != nil {
			for _, in := range chunk.cell.levels[0].batch.instances {
				for i := range 3 {
					in.Transform[12+i] += offset[i]
				}
				collision(k, in)
			}
		}
		s.placements = append(s.placements, CellPlacement{chunk.cell, offset})
	}
	for i := range p.Views {
		p.Views[i].Lens.Origin = origin
	}
	return s.r.AppendCells(p, s.placements)
}

// Merge nearby rigid parts by material and tint. Keep singletons and
// translucent objects intact. Proxy coverage and shadows share the same fade.
func (s *WorldStream) build(items []gfx.Instance) (*StaticCell, error) {
	cfg := s.cfg
	if cfg.Proxy == 0 || len(items) < 2 {
		return s.r.NewStaticCell(items)
	}
	type groupKey struct {
		x, y, z  float64
		material gfx.MaterialID
		color    mgl32.Vec4
	}
	type bounds struct {
		lo, hi mgl32.Vec3
		count  int
	}
	proxies := make([]gfx.Instance, 0, len(items))
	groups := map[groupKey]int{}
	boxes := make([]bounds, 0, len(items))
	for _, in := range items {
		m, ok := s.r.meshes.Get(meshHandle(in.Mesh))
		mat, valid := s.r.material(in.Material)
		if !ok || !valid {
			return nil, errors.New("invalid proxy source")
		}
		box := casterBox(&in.Transform, m)
		grid := func(i int) float64 { return math.Floor(float64(box.center[i]) / float64(cfg.GroupSize)) }
		k := groupKey{grid(0), grid(1), grid(2), in.Material, in.Color}
		id, found := groups[k]
		if !found {
			id = len(proxies)
			if !mat.blend && !mat.mask && mat.margin == 0 {
				groups[k] = id
			}
			proxies = append(proxies, in)
			boxes = append(boxes, bounds{box.center.Sub(box.half), box.center.Add(box.half), 1})
			continue
		}
		b := &boxes[id]
		b.count++
		for j := range 3 {
			b.lo[j] = min(b.lo[j], box.center[j]-box.half[j])
			b.hi[j] = max(b.hi[j], box.center[j]+box.half[j])
		}
	}
	if len(proxies) == len(items) {
		return s.r.NewStaticCell(items)
	}
	for i, b := range boxes {
		if b.count == 1 {
			continue
		}
		c, h := b.lo.Add(b.hi).Mul(.5), b.hi.Sub(b.lo).Mul(.5)
		proxies[i] = gfx.Instance{Material: proxies[i].Material, Color: proxies[i].Color, Mesh: cfg.Proxy, Transform: mgl32.Translate3D(c[0], c[1], c[2]).Mul4(mgl32.Scale3D(h[0], h[1], h[2]))}
	}
	cell, err := s.r.NewStaticCell(items, CellLOD{Near: cfg.Near, Far: cfg.Far, CrossFade: true, Instances: proxies})
	if err == nil {
		cell.ShadowLOD = true
	}
	return cell, err
}
