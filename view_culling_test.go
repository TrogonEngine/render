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
