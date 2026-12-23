package render

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestVulkanNightStreet(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	const side = 128
	map256 := new(Projector)
	for i := range map256.Pixels {
		if i%256 < 128 {
			map256.Pixels[i] = 255
		}
	}
	s := newStage(t, side, side, Config{Projectors: []*Projector{map256}, PixelLights: 8, GPUClusters: true, LocalLights: 256, AntiAliasing: AAOff, NoBackgroundPrewarm: true, DisableRayTracing: true})
	p := s.p
	white := mgl32.Vec3{1, 1, 1}
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 6, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.QuadMesh()), Transform: mgl32.Scale3D(12, 1, 36), Color: white.Vec4(1)}}
	lamp := gfx.Light{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 4, 0}, Direction: mgl32.Vec3{0, -1, 0}, Intensity: 18, Range: 12, Color: white, Inner: .65, Outer: .78}
	p.Lights = []gfx.Light{lamp}
	base := s.draw()
	p.Lights[0].Pattern = 0x3333
	pattern := s.draw()
	a, b := pattern.NRGBAAt(38, 64).R, pattern.NRGBAAt(90, 64).R
	if min(a, b) > 12 || max(a, b) < 120 || base.NRGBAAt(38, 64).R < 120 || base.NRGBAAt(90, 64).R < 120 {
		t.Fatal("projection", a, b, base.NRGBAAt(38, 64))
	}
	p.Lights[0] = lamp
	p.Lights[0].Projector = 1
	projected := s.draw()
	left, right := projected.NRGBAAt(38, 64).R, projected.NRGBAAt(90, 64).R
	if min(left, right) > 12 || max(left, right) < 120 {
		t.Fatal("image projection", left, right)
	}
	p.Lights[0] = lamp
	p.Lights[0].Profile = mgl32.Vec4{0, 1, 1, 1}
	curve := s.draw()
	if curve.NRGBAAt(64, 64).R > 30 || curve.NRGBAAt(100, 64).R < 110 {
		t.Fatal("profile", curve.NRGBAAt(64, 64), curve.NRGBAAt(100, 64))
	}
	p.Lights[0] = lamp
	p.Environment.Fog = gfx.VolumetricFog{Density: .08, BaseHeight: 6, Distance: 20, Steps: 18}
	dark := s.draw().NRGBAAt(56, 64).R
	p.Lights[0].Volumetric = .05
	bright := s.draw().NRGBAAt(56, 64).R
	if int(bright)-int(dark) < 8 || s.r.frame.FogLampCount != 1 {
		t.Fatal("volumetric scattering", dark, bright, s.r.frame.FogLampCount)
	}
	t.Logf("projected sides %d/%d, angular center %d, fog %d to %d", a, b, curve.NRGBAAt(64, 64).R, dark, bright)
	p.Environment.Fog = gfx.VolumetricFog{}
	p.Lights = nil
	for i := range 1536 {
		l := lamp
		l.Intensity = .6
		l.Color = mgl32.Vec3{1, 0, 0}
		if i >= 8 {
			l.Color = mgl32.Vec3{0, 0, 1}
			l.Intensity = .59
		}
		p.Lights = append(p.Lights, l)
	}
	first := s.draw()
	pixel := first.NRGBAAt(64, 64)
	if pixel.R < 80 || pixel.B > 5 {
		t.Fatal("light budget", pixel)
	}
	for i := 8; i < len(p.Lights); i++ {
		p.Lights[i].Intensity = .61
	}
	if !bytes.Equal(first.Pix, s.draw().Pix) {
		t.Fatal("near tie displaced selected lights")
	}
	for i := 8; i < len(p.Lights); i++ {
		p.Lights[i].Intensity = .9
	}
	if x := s.draw().NRGBAAt(64, 64); x.B < 100 || x.R > 5 {
		t.Fatal("stale selection", x)
	}
	p.Environment.Fog = gfx.VolumetricFog{Density: .035, BaseHeight: 6, Distance: 20, Steps: 16}
	for i := range p.Lights {
		l := &p.Lights[i]
		l.Position = mgl32.Vec3{float32(i%2)*4 - 2, 4, 2 - float32(i%48)/2}
		l.Color = mgl32.Vec3{1, .45, .12}
		l.Intensity = 2
		if i < 48 {
			l.Volumetric = .24
		}
		l.Pattern = 0xeff7
		l.Profile = mgl32.Vec4{1, .9, .65, .2}
	}
	var total time.Duration
	var before []byte
	for frame := range 24 {
		z := 6 - float32(frame)*.3
		p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 2, z}, mgl32.Vec3{0, 0, z - 6}, mgl32.Vec3{0, 1, 0})
		p.Frame++
		if err := s.r.CaptureNextFrame(func(rows []PassSample, err error) {
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				total += row.GPU
			}
		}); err != nil {
			t.Fatal(err)
		}
		pic := s.draw()
		if s.r.frame.FogLampCount != uint32(MaxVolumetricLights) || s.r.frame.PixelLights != 8 || !s.r.views[0].lb.gpu.rank.active {
			t.Fatal("missing budgets")
		}
		if frame == 0 {
			before = pic.Pix
		}
		if frame == 23 && bytes.Equal(before, pic.Pix) {
			t.Fatal("frozen street")
		}
	}
	if total == 0 {
		t.Fatal("no GPU timings")
	}
	t.Log("24 frames, 1536 candidates, 8 evaluations per fragment, mean timed GPU passes", total/24)
}
