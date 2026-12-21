package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestVulkanReference(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("Vulkan")
	}
	s := newStage(t, 80, 80, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, HardwareRayQueries: true})
	p := s.p
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: white.Vec3(), Ambient: .1, Shadows: true}
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{1, 0, 0}, Intensity: 2, Range: 8, Color: white.Vec3()}}
	p.Instances = []gfx.Instance{{MotionID: 7, Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, .4, .1, 1}}}
	old := *p
	old.Instances = append([]gfx.Instance(nil), p.Instances...)
	old.Instances[0].Transform[12] = -.2
	settings := ReferenceSettings{Previous: &old, Samples: 4, Bounces: 3, Seed: 5}
	trace := func() *ReferenceFrame {
		f, err := s.r.TraceReference(t.Context(), p, settings)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	f := trace()
	idx := 40*80 + 40
	px := f.Pixels[idx]
	t.Log("native", s.r.HardwareRayQueriesActive(), "center", px)
	if px.Depth <= 1 || px.Depth >= 3 || px.Object != 1 || px.LightMask != 1 || px.Sun < .9 || px.Layers == 0 || px.Normal[2] < .9 || px.Motion[0] > -2 || px.Direct[0] < .2 || px.Indirect[0] < .02 || f.Pixels[0].Object != 0 {
		t.Fatal(px)
	}
	if other := trace().Pixels[idx]; other != px {
		t.Fatal("replay", px, other)
	}
	settings.Bounces = 1
	if direct := trace().Pixels[idx]; direct.Indirect.LenSqr() != 0 || direct.Direct != px.Direct {
		t.Fatal("bounce", direct)
	}
}
