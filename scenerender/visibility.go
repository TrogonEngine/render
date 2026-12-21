package scenerender

import (
	"encoding/binary"
	"image"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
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

func visibleUV(m *assets.Mesh, blocks []uvBlock, clip mgl32.Mat4, extent int) image.Rectangle {
	x, y, z, w := clip.Row(0), clip.Row(1), clip.Row(2), clip.Row(3)
	planes := [...]mgl32.Vec4{w.Add(x), w.Sub(x), w.Add(y), w.Sub(y), z, w.Sub(z)}
	bounds := uvBounds{lo: mgl32.Vec2{math.MaxFloat32, math.MaxFloat32}, hi: mgl32.Vec2{-math.MaxFloat32, -math.MaxFloat32}}
blocks:
	for _, b := range blocks {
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
		if n == 0 {
			bounds.add(b.uv.lo)
			bounds.add(b.uv.hi)
		} else {
			for j := b.first; j < b.end; j += 3 {
				bounds.triangle(m, j, b.offset, partial[:n])
			}
		}
	}
	if bounds.lo[0] > bounds.hi[0] {
		return image.Rectangle{}
	}
	// A repeated interval crossing a seam needs both ends of the
	// texture. Request that entire axis, keeping the other axis tight.
	span := func(axis int) (int, int) {
		lo, hi := bounds.lo[axis], bounds.hi[axis]
		offset := float32(math.Floor(float64(lo)))
		lo, hi = lo-offset, hi-offset
		if hi > 1 {
			return 0, extent
		}
		return min(extent-1, int(lo*float32(extent))), min(extent, int(hi*float32(extent))+1)
	}
	x0, x1 := span(0)
	y0, y1 := span(1)
	return image.Rect(x0, y0, x1, y1)
}

func (p *Plugin) queueColor(e *meshEntry, in gfx.Instance, pages *streamedColor) {
	m, ok := p.reg.Mesh(e.h)
	full := image.Rect(0, 0, pages.extent, pages.extent)
	if !ok || p.reg.Status(e.h).Revision != e.rev || len(p.packet.Views) == 0 || len(m.Morphs) != 0 || !pagedLayout(m.Layout) {
		pages.region = full
		return
	}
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
	for _, v := range p.packet.Views {
		clip := v.Proj.Mul4(v.View).Mul4(in.Transform)
		pages.region = pages.region.Union(visibleUV(m, *blocks, clip, pages.extent))
		if pages.region == full {
			break
		}
	}
}
