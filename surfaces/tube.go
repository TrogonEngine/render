package surfaces

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Tube sweeps a circular section along a centreline in metres. Closed paths
// join the last point to the first automatically. Open ends are uncapped.
// Use even Sides >= 6 so the far mesh can reuse every other vertex.
type Tube struct {
	Path   []mgl32.Vec3
	Radius float32
	Sides  int
	Closed bool
	Color  mgl32.Vec3
}

// AppendTo batches tubes in the same tangent-space formats as RoundedBlock.
// UVs measure distance along the path and around the circumference in metres.
// Sample bends finely enough that the inside of the bend clears the radius.
func (tube Tube) AppendTo(m *gfx.MeshData) error {
	if m == nil || (m.Format != gfx.MeshPosNormalUVTangent && m.Format != gfx.MeshPosNormalUVTangentUV1Color) || len(m.LODs) > 1 {
		return fmt.Errorf("tube: expected a tangent-space mesh with at most one LOD")
	}
	path, sides, r := tube.Path, tube.Sides, tube.Radius
	n := len(path)
	if n < 2 || tube.Closed && n < 3 || sides < 6 || sides%2 != 0 || sides > 256 || !(r > 0 && r <= math.MaxFloat32/(2*math.Pi)) {
		return fmt.Errorf("tube: invalid path length, side count or radius")
	}
	rows := n
	if tube.Closed {
		rows++
	}
	stride := m.Format.Floats()
	if len(m.Vertices)%stride != 0 || uint64(len(m.Vertices)/stride)+uint64(rows)*uint64(sides+1) > math.MaxUint32 {
		return fmt.Errorf("tube: invalid mesh size")
	}
	colored := m.Format == gfx.MeshPosNormalUVTangentUV1Color
	if colored {
		for _, v := range tube.Color {
			if !(v >= 0 && v <= 1) {
				return fmt.Errorf("tube: invalid colour")
			}
		}
	}
	// Bisect the directions, independent of unequal segment lengths.
	dist := make([]float32, rows)
	tangents := make([]mgl32.Vec3, n)
	for i := 1; i < rows; i++ {
		d := path[i%n].Sub(path[i-1])
		length := d.Len()
		dist[i] = dist[i-1] + length
		if !(dist[i] > dist[i-1] && dist[i] <= math.MaxFloat32) {
			return fmt.Errorf("tube: invalid segment at point %d", i-1)
		}
		unit := d.Mul(1 / length)
		tangents[i-1] = tangents[i-1].Add(unit)
		tangents[i%n] = tangents[i%n].Add(unit)
	}
	for i, t := range tangents {
		if !(t.LenSqr() > 1e-8) {
			return fmt.Errorf("tube: reversal at point %d", i)
		}
		tangents[i] = t.Normalize()
	}
	// Carry a radial vector through each bend by the shortest rotation.
	// Unlike a curvature normal this also works on straight and S bends.
	radial := make([]mgl32.Vec3, rows)
	axis := mgl32.Vec3{0, 0, 1}
	if mgl32.Abs(tangents[0][2]) > .9 {
		axis = mgl32.Vec3{0, 1, 0}
	}
	radial[0] = tangents[0].Cross(axis).Normalize()
	for i := 1; i < rows; i++ {
		a, b := tangents[i-1], tangents[i%n]
		v := radial[i-1]
		if 1+a.Dot(b) < 1e-6 {
			return fmt.Errorf("tube: opposing tangents at point %d", i)
		}
		next := v.Sub(a.Add(b).Mul(v.Dot(b) / (1 + a.Dot(b))))
		radial[i] = next.Sub(b.Mul(next.Dot(b))).Normalize()
	}
	if tube.Closed {
		// Distribute residual roll over the full length of a spatial loop.
		a, b := radial[n], radial[0]
		roll := math.Atan2(float64(tangents[0].Dot(a.Cross(b))), float64(a.Dot(b)))
		for i := 1; i < n; i++ {
			s, c := math.Sincos(roll * float64(dist[i]/dist[n]))
			radial[i] = radial[i].Mul(float32(c)).Add(tangents[i].Cross(radial[i]).Mul(float32(s)))
		}
		radial[n] = b
	}
	if len(m.LODs) == 0 {
		m.LODs = []gfx.MeshLOD{{Indices: append([]uint32(nil), m.Indices...)}}
	}
	lod := &m.LODs[0]
	lod.Error = max(lod.Error, r*float32(1-math.Cos(2*math.Pi/float64(sides))))
	for i, u := range dist {
		t, h := tangents[i%n], radial[i]
		k := t.Cross(h)
		first := uint32(len(m.Vertices) / stride)
		for j := 0; j <= sides; j++ {
			theta := 2 * math.Pi * float64(j) / float64(sides)
			s, c := math.Sincos(theta)
			if j == sides {
				s, c = 0, 1
			}
			normal := h.Mul(float32(c)).Add(k.Mul(float32(s)))
			p := path[i%n].Add(normal.Mul(r))
			m.Vertices = append(m.Vertices, p[0], p[1], p[2], normal[0], normal[1], normal[2], u, r*float32(theta), t[0], t[1], t[2], -1)
			if colored {
				m.Vertices = append(m.Vertices, 0, 0, tube.Color[0], tube.Color[1], tube.Color[2], 1)
			}
			if i > 0 && j > 0 {
				end := first + uint32(j)
				prev := end - uint32(sides+1)
				m.Indices = append(m.Indices, prev-1, prev, end-1, end-1, prev, end)
				if j%2 == 0 {
					lod.Indices = append(lod.Indices, prev-2, prev, end-2, end-2, prev, end)
				}
			}
		}
	}
	return nil
}
