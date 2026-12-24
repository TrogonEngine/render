package render

import (
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	// displacedLevels is the log2 of the most segments of an edge.
	displacedLevels = 6
	// displacedTexels is the longest edge, in texels of the height map, that
	// a mesh keeps. At the finest level its segments are then two texels.
	displacedTexels = 2 << displacedLevels
	// displacedFaces is about how many triangles a mesh may be cut into
	// before the camera has a say: every frame looks at all of them.
	displacedFaces = 1 << 15
	// displacedInput is the largest mesh that is displaced.
	displacedInput = 1 << 18
)

// displacedMesh is a submesh prepared for displacement: welded, and with
// its long edges cut. It has no GPU objects, so a task can build it.
type displacedMesh struct {
	words    int      // of a vertex
	uv       int      // the word of the height's UVs
	cells    float32  // of the ground tracks, a unit of length
	vertices []uint32 // words
	weld     []uint32 // the point of each vertex
	points   []displacedPoint
	index    []uint32
	faces    []displacedFace
	edges    []displacedEdge
	half     mgl32.Vec3
	center   mgl32.Vec3
	radius   float32
}

// displacedPoint is a place of the surface. The vertices there may have
// different normals and UVs, but they must all move to the same new place.
type displacedPoint struct {
	at, normal mgl32.Vec3
	uv         mgl32.Vec2
	set        bool
}

type displacedEdge struct {
	a, b  uint32 // points, a < b
	uv    [2]mgl32.Vec2
	mid   mgl32.Vec3
	along mgl32.Vec3 // from a to b, in the mesh's units
	span  float32    // in UV
	bits  int32      // span for spacing_mip, 12 less for every halving
}

type displacedFace struct {
	corner [3]uint32
	edge   [3]uint32 // corners 0-1, 1-2 and 0-2
}

func (m *displacedMesh) vec(v uint32, word int) mgl32.Vec3 {
	w := m.vertices[int(v)*m.words+word:]
	return mgl32.Vec3{math.Float32frombits(w[0]), math.Float32frombits(w[1]), math.Float32frombits(w[2])}
}

func (m *displacedMesh) texcoord(v uint32) mgl32.Vec2 {
	w := m.vertices[int(v)*m.words+m.uv:]
	return mgl32.Vec2{math.Float32frombits(w[0]), math.Float32frombits(w[1])}
}

func normalOr(v, or mgl32.Vec3) mgl32.Vec3 {
	if n := v.Len(); n > 1e-12 && finite(n) {
		return v.Mul(1 / n)
	}
	return or
}

// newDisplacedMesh prepares the triangles index of vertices. texels is the
// number of texels of the height map along one unit of UV, and cells that of the ground
// tracks along one unit of length.
func newDisplacedMesh(vertices []uint32, words, uv int, index []uint32, texels, cells float32) *displacedMesh {
	m := &displacedMesh{words: words, uv: uv, cells: cells, vertices: vertices, index: index}
	m.join()
	m.cut(texels)
	m.connect()
	return m
}

// join welds the vertices at one position, as they come from the file: a
// shared corner has the same bits.
func (m *displacedMesh) join() {
	at := map[[3]uint32]uint32{}
	m.weld = make([]uint32, len(m.vertices)/m.words)
	for i := range m.weld {
		p := m.vec(uint32(i), 0)
		for k := range p {
			p[k] += 0 // one zero, not two
		}
		key := [3]uint32{math.Float32bits(p[0]), math.Float32bits(p[1]), math.Float32bits(p[2])}
		id, ok := at[key]
		if !ok {
			id = uint32(len(m.points))
			at[key] = id
			m.points = append(m.points, displacedPoint{at: p})
		}
		m.weld[i] = id
	}
	// A point moves along the mean of its normals, each by its angle.
	for t := 0; t+2 < len(m.index); t += 3 {
		for k := range 3 {
			v := m.index[t+k]
			p := &m.points[m.weld[v]]
			a := m.points[m.weld[m.index[t+(k+1)%3]]].at.Sub(p.at)
			b := m.points[m.weld[m.index[t+(k+2)%3]]].at.Sub(p.at)
			la, lb := a.Len(), b.Len()
			if la == 0 || lb == 0 {
				continue
			}
			cos := float64(min(1, max(-1, a.Dot(b)/(la*lb))))
			p.normal = p.normal.Add(normalOr(m.vec(v, 3), mgl32.Vec3{}).Mul(float32(math.Acos(cos))))
			if !p.set {
				p.uv, p.set = m.texcoord(v), true
			}
		}
	}
	for i := range m.points {
		m.points[i].normal = normalOr(m.points[i].normal, mgl32.Vec3{0, 1, 0})
	}
}

func edgeKey(a, b uint32) [2]uint32 {
	if a > b {
		a, b = b, a
	}
	return [2]uint32{a, b}
}

// cut halves the edges that are too long for the finest level to reach the
// texels. Both sides of an edge are cut together, so the mesh stays closed.
func (m *displacedMesh) cut(texels float32) {
	limit := float32(displacedTexels)
	var need float32
	for t := 0; t+2 < len(m.index); t += 3 {
		u, v, w := m.texcoord(m.index[t]), m.texcoord(m.index[t+1]), m.texcoord(m.index[t+2])
		a, b := v.Sub(u), w.Sub(u)
		area := float32(math.Abs(float64(a[0]*b[1]-a[1]*b[0]))) * texels * texels
		if m.cells > 0 {
			p := m.vec(m.index[t], 0)
			area = max(area, m.vec(m.index[t+1], 0).Sub(p).Cross(m.vec(m.index[t+2], 0).Sub(p)).Len()*m.cells*m.cells/4)
		}
		need += area / (limit * limit)
	}
	if need > displacedFaces {
		limit *= float32(math.Sqrt(float64(need / displacedFaces)))
	}
	for range 16 {
		marked := map[[2]uint32]uint32{} // edge to the point in its middle
		for t := 0; t+2 < len(m.index); t += 3 {
			for k := range 3 {
				a, b := m.index[t+k], m.index[t+(k+1)%3]
				if m.weld[a] == m.weld[b] || !(m.steps(m.texcoord(a).Sub(m.texcoord(b)).Len(), m.points[m.weld[a]].at.Sub(m.points[m.weld[b]].at), texels) > limit) {
					continue
				}
				key := edgeKey(m.weld[a], m.weld[b])
				if _, ok := marked[key]; ok {
					continue
				}
				p, q := m.points[key[0]], m.points[key[1]]
				marked[key] = uint32(len(m.points))
				m.points = append(m.points, displacedPoint{at: p.at.Add(q.at).Mul(.5), set: true,
					normal: normalOr(p.normal.Add(q.normal), p.normal), uv: m.texcoord(a).Add(m.texcoord(b)).Mul(.5)})
			}
		}
		if len(marked) == 0 || len(m.index)/3+2*len(marked) > 4*displacedFaces {
			// Points without a vertex do no harm.
			return
		}
		middles := map[[2]uint32]uint32{} // vertices to the one between them
		middle := func(a, b uint32) (uint32, bool) {
			point, ok := marked[edgeKey(m.weld[a], m.weld[b])]
			if !ok {
				return 0, false
			}
			key := edgeKey(a, b)
			v, ok := middles[key]
			if !ok {
				v = m.between(key[0], key[1], point)
				middles[key] = v
			}
			return v, true
		}
		next := make([]uint32, 0, len(m.index)*2)
		for t := 0; t+2 < len(m.index); t += 3 {
			v := [3]uint32(m.index[t:])
			var mid [3]uint32
			var has [3]bool
			n := 0
			for k := range 3 {
				if mid[k], has[k] = middle(v[k], v[(k+1)%3]); has[k] {
					n++
				}
			}
			switch n {
			case 0:
				next = append(next, v[:]...)
			case 1:
				for k := range 3 {
					if has[k] {
						a, b, c := v[k], v[(k+1)%3], v[(k+2)%3]
						next = append(next, a, mid[k], c, mid[k], b, c)
					}
				}
			case 2:
				for k := range 3 {
					if !has[k] { // the edge a-b is whole
						a, b, c := v[k], v[(k+1)%3], v[(k+2)%3]
						bc, ca := mid[(k+1)%3], mid[(k+2)%3]
						next = append(next, ca, bc, c, a, b, bc, a, bc, ca)
					}
				}
			case 3:
				next = append(next, v[0], mid[0], mid[2], mid[0], v[1], mid[1], mid[2], mid[1], v[2], mid[0], mid[1], mid[2])
			}
		}
		m.index = next
	}
}

// steps is how many texels, or cells of the tracks, lie along an edge.
func (m *displacedMesh) steps(uv float32, along mgl32.Vec3, texels float32) float32 {
	if m.cells == 0 {
		return uv * texels
	}
	// The tracks are filtered over four cells, so two cells a step are
	// enough.
	return max(uv*texels, along.Len()*m.cells/2)
}

// between adds the vertex halfway from a to b.
func (m *displacedMesh) between(a, b, point uint32) uint32 {
	id := uint32(len(m.weld))
	va, vb := m.vertices[int(a)*m.words:][:m.words], m.vertices[int(b)*m.words:][:m.words]
	out := make([]uint32, m.words)
	for i := range out {
		if i < 14 {
			out[i] = math.Float32bits((math.Float32frombits(va[i]) + math.Float32frombits(vb[i])) / 2)
		} else { // two colour channels
			out[i] = (va[i]&0xffff+vb[i]&0xffff)/2 | (va[i]>>16+vb[i]>>16)/2<<16
		}
	}
	out[11] = va[11] // handedness
	at := m.points[point].at
	n := normalOr(m.vec(a, 3).Add(m.vec(b, 3)), m.vec(a, 3))
	for k := range 3 {
		out[k], out[3+k] = math.Float32bits(at[k]), math.Float32bits(n[k])
	}
	m.vertices = append(m.vertices, out...)
	m.weld = append(m.weld, point)
	return id
}

// connect lists the faces and the edges they share.
func (m *displacedMesh) connect() {
	ids := map[[2]uint32]uint32{}
	inf := float32(math.Inf(1))
	lo, hi := mgl32.Vec3{inf, inf, inf}, mgl32.Vec3{-inf, -inf, -inf}
	for t := 0; t+2 < len(m.index); t += 3 {
		f := displacedFace{corner: [3]uint32(m.index[t:])}
		w := [3]uint32{m.weld[f.corner[0]], m.weld[f.corner[1]], m.weld[f.corner[2]]}
		if w[0] == w[1] || w[1] == w[2] || w[0] == w[2] {
			continue // a triangle without area
		}
		for e, ends := range [3][2]int{{0, 1}, {1, 2}, {0, 2}} {
			a, b := ends[0], ends[1]
			if w[a] > w[b] {
				a, b = b, a
			}
			ua, ub := m.texcoord(f.corner[a]), m.texcoord(f.corner[b])
			span := ub.Sub(ua).Len()
			id, ok := ids[[2]uint32{w[a], w[b]}]
			if !ok {
				id = uint32(len(m.edges))
				ids[[2]uint32{w[a], w[b]}] = id
				pa, pb := m.points[w[a]].at, m.points[w[b]].at
				m.edges = append(m.edges, displacedEdge{a: w[a], b: w[b], uv: [2]mgl32.Vec2{ua, ub},
					mid: pa.Add(pb).Mul(.5), along: pb.Sub(pa)})
			}
			m.edges[id].span = max(m.edges[id].span, span)
			f.edge[e] = id
		}
		for _, i := range w {
			for k, x := range m.points[i].at {
				lo[k], hi[k] = min(lo[k], x), max(hi[k], x)
			}
		}
		m.faces = append(m.faces, f)
	}
	for i := range m.edges {
		m.edges[i].bits = spacingBits(m.edges[i].span)
	}
	if len(m.faces) > 0 {
		m.center, m.half = lo.Add(hi).Mul(.5), hi.Sub(lo).Mul(.5)
		m.radius = m.half.Len()
	}
}

// buffers returns the GPU's copies of the faces and the points.
func (m *displacedMesh) buffers() (faces, points []byte) {
	faces = make([]byte, len(m.faces)*gpuDisplacedFaceSize)
	for i := range m.faces {
		f := &m.faces[i]
		g := gpuDisplacedFace{Corner: f.corner}
		for k, v := range f.corner {
			g.Weld[k] = m.weld[v]
		}
		for e, first := range [3]int{0, 1, 0} {
			edge := &m.edges[f.edge[e]]
			if g.Weld[first] != edge.a {
				g.Flags |= 1 << e
			}
			g.Seam[e] = edge.uv[0].Vec4(edge.uv[1][0], edge.uv[1][1])
		}
		g.Encode(faces[i*gpuDisplacedFaceSize:])
	}
	points = make([]byte, len(m.points)*gpuDisplacedPointSize)
	for i := range m.points {
		p := gpuDisplacedPoint{Normal: m.points[i].normal, Uv: m.points[i].uv}
		p.Encode(points[i*gpuDisplacedPointSize:])
	}
	return faces, points
}

// lowered is the mesh moved by one distance along its normals: what rays
// see. It is the lowest place the relief can reach, so that a ray that
// starts on the relief never starts below it.
func (m *displacedMesh) lowered(by float32) *gfx.MeshData {
	d := &gfx.MeshData{Label: "displaced", Format: gfx.MeshPosNormalUVTangent, Indices: m.index}
	d.Vertices = make([]float32, 0, len(m.weld)*gfx.MeshFullVertexFloats)
	for v, point := range m.weld {
		at := m.points[point].at.Sub(m.points[point].normal.Mul(by))
		d.Vertices = append(d.Vertices, at[:]...)
		for _, w := range m.vertices[v*m.words+3:][:gfx.MeshFullVertexFloats-3] {
			d.Vertices = append(d.Vertices, math.Float32frombits(w))
		}
	}
	return d
}

// displacedView is a camera in the space of an instance: that of its mesh,
// stretched to the instance's size, so that lengths are those of the world.
type displacedView struct {
	eye    mgl32.Vec3
	scale  float32       // pixels per unit at distance 1, or everywhere without perspective
	flat   bool          // no perspective
	planes [5]mgl32.Vec4 // sides and near, normals towards the inside
}

// stretch splits a transform into a stretch along the mesh's axes and what
// follows it.
func stretch(model *mgl32.Mat4) (axes mgl32.Vec3, rest mgl32.Mat4) {
	rest = *model
	for k := range 3 {
		c := rest.Col(k)
		axes[k] = c.Vec3().Len()
		if axes[k] > 0 {
			rest.SetCol(k, c.Mul(1/axes[k]))
		}
	}
	return axes, rest
}

func scaled(v, axes mgl32.Vec3) mgl32.Vec3 {
	return mgl32.Vec3{v[0] * axes[0], v[1] * axes[1], v[2] * axes[2]}
}

func newDisplacedView(v *gfx.View, height uint32, rest *mgl32.Mat4) displacedView {
	mv := v.View.Mul4(*rest)
	out := displacedView{eye: mv.Inv().Col(3).Vec3(), scale: v.Proj[5] * float32(height) / 2, flat: v.Proj[11] == 0}
	clip := v.Proj.Mul4(mv)
	w := clip.Row(3)
	for i, p := range [5]mgl32.Vec4{w.Add(clip.Row(0)), w.Sub(clip.Row(0)), w.Add(clip.Row(1)), w.Sub(clip.Row(1)), w.Sub(clip.Row(2))} {
		if n := p.Vec3().Len(); n > 0 {
			out.planes[i] = p.Mul(1 / n)
		}
	}
	return out
}

// pixels is how many pixels a unit of length at p covers, at most, and
// whether the view may see what lies within reach of p.
func (v *displacedView) pixels(p mgl32.Vec3, reach float32) (float32, bool) {
	px := v.scale
	if !v.flat {
		px /= max(p.Sub(v.eye).Len()-reach, 1e-3)
	}
	for i := range v.planes {
		q := &v.planes[i]
		if q[0]*p[0]+q[1]*p[1]+q[2]*p[2]+q[3] < -reach {
			return px, false
		}
	}
	return px, true
}

// displacedUnseen is how much coarser an edge outside the picture is: only
// its shadow or its reflection can be seen.
const displacedUnseen = .25

// An edge keeps 2^n segments while it should have between these many times
// that. A new level begins at 1 and ends at 1/2.
const displacedUp, displacedDown = 1.15, .4

// levels gives each edge the log2 of its segments, so that one covers about
// target pixels in the view that shows it largest. old is the last answer,
// and an edge keeps its level until it is clearly wrong: every change moves
// the surface a little. It reports whether the relief is large enough to see
// (raised is the last answer to that), and whether any level changed. deep
// may give the depth of the ground tracks at an edge.
func (m *displacedMesh) levels(views []displacedView, axes mgl32.Vec3, relief, texels, target float32, raised bool, old, out []uint8, deep func(*displacedEdge) float32) (visible, changed bool) {
	least := float32(.5) // pixels
	if raised {
		least = .4
	}
	size := max(axes[0], axes[1], axes[2])
	even := relief * size
	for i := range m.edges {
		e := &m.edges[i]
		mid, length := scaled(e.mid, axes), scaled(e.along, axes).Len()
		want, relief := float32(0), even
		if deep != nil {
			relief += deep(e) * size
		}
		for k := range views {
			px, seen := views[k].pixels(mid, length/2+relief)
			// Relief under a pixel or two needs no more triangles.
			n := px * length / target * min(1, px*relief/2)
			visible = visible || px*relief >= least
			if !seen {
				n *= displacedUnseen
			}
			want = max(want, n)
		}
		want = min(want, m.steps(e.span, e.along, texels)) // there is nothing between two texels
		level := uint8(0)
		for level < displacedLevels && want > float32(uint32(1)<<level) {
			level++
		}
		if len(old) == len(out) {
			if was := old[i]; was > 0 && want <= displacedUp*float32(uint32(1)<<was) && want > displacedDown*float32(uint32(1)<<was) {
				level = was
			}
			changed = changed || level != old[i]
		} else {
			changed = true
		}
		out[i] = level
	}
	return visible, changed
}

// size counts the triangles and the vertices of a choice of levels.
func (m *displacedMesh) size(levels []uint8) (vertices, triangles uint64) {
	for i := range m.faces {
		e := &m.faces[i].edge
		n := uint64(1) << max(levels[e[0]], levels[e[1]], levels[e[2]])
		vertices += (n + 1) * (n + 2) / 2
		triangles += n * n
	}
	return
}

// spacingBits packs a distance in UV for spacing_mip.
func spacingBits(uv float32) int32 {
	if !(uv > 0) {
		return math.MinInt32 / 2
	}
	return int32(math.Round((math.Log2(float64(uv)) + 16) * 12))
}

// jobs writes what the GPU needs to cut each face.
func (m *displacedMesh) jobs(levels []uint8, dst []byte) []byte {
	pack := func(bits int32) uint32 { return uint32(min(255, max(0, bits))) }
	spacing := func(e uint32) int32 { return m.edges[e].bits - 12*int32(levels[e]) }
	// Every face at a point must read the height there from the same mip:
	// the one of its longest segment.
	ends := make([]int32, len(m.points))
	for i := range m.edges {
		e := &m.edges[i]
		s := spacing(uint32(i))
		ends[e.a], ends[e.b] = max(ends[e.a], s), max(ends[e.b], s)
	}
	n := len(m.faces) * gpuDisplaceJobSize
	dst = slices.Grow(dst[:0], n)[:n]
	var vertex, triangle uint32
	for i := range m.faces {
		f := &m.faces[i]
		j := gpuDisplaceJob{Vertex: vertex, Triangle: triangle, Face: uint32(i)}
		var grid uint8
		var inside int32
		for k, e := range f.edge {
			grid, inside = max(grid, levels[e]), max(inside, m.edges[e].bits)
			j.Levels |= uint32(levels[e]) << (8 * k)
			j.Sides |= pack(spacing(e)) << (8 * k)
			j.Ends |= pack(ends[m.weld[f.corner[k]]]) << (8 * k)
		}
		side := uint32(1) << grid
		j.Levels |= uint32(grid) << 24
		j.Ends |= pack(inside-12*int32(grid)) << 24
		j.Encode(dst[i*gpuDisplaceJobSize:])
		vertex += (side + 1) * (side + 2) / 2
		triangle += side * side
	}
	return dst
}
