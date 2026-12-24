package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestCascadeBlendCoverage(t *testing.T) {
	r := &Renderer{cfg: Config{Cascades: 4, ShadowSize: 2048}}
	r.stats.Preset = "Default"
	p := &gfx.FramePacket{}
	p.Sun.Direction = mgl32.Vec3{-.35, -1, .25}
	p.Sun.ShadowDistance = 90
	for _, aspect := range []float32{.6, 1, 2.3} {
		v := gfx.View{View: mgl32.LookAtV(mgl32.Vec3{3, 5, -2}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0}), Proj: gfx.PerspectiveReverseZ(1.1, aspect, .1)}
		var target viewTargets
		r.fitCascades(p, &v, &target)
		if target.cascades != 4 {
			t.Fatal("missing cascades")
		}
		var near float32
		for c := 0; c < 3; c++ {
			far := r.frame.CascadeSplits[c]
			for _, z := range []float32{far - (far-near)*cascadeOverlap, far} {
				for k := range 4 {
					corner := mgl32.Vec4{float32((k&1)*2-1) * z / v.Proj[0], float32(k&2-1) * z / v.Proj[5], -z, 1}
					world := v.View.Inv().Mul4x1(corner)
					for _, layer := range []int{c, c + 1} {
						pos := target.shadowVP[layer].Mul4x1(world)
						if pos[0] < -1 || pos[0] > 1 || pos[1] < -1 || pos[1] > 1 || pos[2] < 0 || pos[2] > 1 {
							t.Fatalf("split %d at %g outside map %d: %v", c, z, layer, pos)
						}
					}
				}
			}
			near = far
		}
	}
}
