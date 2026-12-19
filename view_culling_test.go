package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Many small batches stress the per-batch near-plane check in the
// depth and opaque passes. Include near-plane and side-plane rejects.
func BenchmarkViewBatchCulling(b *testing.B) {
	const n = 4096
	var r Renderer
	var view viewTargets
	vp := gfx.PerspectiveReverseZ(1, 2, .1).Mul4(mgl32.HomogRotate3DY(.42))
	view.frustum = cameraFrustum(vp, false)
	for i := range n {
		r.order = append(r.order, int32(i))
		r.spheres = append(r.spheres, mgl32.Vec4{float32(i%31) - 15, 0, float32(i%23) - 18, .5})
	}
	count := 0
	b.ReportAllocs()
	for b.Loop() {
		count = 0
		for i := range n {
			if r.batchInView(batch{first: uint32(i), count: 1}, &view) {
				count++
			}
		}
	}
	if count == 0 || count == n {
		b.Fatal(count)
	}
}

// Exercise both cascade and local-light culling, with instances spread
// across the map, near its centre or far outside the light's reach.
func BenchmarkShadowCulling(b *testing.B) {
	const n = 4096
	for _, tc := range []struct {
		name          string
		width, radius float32
	}{
		{"cascade", 31, 0}, {"local", 31, 9}, {"localDense", 12, 9}, {"localSparse", 96, 9},
	} {
		b.Run(tc.name, func(b *testing.B) {
			planes := casterPlanes(sunMatrix(mgl32.Vec3{}, mgl32.Vec3{0, -1, 0}, 10, 1024))
			reach := mgl32.Vec4{0, 0, 0, tc.radius}
			spheres := make([]mgl32.Vec4, n)
			for i := range spheres {
				x := float32(i%64) - 31.5
				z := float32(i/64) - 31.5
				spheres[i] = mgl32.Vec4{x * tc.width / 64, 0, z * tc.width / 64, .5}
			}
			count := 0
			b.ReportAllocs()
			for b.Loop() {
				count = 0
				for _, s := range spheres {
					if planes.inside(s) && reaches(s, reach) {
						count++
					}
				}
			}
			if count == 0 {
				b.Fatal(count)
			}
		})
	}
}
