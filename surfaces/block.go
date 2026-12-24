package surfaces

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// RoundedBlock describes an axis-aligned solid in mesh-local metres.
// Half is the distance from the centre to each face before rounding.
// UVOffset moves the texture patch without changing the grain scale.
// Color is a linear tint used only by formats with vertex colours.
type RoundedBlock struct {
	Center, Half mgl32.Vec3
	Radius       float32
	UVOffset     mgl32.Vec2
	Color        mgl32.Vec3
}

// AppendTo batches blocks in one tangent-space mesh. The full mesh projects
// each face's 4 by 4 grid onto an inset box with rounded edges. The first
// LOD retains the six flat faces once the bevel is smaller than a pixel.
func (b RoundedBlock) AppendTo(m *gfx.MeshData) error {
	if m == nil || (m.Format != gfx.MeshPosNormalUVTangent && m.Format != gfx.MeshPosNormalUVTangentUV1Color) {
		return fmt.Errorf("rounded block: expected a tangent-space mesh")
	}
	stride := m.Format.Floats()
	if len(m.Vertices)%stride != 0 || uint64(len(m.Vertices)/stride) > math.MaxUint32-120 || len(m.LODs) > 1 {
		return fmt.Errorf("rounded block: invalid mesh size or LOD count")
	}
	center, half, radius := b.Center, b.Half, b.Radius
	if !(radius > 0 && b.UVOffset.LenSqr() <= math.MaxFloat32) {
		return fmt.Errorf("rounded block: invalid radius or texture offset")
	}
	colored := m.Format == gfx.MeshPosNormalUVTangentUV1Color
	var inner mgl32.Vec3
	for axis, h := range half {
		inner[axis] = h - radius
		d := mgl32.Abs(center[axis])
		if !(inner[axis] > 0 && d+h <= math.MaxFloat32 && d+inner[axis] > d && d+inner[axis] < d+h) {
			return fmt.Errorf("rounded block: invalid or unrepresentable dimensions on axis %d", axis)
		}
		if c := b.Color[axis]; colored && !(c >= 0 && c <= 1) {
			return fmt.Errorf("rounded block: invalid colour")
		}
	}
	vertex := func(p, n, t mgl32.Vec3, x, y float32) {
		m.Vertices = append(m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2], x+b.UVOffset[0], y+b.UVOffset[1], t[0], t[1], t[2], 1)
		if colored {
			m.Vertices = append(m.Vertices, 0, 0, b.Color[0], b.Color[1], b.Color[2], 1)
		}
	}
	// A square corner lies (sqrt(3)-1) radii beyond the bevel. Keep
	// separate vertices for the flat face normals at the coarser level.
	if len(m.LODs) == 0 {
		m.LODs = []gfx.MeshLOD{{Indices: append([]uint32(nil), m.Indices...)}}
	}
	lod := &m.LODs[0]
	lod.Error = max(lod.Error, (float32(math.Sqrt(3))-1)*radius)
	for axis := range 3 {
		u, v := (axis+1)%3, (axis+2)%3
		for _, side := range []float32{-1, 1} {
			var dir mgl32.Vec3
			dir[u] = side
			var normal mgl32.Vec3
			normal[axis] = side
			k := uint32(len(m.Vertices) / stride)
			for _, y := range []float32{-half[v], half[v]} {
				for _, x := range []float32{-half[u], half[u]} {
					p := center
					p[axis] += side * half[axis]
					p[u] += side * x
					p[v] += y
					vertex(p, normal, dir, x, y)
				}
			}
			lod.Indices = append(lod.Indices, k, k+1, k+3, k, k+3, k+2)
			for j, y := range [...]float32{-half[v], -inner[v], inner[v], half[v]} {
				for i, x := range [...]float32{-half[u], -inner[u], inner[u], half[u]} {
					var p, q, n mgl32.Vec3
					p[axis], p[u], p[v] = side*half[axis], side*x, y
					for a := range 3 {
						q[a] = max(-inner[a], min(inner[a], p[a]))
						// Use unit offsets. Squaring a very small (or large)
						// bevel during normalization can underflow (or overflow).
						if p[a] != q[a] {
							n[a] = p[a] / half[a]
						}
					}
					n = n.Normalize()
					t := dir.Sub(n.Mul(dir.Dot(n))).Normalize()
					p = center.Add(q).Add(n.Mul(radius))
					k := uint32(len(m.Vertices) / stride)
					vertex(p, n, t, x, y)
					if i > 0 && j > 0 {
						m.Indices = append(m.Indices, k-5, k-4, k, k-5, k, k-1)
					}
				}
			}
		}
	}
	return nil
}
