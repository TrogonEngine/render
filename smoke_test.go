package render

import (
	"errors"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestSmokeCommands(t *testing.T) {
	d := null.New(null.Config{})
	if _, err := New(d, Config{SmokeGrid: 16}); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal("expected compute capability check", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []gfx.Backend{gfx.BackendVulkan, gfx.BackendDX12, gfx.BackendMetal} {
		t.Run(string(backend), func(t *testing.T) {
			dev := &computeRecorder{Device: null.New(null.Config{}), backend: backend, dispatches: make(map[string]int)}
			r, err := New(dev, Config{SmokeGrid: 9, GroundGrid: 32, NoBackgroundPrewarm: true})
			if err != nil {
				t.Fatal(err)
			}
			defer closeAll(t, r, dev.Device)
			if err = r.StepSmoke(SmokeStep{Width: 1, Seconds: .1, Sources: []SmokeSource{{Radius: .01}}}); err == nil || len(dev.dispatches) != 0 {
				t.Fatal("invalid source dispatched")
			}
			for range 2 {
				if err = r.StepSmoke(SmokeStep{Width: 2, Seconds: .05}); err != nil {
					t.Fatal(err)
				}
			}
			for label, count := range map[string]int{"cs_smoke_clear": 1, "cs_advect": 2, "cs_divergence": 2, "cs_pressure": 14, "cs_project": 2} {
				if dev.dispatches["smoke."+label] != count {
					t.Fatal(dev.dispatches)
				}
			}
		})
	}
}

func TestVulkanSmoke(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires desktop compute")
	}
	const n = 17
	s := newStage(t, 80, 80, Config{SmokeGrid: n, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	f := SmokeStep{Min: mgl32.Vec3{-2, -2, -6}, Width: 4, Seconds: .05, Sources: []SmokeSource{{Position: mgl32.Vec3{0, 0, -4}, Radius: .72, Heat: 10, Density: 6, Updraft: 4}}}
	advance := func(k int) {
		for range k {
			if err := s.r.StepSmoke(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() (float32, float32) {
		data := make([]byte, n*n*n*32)
		if err := s.r.dev.(gfx.BufferReader).ReadBuffer(s.r.shared.smoke.buffer[0], 0, data); err != nil {
			t.Fatal(err)
		}
		var mass, y float32
		for i := range n * n * n {
			v := readStreamFloat(data[i*32+12:])
			if !(v >= 0 && v <= 12) {
				t.Fatal("unstable field", i, v)
			}
			mass += v
			y += float32(i/n%n) * v
		}
		return mass, y / max(mass, 1e-10)
	}
	empty := s.draw().NRGBAAt(40, 40)
	advance(5)
	lit := s.draw().NRGBAAt(40, 40)
	mass, center := read()
	if mass <= 0 || int(lit.R) < int(empty.R)+60 || lit.R <= lit.B {
		t.Fatal("missing fire", mass, empty, lit)
	}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{0, 0, 0, 1}), Transform: mgl32.Translate3D(0, 0, -1.4).Mul4(mgl32.Scale3D(.7, .7, .05)), Color: mgl32.Vec4{1, 1, 1, 1}}}
	if blocked := s.draw().NRGBAAt(40, 40); blocked.R > 10 {
		t.Fatal("fire through wall", blocked)
	}
	f.Sources = nil
	advance(7)
	after, higher := read()
	if !(after > 0 && after < mass && higher > center+.05) {
		t.Fatal("expected buoyant decay", mass, center, after, higher)
	}
	f.Reset = true
	advance(1)
	if mass, _ := read(); mass != 0 {
		t.Fatal("retained smoke", mass)
	}
}
