package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// RecessedDisplay projects a single front-on image onto the five inside
// faces of an open box. It matches the image from (0,0,eyeDistance) and
// provides parallax and real depth for props as the camera moves. The
// opening is centred on the origin facing +Z. All dimensions are in metres.
// Use a material with ordinary UVs and no alpha cutout.
func RecessedDisplay(width, height, depth, eyeDistance float32) (*gfx.MeshData, error) {
	for _, v := range []float32{width, height, depth, eyeDistance} {
		if !(v >= .001 && v <= 1e5) {
			return nil, fmt.Errorf("render: display dimensions and viewing distance must be between 0.001 and 100000 metres")
		}
	}
	type vec = mgl32.Vec3
	m := &gfx.MeshData{Label: "recessed display", Format: gfx.MeshPosNormalUVTangent}
	// Both coordinates vary with depth. Long triangles across a whole
	// wall would make straight features in the picture appear to wobble.
	strips := min(64, max(8, int(math.Ceil(40*float64(depth/eyeDistance)))))
	const across = 16
	grid := func(origin, right, up vec, cols, rows int) {
		first := uint32(len(m.Vertices) / 12)
		t := right.Normalize()
		n := t.Cross(up.Normalize())
		for j := 0; j <= rows; j++ {
			base := origin.Add(up.Mul(float32(j) / float32(rows)))
			for i := 0; i <= cols; i++ {
				p := base.Add(right.Mul(float32(i) / float32(cols)))
				f := eyeDistance / (eyeDistance - p[2])
				u, v := .5+p[0]*f/width, .5-p[1]*f/height
				m.Vertices = append(m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2], u, v, t[0], t[1], t[2], -1)
				if j < rows && i < cols {
					a := first + uint32(j*(cols+1)+i)
					b := a + uint32(cols+1)
					m.Indices = append(m.Indices, a, a+1, b+1, a, b+1, b)
				}
			}
		}
	}
	x, y := width*.5, height*.5
	right, up, in := vec{width, 0, 0}, vec{0, height, 0}, vec{0, 0, -depth}
	grid(vec{-x, -y, -depth}, right, up, 1, 1)
	grid(vec{-x, -y, 0}, in, up, strips, across)
	grid(vec{x, -y, -depth}, in.Mul(-1), up, strips, across)
	grid(vec{-x, -y, 0}, right, in, across, strips)
	grid(vec{-x, y, -depth}, right, in.Mul(-1), across, strips)
	return m, nil
}
