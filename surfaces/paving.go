package surfaces

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Paver describes one convex stone in the horizontal XZ plane, in metres.
// Order the corners clockwise in XZ, e.g. (0,0), (0,1), (1,1), (1,0).
// Rise is the height of the flat face above the mortar. Bevel measures
// the inset from each edge. UVOffset selects a patch of the same material.
type Paver struct {
	Corners     [4]mgl32.Vec2
	Rise, Bevel float32
	Color       mgl32.Vec3
	UVOffset    mgl32.Vec2
}

// Paving batches a course of stones above a separate mortar surface at Y=0.
// The second level keeps the individual outlines, colours and UVs while
// dropping the bevel once its maximum vertical deviation is subpixel.
func Paving(label string, stones []Paver) (*gfx.MeshData, error) {
	if len(stones) == 0 || uint64(len(stones)) > math.MaxUint32/30 {
		return nil, fmt.Errorf("paving: invalid stone count %d", len(stones))
	}
	m := &gfx.MeshData{
		Label: label, Format: gfx.MeshPosNormalUVTangentUV1Color,
		Vertices: make([]float32, 0, len(stones)*12*gfx.MeshExtraVertexFloats),
		Indices:  make([]uint32, 0, len(stones)*30),
		LODs:     []gfx.MeshLOD{{Indices: make([]uint32, 0, len(stones)*6)}},
	}
	lod := &m.LODs[0]
	up := mgl32.Vec3{0, 1, 0}
	for i, s := range stones {
		if !(s.Rise > 0 && s.Rise <= math.MaxFloat32 && s.Bevel > 0 && s.Bevel <= math.MaxFloat32 &&
			s.UVOffset.LenSqr() <= math.MaxFloat32) {
			return nil, fmt.Errorf("paving: invalid dimensions or UV offset at stone %d", i)
		}
		for _, v := range s.Color {
			if !(v >= 0 && v <= 1) {
				return nil, fmt.Errorf("paving: invalid colour at stone %d", i)
			}
		}
		var face [4]mgl32.Vec2
		var outward [4]mgl32.Vec3
		for j, p := range s.Corners {
			// Intersect the two parallel offsets on the inside of a
			// corner. A radial shrink would distort long narrow blocks.
			a := s.Corners[(j+3)%4].Sub(p).Normalize()
			b := s.Corners[(j+1)%4].Sub(p).Normalize()
			sine := a[0]*b[1] - a[1]*b[0]
			if !(sine > 1e-4) {
				return nil, fmt.Errorf("paving: expected convex clockwise corners at stone %d", i)
			}
			d := a.Add(b).Mul(s.Bevel / sine)
			face[j] = p.Add(d)
			if !(d.LenSqr() > 0 && d.LenSqr() <= math.MaxFloat32) || face[j] == p {
				return nil, fmt.Errorf("paving: unrepresentable bevel at stone %d", i)
			}
			dir := d.Normalize()
			outward[j] = mgl32.Vec3{-dir[0], 0, -dir[1]}
		}
		base := uint32(i * 12)
		for j, p := range face {
			k := (j + 1) % 4
			if !(face[k].Sub(p).Dot(s.Corners[k].Sub(s.Corners[j])) > 0) {
				return nil, fmt.Errorf("paving: bevel crosses edge at stone %d", i)
			}
		}
		vertex := func(p mgl32.Vec2, y float32, n mgl32.Vec3, shade float32) {
			t := mgl32.Vec3{1, 0, 0}.Sub(n.Mul(n[0])).Normalize()
			uv := p.Add(s.UVOffset)
			c := s.Color.Mul(shade)
			m.Vertices = append(m.Vertices, p[0], y, p[1], n[0], n[1], n[2], uv[0], uv[1],
				t[0], t[1], t[2], -1, 0, 0, c[0], c[1], c[2], 1)
		}
		slope := min(1.6, s.Rise/s.Bevel)
		for _, p := range face {
			vertex(p, s.Rise, up, 1)
		}
		for j, p := range s.Corners {
			vertex(p, 0, up.Add(outward[j].Mul(slope)).Normalize(), .54)
		}
		for _, p := range s.Corners {
			vertex(p, s.Rise, up, .96)
		}
		m.Indices = append(m.Indices, base, base+1, base+2, base, base+2, base+3)
		for j := range uint32(4) {
			a, b := base+j, base+(j+1)%4
			m.Indices = append(m.Indices, a, a+4, b+4, a, b+4, b)
		}
		lod.Indices = append(lod.Indices, base+8, base+9, base+10, base+8, base+10, base+11)
		lod.Error = max(lod.Error, s.Rise)
	}
	return m, nil
}
