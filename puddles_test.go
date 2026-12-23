package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestPuddleControls(t *testing.T) {
	var f gpuFrame
	for _, tc := range []struct {
		c    gfx.Climate
		want float32
	}{
		{gfx.Climate{Puddles: .9, PuddleReflections: 2}, 1},
		{gfx.Climate{Puddles: .9, PuddleReflections: .35}, .35},
		{gfx.Climate{Puddles: 1, PuddleReflections: 1, Submerged: .1}, 0},
		{gfx.Climate{Puddles: .2, PuddleReflections: -1}, 0},
		{gfx.Climate{PuddleReflections: 1}, 0},
		{gfx.Climate{}, 0},
	} {
		fillClimate(&f, tc.c)
		if f.WaterLight[2] != tc.want {
			t.Fatal("unexpected reflection gain", tc, f.WaterLight[2])
		}
	}
}

// The lower portion of this view contains only the top of the water.
// Moving clouds above it cannot change these pixels through the camera's
// atmospheric pass or a cloud shadow. They must move in the reflection.
func TestVulkanCloudReflection(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	const w, h = 192, 128
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	o, err := s.r.NewOcean(OceanConfig{Grid: 48, Radius: 80, Amplitude: .015})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.55, 0}, mgl32.Vec3{0, 1.25, -1}, mgl32.Vec3{0, 1, 0})
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{3, 3, 3}}
	p.Environment.Daylight = gfx.Daylight{SunRadius: .012}
	p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.04, .16, .41}, Horizon: mgl32.Vec3{.45, .65, .9}}
	p.Environment.Intensity = 1
	if err := o.Append(p, OceanFrame{Calm: 1}); err != nil {
		t.Fatal(err)
	}
	draw := func(c gfx.CloudLayer) []byte {
		p.Environment.Clouds = c
		p.Frame++
		return s.draw().Pix[w*h*2:]
	}
	clear := draw(gfx.CloudLayer{})
	c := gfx.CloudLayer{BaseHeight: 80, Thickness: 50, Scale: 115, Coverage: .42, Density: .01, Steps: 4}
	before := draw(c)
	c.Offset[0] = 120
	after := draw(c)
	changed := 0
	for i := 0; i < len(before); i += 4 {
		if d := int(before[i]) - int(after[i]); d > 3 || d < -3 {
			changed++
		}
	}
	t.Log("water pixels following clouds", changed)
	if changed < 100 || !bytes.Equal(clear, draw(gfx.CloudLayer{})) {
		t.Fatal("missing or stale cloud reflection")
	}
}

// A red panel reflected into the lower half should follow the actual
// panel when it moves and disappear when the ground dries.
func TestPuddleReflectionPixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	for _, aa := range []AntiAliasing{AAOff, AAFXAA, AATemporal} {
		t.Run(string(aa), func(t *testing.T) { checkPuddleReflection(t, aa) })
	}
}

func checkPuddleReflection(t *testing.T, aa AntiAliasing) {
	const w, h = 192, 128
	s := newStage(t, w, h, Config{AntiAliasing: aa, DisableRayTracing: true, NoBackgroundPrewarm: true})
	mesh := s.mesh(testscene.CubeMesh())
	white := mgl32.Vec4{1, 1, 1, 1}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1, 0}, mgl32.Vec3{0, .94, -1}, mgl32.Vec3{0, 1, 0})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Ambient: .04}
	ground, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.06, .06, .06, 1}, Roughness: .65}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{
		{Mesh: mesh, Color: white, Material: ground, Transform: mgl32.Translate3D(0, -.1, -8).Mul4(mgl32.Scale3D(10, .1, 8))},
		{Mesh: mesh, Color: white, Material: s.unlit(mgl32.Vec4{4, .02, .02, 1})},
	}
	draw := func(wet, gain float32) []byte {
		s.p.Environment.Climate = gfx.Climate{Puddles: wet, PuddleReflections: gain}
		// Start each comparison at the same jitter phase, then resolve
		// with real history so a previous setting cannot bias the result.
		if aa == AATemporal {
			for i := range 2 {
				s.p.Views[0].Lens.Cut = i == 0
				s.p.Frame++
				s.draw()
			}
		}
		s.p.Frame++
		return bytes.Clone(s.draw().Pix)
	}
	for _, side := range []float32{-1, 1} {
		s.p.Instances[1].Transform = mgl32.Translate3D(1.45*side, 1.3, -6).Mul4(mgl32.Scale3D(.94, 1.12, .1))
		if !bytes.Equal(draw(0, 0), draw(0, 1)) {
			t.Fatal("reflected on dry ground")
		}
		plain, reflected := draw(1, 0), draw(1, 1)
		count := 0
		for y := range h {
			for x := range w {
				i := 4 * (y*w + x)
				if int(reflected[i])-int(plain[i]) < 12 {
					continue
				}
				if y < h/2 || (x < w/2) != (side < 0) {
					t.Fatal("reflection outside receiver", x, y)
				}
				count++
			}
		}
		if count < 100 {
			t.Fatal("missing reflected panel", side, count)
		}
		t.Log("reflected pixels", side, count)
	}
}

func TestSharpenThroughFog(t *testing.T) {
	s := newStage(t, 64, 48, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	s.p.Environment.Fog = gfx.VolumetricFog{Color: mgl32.Vec3{.31, .17, .05}, Density: .7, Distance: 12}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{.01, .02, .35, 1}), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -5).Mul4(mgl32.Scale3D(12, 12, .2))}}
	plain := s.draw()
	if err := s.r.SetPostProcess(PostProcess{Sharpen: 1, Aberration: 4}); err != nil {
		t.Fatal(err)
	}
	filtered := s.draw()
	for i, b := range plain.Pix {
		if d := int(filtered.Pix[i]) - int(b); d < -1 || d > 1 {
			t.Fatal("uniform surface changed under fog", i, d)
		}
	}
}
