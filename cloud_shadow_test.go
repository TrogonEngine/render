package render

import (
	"bytes"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestCloudShadowUniform(t *testing.T) {
	layer := gfx.CloudLayer{Density: .01, Thickness: 1, Coverage: .2}
	check := func(want float32) {
		t.Helper()
		var f gpuFrame
		fillWeather(&f, gfx.Wind{}, layer)
		if f.CloudSteps[3] != want {
			t.Fatalf("shadow strength %g, want %g for %+v", f.CloudSteps[3], want, layer)
		}
	}
	check(0)
	layer.ShadowStrength = -1
	check(0)
	layer.ShadowStrength = .6
	check(.6)
	layer.ShadowStrength = 2
	check(1)
	layer.Coverage = 0
	check(0)
	layer.Coverage, layer.Density = 1, 0
	check(0)
	layer.Density, layer.Thickness = 1, 0
	check(0)
}

// Look straight down at a sunlit plane. No camera ray can reach the
// overhead bank. Only light travelling from the sun crosses the clouds.
func cloudGround(t testing.TB, w, h uint32) (*gfx.FramePacket, func() []byte) {
	t.Helper()
	r := cloudRenderer(t)
	id, err := r.CreateMesh(&gfx.MeshData{Label: "ground", Vertices: []float32{
		-32, 0, 32, 0, 1, 0,
		32, 0, 32, 0, 1, 0,
		32, 0, -32, 0, 1, 0,
		-32, 0, -32, 0, 1, 0,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	p.Views[0].Width, p.Views[0].Height = w, h
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 16, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	p.Environment.NoBloom, p.Environment.NoAO = true, true
	img := make([]byte, w*h*4)
	return p, func() []byte {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
}

func TestCloudShadowImage(t *testing.T) {
	p, draw := cloudGround(t, 64, 32)
	clear := bytes.Clone(draw())
	a := Atmosphere{Clouds: gfx.CloudLayer{BaseHeight: 24, Thickness: 8, Density: .5, Coverage: .42, Scale: 4}}
	f := AtmosphereFrame{}
	p.Environment.Wind.Velocity = mgl32.Vec2{2, -1}
	apply := func() []byte {
		a.Apply(&p.Environment, f)
		return draw()
	}
	if !bytes.Equal(clear, apply()) {
		t.Fatal("clouds darkened the ground by default")
	}
	a.Clouds.ShadowStrength = 1
	shadow := bytes.Clone(apply())
	var dark, lit int
	for i := 0; i < len(clear); i += 4 {
		if shadow[i] > clear[i] {
			t.Fatal("shadow brightened a pixel")
		}
		if clear[i]-shadow[i] > 10 {
			dark++
		}
		if clear[i] == shadow[i] {
			lit++
		}
	}
	if dark < 100 || lit < 100 {
		t.Fatalf("expected broken shade, got %d shaded and %d untouched pixels", dark, lit)
	}
	f.Seconds = 4
	if bytes.Equal(shadow, apply()) {
		t.Fatal("shadow did not move with the wind")
	}
	f.Origin = [2]float64{8, -4}
	a.Clouds.Steps = 1
	p.Environment.HalfResolutionAtmosphere = true
	if !bytes.Equal(shadow, apply()) {
		t.Fatal("compensated drift or view sampling changed shadows")
	}
	f.NoClouds = true
	if !bytes.Equal(clear, apply()) {
		t.Fatal("stale shadow after clearing the layer")
	}
	f.NoClouds = false
	a.Clouds.BaseHeight = -12
	if !bytes.Equal(clear, apply()) {
		t.Fatal("shadow cast upwards through the ground")
	}

	// Raising the bank along an oblique light ray must translate the
	// shadow by the same amount as shifting the noise offset.
	p.Sun.Direction = mgl32.Vec3{-1, -1, 0}
	a.Clouds.BaseHeight = 24
	oblique := bytes.Clone(apply())
	a.Clouds.BaseHeight += 8
	if bytes.Equal(oblique, apply()) {
		t.Fatal("ignored sun direction")
	}
	f.Origin[0] -= 8
	if !bytes.Equal(oblique, apply()) {
		t.Fatal("shadow projection drifted from the sun ray")
	}
}

// Test direct fog lighting without any surface to receive a shadow.
func TestCloudShadowFog(t *testing.T) {
	p, draw := cloudGround(t, 32, 16)
	p.Instances = nil
	p.Environment.Clouds = gfx.CloudLayer{BaseHeight: 24, Thickness: 8, Density: 1, Coverage: 1}
	p.Environment.Fog = gfx.VolumetricFog{Density: .1, Sun: .3, Distance: 12, Color: mgl32.Vec3{.08, .1, .12}}
	for _, half := range []bool{false, true} {
		p.Environment.HalfResolutionAtmosphere = half
		if half {
			p.Environment.Fog.NoiseScale, p.Environment.Fog.Variation = .2, .5
		}
		p.Environment.Clouds.ShadowStrength = 0
		lit := bytes.Clone(draw())
		p.Environment.Clouds.ShadowStrength = 1
		if shaded := draw(); shaded[0] >= lit[0] {
			t.Fatalf("fog unaffected by clouds, half=%v", half)
		}
		p.Environment.Fog.Sun = 0
		ambient := bytes.Clone(draw())
		p.Environment.Clouds.ShadowStrength = 0
		if !bytes.Equal(ambient, draw()) {
			t.Fatal("clouds attenuated ambient fog")
		}
		p.Environment.Fog.Sun = .3
	}
}

// Compare the same moving bank and receiver, including synchronous readback.
// The mist case exercises the additional light samples along each view ray.
func BenchmarkCloudShadows(b *testing.B) {
	p, draw := cloudGround(b, 800, 400)
	p.Environment.Clouds = gfx.CloudLayer{BaseHeight: 24, Thickness: 8, Density: .1, Coverage: .42, Scale: 4}
	for _, c := range []struct {
		name     string
		strength float32
		fog      bool
	}{
		{"Surface/Off", 0, false}, {"Surface/On", 1, false},
		{"Mist/Off", 0, true}, {"Mist/On", 1, true},
	} {
		b.Run(c.name, func(b *testing.B) {
			p.Environment.Clouds.ShadowStrength = c.strength
			p.Environment.Fog = gfx.VolumetricFog{}
			if c.fog {
				p.Environment.Fog = gfx.VolumetricFog{Density: .05, Sun: .2, NoiseScale: .2, Variation: .6, Distance: 16, Steps: 24}
			}
			for range 4 {
				draw()
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				p.Environment.Clouds.Offset[0] = float32(i) * .025
				draw()
			}
		})
	}
}
