package render

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	clothWord     = 10 // words of a particle, as in cloth_compute.wgsl
	noParticle    = math.MaxUint32
	clothHolds    = 32
	clothBodies   = 32
	clothParticle = 1 << 16
	clothColors   = 64
)

type clothParticleData struct {
	rest        mgl32.Vec3
	inverseMass float32
	first, ring uint32 // neighbours
	hold        uint32
	pin         uint32 // the nearest one along the sheet
	leash       float32
}

type clothConstraint struct {
	a, b       uint32
	rest, soft float32 // compliance in metres per newton
}

// clothBend keeps two triangles flat, or as bent as they are at rest. The
// weighted sum of their corners is the curvature across the shared edge
// (Bergou and others, "A Quadratic Bending Model for Inextensible Surfaces",
// 2006), which unlike the distance of the far corners also resists the first
// bit of bending.
type clothBend struct {
	corner [4]uint32 // the edge, then the far ones
	weight [4]float32
	rest   float32
	soft   float32
}

type clothVertex struct {
	particle, b, c uint32
	u, v, hand     float32 // the tangent from the edges to b and c
}

// clothTopology is a sheet of particles made from a mesh. Vertices at one
// place, which a seam in the texture or a hard edge splits, are one particle.
type clothTopology struct {
	particles   []clothParticleData
	ring        [][2]uint32
	constraints []clothConstraint
	bends       []clothBend
	colors      []gfx.IndexRange // runs of constraints without a shared particle
	bendColors  []gfx.IndexRange
	vertices    []clothVertex
	spacing     float32 // the mean edge
	radius      float32 // from the anchor to anything held, along the sheet
	loose       bool    // a part hangs on no pin
}

type clothEdge struct {
	a, b  uint32
	far   [2]uint32 // the third corner of each triangle
	long  uint8     // how many triangles have it as their longest side
	count uint8
}

func newClothTopology(m *gfx.MeshData, d *ClothDesc) (*clothTopology, error) {
	stride := m.Format.Floats()
	n := len(m.Vertices) / stride
	t := &clothTopology{vertices: make([]clothVertex, n)}
	at := make(map[mgl32.Vec3]uint32, n)
	for i := range n {
		p := mgl32.Vec3(m.Vertices[i*stride:])
		for k := range p {
			p[k] += 0 // -0 and 0 are one place
		}
		j, ok := at[p]
		if !ok {
			j = uint32(len(t.particles))
			at[p] = j
			t.particles = append(t.particles, clothParticleData{rest: p, hold: noParticle, pin: noParticle})
		}
		t.vertices[i] = clothVertex{particle: j, b: j, c: j, hand: 1}
	}
	if len(t.particles) > clothParticle {
		return nil, fmt.Errorf("render: a cloth of %d points, over %d", len(t.particles), clothParticle)
	}
	rings := make([][][2]uint32, len(t.particles))
	mass := make([]float32, len(t.particles))
	index := make(map[[2]uint32]int)
	var edges []clothEdge
	for i := 0; i+2 < len(m.Indices); i += 3 {
		tri := [3]uint32(m.Indices[i:])
		var c [3]uint32
		var p [3]mgl32.Vec3
		for k, v := range tri {
			c[k] = t.vertices[v].particle
			p[k] = t.particles[c[k]].rest
		}
		area := p[1].Sub(p[0]).Cross(p[2].Sub(p[0])).Len() / 2
		if c[0] == c[1] || c[1] == c[2] || c[2] == c[0] || !(area > 0) {
			continue
		}
		var side [3]float32
		for k := range 3 {
			side[k] = p[(k+1)%3].Sub(p[k]).LenSqr()
		}
		for k := range 3 {
			a, b, far := c[k], c[(k+1)%3], c[(k+2)%3]
			rings[a] = append(rings[a], [2]uint32{b, far})
			mass[a] += area / 3 * d.Weight
			key := [2]uint32{min(a, b), max(a, b)}
			e, ok := index[key]
			if !ok {
				e = len(edges)
				index[key] = e
				edges = append(edges, clothEdge{a: key[0], b: key[1]})
			}
			if edges[e].count == 2 {
				return nil, errors.New("render: more than two triangles of a cloth share an edge")
			}
			edges[e].far[edges[e].count] = far
			edges[e].count++
			if side[k] > 1.001*max(side[(k+1)%3], side[(k+2)%3]) {
				edges[e].long++
			}
			t.vertices[tri[k]].tangent(m, tri[k], tri[(k+1)%3], tri[(k+2)%3], b, far)
		}
	}
	if len(edges) == 0 {
		return nil, errors.New("render: a cloth without triangles")
	}
	for i := range t.particles {
		p := &t.particles[i]
		p.first, p.ring = uint32(len(t.ring)), uint32(len(rings[i]))
		t.ring = append(t.ring, rings[i]...)
		if mass[i] > 0 {
			p.inverseMass = 1 / mass[i]
		}
	}
	for _, pin := range d.Pins {
		if int(pin.Vertex) >= n || pin.Attachment >= clothHolds {
			return nil, fmt.Errorf("render: a cloth pin at vertex %d with attachment %d", pin.Vertex, pin.Attachment)
		}
		p := &t.particles[t.vertices[pin.Vertex].particle]
		p.hold, p.inverseMass = uint32(pin.Attachment), 0
	}
	t.constrain(edges, d)
	if err := t.color(); err != nil {
		return nil, err
	}
	t.leash(edges, d)
	return t, nil
}

// tangent keeps the first triangle of a vertex that has texture coordinates.
func (v *clothVertex) tangent(m *gfx.MeshData, i, j, k, b, c uint32) {
	if v.u != 0 || v.v != 0 || m.Format == gfx.MeshPosNormal {
		return
	}
	uv := func(i uint32) mgl32.Vec2 { return mgl32.Vec2(m.Vertices[int(i)*m.Format.Floats()+6:]) }
	e, f := uv(j).Sub(uv(i)), uv(k).Sub(uv(i))
	det := e[0]*f[1] - e[1]*f[0]
	if mgl32.Abs(det) < 1e-12 {
		return
	}
	v.b, v.c = b, c
	v.u, v.v = f[1]/det, -e[1]/det
	v.hand = m.Vertices[int(i)*m.Format.Floats()+11]
}

// constrain makes springs of the edges. Two triangles that share their
// longest side are the halves of a cell of the weave: its diagonals shear, and
// all other edges are threads.
func (t *clothTopology) constrain(edges []clothEdge, d *ClothDesc) {
	add := func(a, b uint32, soft float32) {
		if a != b {
			t.constraints = append(t.constraints, clothConstraint{a, b, t.particles[a].rest.Sub(t.particles[b].rest).Len(), soft})
		}
	}
	var shear []clothEdge
	var sum float32
	for _, e := range edges {
		l := t.particles[e.a].rest.Sub(t.particles[e.b].rest).Len()
		sum += l
		other := float32(0)
		if e.count == 2 {
			other = t.particles[e.far[0]].rest.Sub(t.particles[e.far[1]].rest).Len()
		}
		if e.long == 2 && mgl32.Abs(other-l) < .3*l {
			shear = append(shear, e)
			continue
		}
		add(e.a, e.b, 1/d.Stretch)
	}
	t.spacing = sum / float32(len(edges))
	for _, e := range shear {
		add(e.a, e.b, 1/d.Shear)
		add(e.far[0], e.far[1], 1/d.Shear)
	}
	for _, e := range edges {
		if e.count == 2 {
			t.bend(e, d)
		}
	}
}

func (t *clothTopology) bend(e clothEdge, d *ClothDesc) {
	b := clothBend{corner: [4]uint32{e.a, e.b, e.far[0], e.far[1]}}
	if e.far[0] == e.far[1] {
		return
	}
	var x [4]mgl32.Vec3
	for i, k := range b.corner {
		x[i] = t.particles[k].rest
	}
	edge := x[1].Sub(x[0])
	var area float32
	for k, far := range x[2:] {
		p, q := far.Sub(x[0]), far.Sub(x[1])
		twice := edge.Cross(p).Len()
		area += twice / 2
		at0, at1 := edge.Dot(p)/twice, -edge.Dot(q)/twice // cotangents
		b.weight[0] += at1
		b.weight[1] += at0
		b.weight[2+k] = -at0 - at1
	}
	var sum mgl32.Vec3
	for i := range x {
		sum = sum.Add(x[i].Mul(b.weight[i]))
	}
	b.rest, b.soft = sum.Len(), area/(3*d.Bend)
	if b.rest < 1e-4*edge.Len() {
		b.rest = 0
	}
	t.bends = append(t.bends, b)
}

// color sorts the constraints into runs whose members can be solved at once.
func (t *clothTopology) color() (err error) {
	t.constraints, t.colors, err = colorCloth(t, t.constraints, func(c *clothConstraint) []uint32 { return []uint32{c.a, c.b} })
	if err != nil {
		return err
	}
	t.bends, t.bendColors, err = colorCloth(t, t.bends, func(c *clothBend) []uint32 { return c.corner[:] })
	return err
}

func colorCloth[C any](t *clothTopology, list []C, points func(*C) []uint32) ([]C, []gfx.IndexRange, error) {
	used := make([]uint64, len(t.particles))
	color := make([]uint8, len(list))
	var count [clothColors]uint32
	for i := range list {
		var taken uint64
		var free float32
		at := points(&list[i])
		for _, k := range at {
			taken |= used[k]
			free += t.particles[k].inverseMass
		}
		if free == 0 {
			color[i] = math.MaxUint8
			continue
		}
		k := bits.TrailingZeros64(^taken)
		if k == clothColors {
			return nil, nil, errors.New("render: a point of a cloth has too many neighbours; use a mesh of even cells")
		}
		for _, p := range at {
			used[p] |= 1 << k
		}
		color[i] = uint8(k)
		count[k]++
	}
	var next [clothColors]uint32
	var total uint32
	var runs []gfx.IndexRange
	for k, n := range count {
		if n == 0 {
			break
		}
		next[k] = total
		runs = append(runs, gfx.IndexRange{First: total, Count: n})
		total += n
	}
	sorted := make([]C, total)
	for i := range list {
		if k := color[i]; k != math.MaxUint8 {
			sorted[next[k]] = list[i]
			next[k]++
		}
	}
	return sorted, runs, nil
}

type clothFront []struct {
	i uint32
	d float32
}

func (q clothFront) Len() int           { return len(q) }
func (q clothFront) Less(a, b int) bool { return q[a].d < q[b].d }
func (q clothFront) Swap(a, b int)      { q[a], q[b] = q[b], q[a] }
func (q *clothFront) Push(x any) {
	*q = append(*q, x.(struct {
		i uint32
		d float32
	}))
}
func (q *clothFront) Pop() any {
	old := *q
	x := old[len(old)-1]
	*q = old[:len(old)-1]
	return x
}

// leash finds the nearest pin of every particle and the way to it.
func (t *clothTopology) leash(edges []clothEdge, d *ClothDesc) {
	near := make([][]uint32, len(t.particles))
	join := func(a, b uint32) {
		near[a], near[b] = append(near[a], b), append(near[b], a)
	}
	for _, e := range edges {
		join(e.a, e.b)
		if e.long == 2 {
			join(e.far[0], e.far[1])
		}
	}
	walk := func(from []uint32, pin []uint32) []float32 {
		way := slices.Repeat([]float32{math.MaxFloat32}, len(t.particles))
		var q clothFront
		for _, i := range from {
			way[i] = 0
			if pin != nil {
				pin[i] = i
			}
			q = append(q, struct {
				i uint32
				d float32
			}{i, 0})
		}
		for len(q) > 0 {
			x := heap.Pop(&q).(struct {
				i uint32
				d float32
			})
			if x.d > way[x.i] {
				continue
			}
			for _, j := range near[x.i] {
				if l := x.d + t.particles[j].rest.Sub(t.particles[x.i].rest).Len(); l < way[j] {
					way[j] = l
					if pin != nil {
						pin[j] = pin[x.i]
					}
					heap.Push(&q, struct {
						i uint32
						d float32
					}{j, l})
				}
			}
		}
		return way
	}
	var pins []uint32
	for i := range t.particles {
		if t.particles[i].hold != noParticle {
			pins = append(pins, uint32(i))
		}
	}
	if len(pins) == 0 {
		t.loose = true
		return
	}
	pin := slices.Repeat([]uint32{noParticle}, len(t.particles))
	way := walk(pins, pin)
	for i := range t.particles {
		if p := &t.particles[i]; p.hold == noParticle && pin[i] != noParticle {
			p.pin, p.leash = pin[i], 1.01*way[i]
		}
	}
	// The anchor is the first pin.
	for _, l := range walk([]uint32{t.vertices[d.Pins[0].Vertex].particle}, nil) {
		if l == math.MaxFloat32 {
			t.loose = true
		} else {
			t.radius = max(t.radius, l)
		}
	}
}

// words packs the sheet for the shader.
func (t *clothTopology) words(h float32) (data []uint32, offsets [4]uint32) {
	f := math.Float32bits
	for _, p := range t.particles {
		data = append(data, f(p.rest[0]), f(p.rest[1]), f(p.rest[2]), f(p.inverseMass), p.first, p.ring, p.hold, p.pin, f(p.leash), 0)
	}
	offsets[0] = uint32(len(data))
	for _, r := range t.ring {
		data = append(data, r[0], r[1])
	}
	offsets[1] = uint32(len(data))
	for _, c := range t.constraints {
		data = append(data, c.a, c.b, f(c.rest), f(c.soft/(h*h)))
	}
	offsets[2] = uint32(len(data))
	for _, v := range t.vertices {
		data = append(data, v.particle, v.b, v.c, f(v.u), f(v.v), f(v.hand))
	}
	offsets[3] = uint32(len(data))
	for _, b := range t.bends {
		data = append(data, b.corner[:]...)
		data = append(data, f(b.weight[0]), f(b.weight[1]), f(b.weight[2]), f(b.weight[3]), f(b.rest), f(b.soft/(h*h)))
	}
	return data, offsets
}
