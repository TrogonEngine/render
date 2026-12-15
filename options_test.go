package render

import (
	"image"
	"math"
	"os"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func litPacket(m gfx.MeshID) *gfx.FramePacket {
	p := packet([]gfx.MeshID{m}, 1)
	p.Views[0].Width, p.Views[0].Height = 320, 180
	p.Sun.Shadows = true
	p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 2, 0}, Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 10, Range: 50, Shadows: true}}
	return p
}

func TestEffectsAndScaleAtRunTime(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 2}, Config{})
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := litPacket(m)
	draw := func() *viewTargets {
		t.Helper()
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		return &r.views[0]
	}
	check := func(what string, shadows, ao, bloom bool, w uint32) {
		t.Helper()
		v := draw()
		if (v.cascades > 0) != shadows || (v.slots > 0) != shadows || (r.frame.Soft[1] > 0) != shadows ||
			(r.frame.Soft[2] == 1) != ao || v.bloomOn != bloom || v.w != w {
			t.Errorf("%s: cascades %d slots %d contact %g ao %g bloom %v width %d", what, v.cascades, v.slots, r.frame.Soft[1], r.frame.Soft[2], v.bloomOn, v.w)
		}
	}
	if err := r.SetPreset("Default"); err != nil {
		t.Fatal(err)
	}
	check("all on", true, true, true, 320)
	for _, e := range [][3]bool{{false, true, true}, {true, false, true}, {true, true, false}, {false, false, false}, {true, true, true}} {
		if err := r.SetEffects(e[0], e[1], e[2]); err != nil {
			t.Fatal(err)
		}
		check("effects", e[0], e[1], e[2], 320)
		if s, a, b := r.Effects(); [3]bool{s, a, b} != e {
			t.Error("Effects", s, a, b)
		}
	}
	for _, s := range []struct {
		scale float32
		w     uint32
	}{{.5, 160}, {.75, 240}, {1, 320}, {.5, 160}, {0, 320}} {
		if err := r.SetResolutionScale(s.scale); err != nil {
			t.Fatal(err)
		}
		check("scale", true, true, true, s.w)
	}
	// The player's scale wins over Low's own three quarters.
	if err := r.SetPreset("Low"); err != nil {
		t.Fatal(err)
	}
	for scale, w := range map[float32]uint32{1: 320, .5: 160, 0: 240} {
		if err := r.SetResolutionScale(scale); err != nil {
			t.Fatal(err)
		}
		if v := draw(); v.w != w {
			t.Errorf("Low at scale %g: width %d, want %d", scale, v.w, w)
		}
	}
	for _, bad := range []float32{.3, 2, -1} {
		if r.SetResolutionScale(bad) == nil {
			t.Error("accepted scale", bad)
		}
	}
	for _, bad := range []float32{9, -9, float32(math.NaN())} {
		if r.SetExposure(bad) == nil {
			t.Error("accepted exposure", bad)
		}
	}
}

// Ray tracing draws the shadows and the occlusion, so switching either off
// must not leave it drawing them anyway.
func TestEffectsStopRayTracing(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 2}, Config{})
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := litPacket(m)
	if err := r.SetPreset("High"); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ shadows, ao bool }{{true, true}, {false, true}, {true, false}, {true, true}} {
		if err := r.SetEffects(tc.shadows, tc.ao, true); err != nil {
			t.Fatal(err)
		}
		want := tc.shadows && tc.ao
		on := false
		// The ray tracing pipelines build in the background.
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if on = r.views[0].rtOn; on == want || time.Now().After(deadline) {
				break
			}
		}
		if on != want {
			t.Errorf("%+v: ray tracing %v", tc, on)
		}
	}
}

// Exposure in stops, on real pixels: one stop is a factor of two before
// the tone curve, and it multiplies the packet's own exposure.
func TestExposureStops(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{AntiAliasing: AAOff, ShadowSize: 64, ProbeSize: 16, TargetBucket: 32})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 64, 64
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Views[0].Width, p.Views[0].Height = w, h
	p.Views[0].Proj = gfx.PerspectiveReverseZ(1, 1, .1)
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -2)
	p.Sun.Ambient = .3
	p.Environment.NoBloom = true
	mean := func(ev, packetExposure float32) (sum float64) {
		t.Helper()
		if err := r.SetExposure(ev); err != nil {
			t.Fatal(err)
		}
		p.Environment.Exposure = packetExposure
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err := r.ReadView(0, img.Pix); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(img.Pix); i += 4 {
			sum += float64(img.Pix[i]) + float64(img.Pix[i+1]) + float64(img.Pix[i+2])
		}
		return sum
	}
	dark, plain, bright := mean(-1, 1), mean(0, 1), mean(1, 1)
	if !(dark < plain*.95 && bright > plain*1.05) {
		t.Fatalf("-1 EV %g, 0 EV %g, +1 EV %g", dark, plain, bright)
	}
	if got := mean(0, 2); got != bright {
		t.Errorf("packet exposure 2 draws %g, +1 EV %g", got, bright)
	}
	if got := mean(0, 1); got != plain {
		t.Errorf("0 EV did not restore the image: %g, want %g", got, plain)
	}
}
