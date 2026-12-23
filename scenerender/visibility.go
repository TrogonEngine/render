package scenerender

import (
	"encoding/binary"
	"image"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// Build bounds only for meshes that actually draw a paged material.
// Each block holds a contiguous run of triangles in the immutable asset.
// Whole blocks outside the frustum need no vertex fetch, and whole blocks
// inside contribute their precomputed UV rectangle.
type uvBlock struct {
	first, end int
	min, max   mgl32.Vec3
	uv         uvBounds
	offset     int
}

type uvBounds struct{ lo, hi mgl32.Vec2 }

func (b *uvBounds) add(uv mgl32.Vec2) {
	for i := range 2 {
		b.lo[i] = min(b.lo[i], uv[i])
		b.hi[i] = max(b.hi[i], uv[i])
	}
}

func vertexUV(m *assets.Mesh, vertex, offset int) mgl32.Vec2 {
	b := m.Vertices[vertex*int(m.Layout.Stride())+offset:]
	return mgl32.Vec2{math.Float32frombits(binary.LittleEndian.Uint32(b)), math.Float32frombits(binary.LittleEndian.Uint32(b[4:]))}
}

// pagedLayout reports whether visible UVs can be read from a mesh of
// layout l: the standard attributes, whose UV set 0 sits at byte 24, plus
// any second UV set or vertex colour after them.
func pagedLayout(l assets.VertexLayout) bool { return l.Has(assets.StandardLayout) }

func uvBlocks(m *assets.Mesh, submesh int) []uvBlock {
	return blocksForUV(m, submesh, 24)
}

func blocksForUV(m *assets.Mesh, submesh, offset int) []uvBlock {
	first, end := 0, m.IndexCount()
	if len(m.Submeshes) > 0 {
		s := m.Submeshes[submesh]
		first, end = int(s.FirstIndex), int(s.FirstIndex+s.IndexCount)
	}
	const block = 64 * 3
	out := make([]uvBlock, 0, (end-first+block-1)/block)
	for i := first; i < end; i += block {
		v := int(m.Index(i))
		pos, uv := m.Position(v), vertexUV(m, v, offset)
		b := uvBlock{offset: offset, first: i, end: min(i+block, end), min: pos, max: pos, uv: uvBounds{uv, uv}}
		for j := i + 1; j < b.end; j++ {
			v = int(m.Index(j))
			pos = m.Position(v)
			for k := range 3 {
				b.min[k] = min(b.min[k], pos[k])
				b.max[k] = max(b.max[k], pos[k])
			}
			b.uv.add(vertexUV(m, v, offset))
		}
		out = append(out, b)
	}
	return out
}

type clipVertex struct {
	position mgl32.Vec3
	uv       mgl32.Vec2
}

// Triangle clipping is in model space. Transforming the six clip planes
// instead of dividing vertices by W keeps the near plane well defined.
func (b *uvBounds) triangle(m *assets.Mesh, index, offset int, planes []mgl32.Vec4) {
	var a, c [12]clipVertex // one extra vertex per clipping plane at most
	for i := range 3 {
		v := int(m.Index(index + i))
		a[i] = clipVertex{m.Position(v), vertexUV(m, v, offset)}
	}
	n := 3
	for _, plane := range planes {
		d := func(v clipVertex) float32 { return plane.Vec3().Dot(v.position) + plane[3] }
		prev := a[n-1]
		before := d(prev)
		count := 0
		for _, v := range a[:n] {
			now := d(v)
			if (before < 0) != (now < 0) {
				t := before / (before - now)
				c[count] = clipVertex{prev.position.Add(v.position.Sub(prev.position).Mul(t)), prev.uv.Add(v.uv.Sub(prev.uv).Mul(t))}
				count++
			}
			if now >= 0 {
				c[count] = v
				count++
			}
			prev, before = v, now
		}
		if count < 3 {
			return
		}
		a, n = c, count
	}
	for _, v := range a[:n] {
		b.add(v.uv)
	}
}

func clipPlanes(clip mgl32.Mat4) [6]mgl32.Vec4 {
	x, y, z, w := clip.Row(0), clip.Row(1), clip.Row(2), clip.Row(3)
	return [6]mgl32.Vec4{w.Add(x), w.Sub(x), w.Add(y), w.Sub(y), z, w.Sub(z)}
}

// Expand the world frustum by the same displacement used by the GPU.
// Adjust the constant term before clipping rest-pose triangles. This
// remains conservative even with a nonuniform or singular transform.
func visibilityPlanes(camera mgl32.Mat4, model render.PageModel) [6]mgl32.Vec4 {
	planes := clipPlanes(camera.Mul4(model.Transform))
	if model.MotionRadius > 0 {
		for i, p := range clipPlanes(camera) {
			planes[i][3] += model.MotionRadius * p.Vec3().Len()
		}
	}
	return planes
}

// Keep disconnected blocks and views separate until the cache deduplicates
// tiles. A bounding box around their union can waste most of the atlas.
func (s *streamedColor) visible(m *assets.Mesh, blocks []uvBlock, planes [6]mgl32.Vec4, pixels []float32) {
	full := image.Rect(0, 0, s.extent, s.extent)
	if len(s.regions) == 1 && s.regions[0] == full {
		return
	}
blocks:
	for index, b := range blocks {
		if pixels != nil && pixels[index] <= 0 {
			continue
		}
		var partial [6]mgl32.Vec4
		n := 0
		for _, plane := range planes {
			lo, hi := plane[3], plane[3]
			for k := range 3 {
				a, c := b.min[k]*plane[k], b.max[k]*plane[k]
				lo += min(a, c)
				hi += max(a, c)
			}
			if hi < 0 {
				continue blocks
			}
			if lo < 0 {
				partial[n] = plane
				n++
			}
		}
		bounds := b.uv
		if n != 0 {
			bounds = uvBounds{lo: mgl32.Vec2{math.MaxFloat32, math.MaxFloat32}, hi: mgl32.Vec2{-math.MaxFloat32, -math.MaxFloat32}}
			for j := b.first; j < b.end; j += 3 {
				bounds.triangle(m, j, b.offset, partial[:n])
			}
			if bounds.lo[0] > bounds.hi[0] {
				continue
			}
		}
		xs, ys := bounds.spans(0, s.extent), bounds.spans(1, s.extent)
		for _, x := range xs {
			if x[0] == x[1] {
				break
			}
			for _, y := range ys {
				if y[0] == y[1] {
					break
				}
				r := image.Rect(x[0], y[0], x[1], y[1])
				if r == full {
					s.regions = append(s.regions[:0], full)
					return
				}
				s.addRegion(r)
			}
		}
	}
}

// Adjacent blocks of a regular grid often form a single strip. Coalesce
// those as we go without filling gaps between distant UV islands.
func (s *streamedColor) addRegion(r image.Rectangle) {
	if n := len(s.regions); n > 0 {
		last := s.regions[n-1]
		if r.In(last) {
			return
		}
		u := r.Union(last)
		if r.Dx() == u.Dx() && last.Dx() == u.Dx() && r.Dy()+last.Dy() >= u.Dy() ||
			r.Dy() == u.Dy() && last.Dy() == u.Dy() && r.Dx()+last.Dx() >= u.Dx() {
			s.regions[n-1] = u
			return
		}
	}
	s.regions = append(s.regions, r)
}

// Split repeated UVs at the seam so a narrow strip does not request an
// entire row. Intervals are half-open in texels. Include the upper sample.
func (b uvBounds) spans(axis, extent int) [2][2]int {
	lo, hi := b.lo[axis], b.hi[axis]
	if hi-lo >= 1 {
		return [2][2]int{{0, extent}}
	}
	base := float32(math.Floor(float64(lo)))
	lo, hi = lo-base, hi-base
	start := min(extent-1, int(lo*float32(extent)))
	if hi > 1 {
		return [2][2]int{{start, extent}, {0, min(extent, int((hi-1)*float32(extent))+1)}}
	}
	return [2][2]int{{start, min(extent, int(hi*float32(extent))+1)}}
}

func (p *Plugin) queueColor(e *meshEntry, in gfx.Instance, pages *streamedColor, motion displacement) {
	m, ok := p.reg.Mesh(e.h)
	if motion.unknown || !ok || p.reg.Status(e.h).Revision != e.rev || len(p.packet.Views) == 0 || !pagedLayout(m.Layout) {
		pages.regions = append(pages.regions[:0], image.Rect(0, 0, pages.extent, pages.extent))
		return
	}
	r := p.r.(*render.Renderer)
	model := r.PageModel(in, motion.radius)
	// Two materials on the same submesh may use different UV sets.
	// Missing UV1 follows the vertex shader and reads UV0.
	set, offset := 0, 24
	if pages.uv1 {
		if at, ok := m.Layout.Offset(assets.AttrUV1); ok {
			set, offset = 1, int(at)
		}
	}
	if e.blocks == nil {
		e.blocks = make([][2][]uvBlock, len(e.mats))
	}
	blocks := &e.blocks[in.Submesh][set]
	if *blocks == nil {
		*blocks = blocksForUV(m, int(in.Submesh), offset)
	}
	if r.Caps().Backend.DesktopCompute() && len(*blocks) > 0 && p.capture == nil {
		if pages.queries == nil {
			pages.queries = make(map[*uvBlock]*uvQuery)
		}
		key := &(*blocks)[0]
		q := pages.queries[key]
		if q == nil {
			q = newUVQuery(r, *blocks)
			pages.queries[key] = q
		}
		q.used = true
		if q.feedback != nil {
			q.mesh = m
			q.models = append(q.models, model)
			return
		}
	}
	for _, v := range p.packet.Views {
		pages.visible(m, *blocks, visibilityPlanes(v.Proj.Mul4(v.View), model), nil)
	}
}

// Feed the same depth pyramid used by geometry streaming with spatial
// bounds of UV blocks. One async query covers all placements and views.
// Keep CPU clipping at the frustum edges to avoid requesting whole islands.
type uvQuery struct {
	mesh        *assets.Mesh
	blocks      []uvBlock
	models      []render.PageModel
	feedback    *render.PageFeedback
	pixels      []float32
	ready, used bool
}

func newUVQuery(r *render.Renderer, blocks []uvBlock) *uvQuery {
	bounds := make([]render.PageBound, len(blocks))
	for i, b := range blocks {
		bounds[i] = render.PageBound{Center: b.min.Add(b.max).Mul(.5), Radius: b.max.Sub(b.min).Len() * .5, Error: 1}
	}
	f, err := r.NewPageFeedback(bounds)
	if err != nil {
		return &uvQuery{}
	}
	return &uvQuery{blocks: blocks, feedback: f, pixels: make([]float32, len(blocks))}
}
func (q *uvQuery) close() {
	if q.feedback != nil {
		_ = q.feedback.Close()
		q.feedback = nil
	}
}
func (p *Plugin) resolveUV(s *streamedColor) {
	for key, q := range s.queries {
		if !q.used {
			q.close()
			delete(s.queries, key)
			continue
		}
		q.used = false
		if q.feedback == nil {
			continue
		}
		fresh, err := q.feedback.Poll(q.pixels, q.models)
		var pixels []float32
		if err != nil {
			q.close()
		} else {
			q.ready = q.ready || fresh
			if q.feedback.Pending() || !q.ready {
				p.pending++
				p.streaming = true
			}
			if q.ready {
				pixels = q.pixels
			}
		}
		for _, model := range q.models {
			for _, v := range p.packet.Views {
				s.visible(q.mesh, q.blocks, visibilityPlanes(v.Proj.Mul4(v.View), model), pixels)
			}
		}
		q.models = q.models[:0]
		q.mesh = nil
	}
}
