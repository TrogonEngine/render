package render

import (
	"bytes"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestSeaNeedsCompute(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	if _, err := r.NewOcean(OceanConfig{Sea: &SeaConfig{}}); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := r.NewOcean(OceanConfig{Sea: &SeaConfig{Wind: 90}}); err == nil || errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal("accepted a wind of 90 m/s", err)
	}
}

func seaStage(t *testing.T, w, h int, cfg OceanConfig) (*stage, *Ocean, gfx.BufferReader) {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true, DisableRayTracing: true})
	dev := s.r.dev
	s.r.dev = inspectStreamBuffer{dev}
	o, err := s.r.NewOcean(cfg)
	s.r.dev = dev
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = o.Close() })
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.4, -.5, .2}, Color: mgl32.Vec3{3, 3, 3}}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.1, .3, .7}, Horizon: mgl32.Vec3{.6, .7, .8}, Ground: mgl32.Vec3{.05, .1, .1}}
	return s, o, dev.(gfx.BufferReader)
}

// A boat that rides HeightAt stays on the water that is drawn.
func TestVulkanSeaAgreesWithCPU(t *testing.T) {
	for _, c := range []struct {
		name  string
		sea   SeaConfig
		calm  float32
		bed   func(x, z float32) float32
		wakes []Wake
	}{
		{name: "breeze", sea: SeaConfig{Wind: 8, Seed: 1}},
		{name: "storm", sea: SeaConfig{Wind: 20, Fetch: 500e3, Seed: 2}},
		{name: "beach", sea: SeaConfig{Wind: 10, Fetch: 60e3}, calm: .5,
			bed:   func(x, z float32) float32 { return -2 + .06*x },
			wakes: []Wake{{Position: mgl32.Vec2{-8, 2}, Velocity: mgl32.Vec2{4, 1}, Radius: 1.5, Amplitude: .2, Age: 3}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, o, read := seaStage(t, 64, 64, OceanConfig{Grid: 128, Radius: 1500, WindAngle: .7, Sea: &c.sea})
			f := OceanFrame{Center: mgl32.Vec3{5, 1, -3}, Origin: [2]float64{8e6, -3e6}, Seconds: 86400.37, Calm: c.calm, Bed: c.bed, Wakes: c.wakes}
			if err := o.Append(s.p, f); err != nil {
				t.Fatal(err)
			}
			m, _ := s.r.meshes.Get(meshHandle(o.mesh))
			got := make([]byte, len(o.data))
			if err := read.ReadBuffer(m.vbuf, 0, got); err != nil {
				t.Fatal(err)
			}
			var sum, worst, waves float64
			n := 0
			for k := 0; k < len(got); k += meshVertexStride {
				p := readStreamVec(got[k:])
				if !finite(p[0], p[1], p[2]) {
					t.Fatal("not finite", k)
				}
				if mgl32.Abs(p[0]) > 30 || mgl32.Abs(p[2]) > 30 {
					continue
				}
				y, ok := o.HeightAt(p[0]+f.Center[0], p[2]+f.Center[2])
				if !ok {
					t.Fatal("no height at", p)
				}
				e := float64(y - f.Center[1] - p[1])
				sum, worst, n = sum+e*e, max(worst, math.Abs(e)), n+1
				waves += float64(p[1] * p[1])
			}
			rms, high := math.Sqrt(sum/float64(n)), float64(o.Sea().SignificantHeight())
			t.Logf("%d vertices, %.2f m waves: CPU differs by %.1f mm RMS, %.1f mm at most", n, high, rms*1000, worst*1000)
			if waves/float64(n) < high*high/400 {
				t.Fatal("the mesh is flat", waves/float64(n), high)
			}
			// What docs/coast.md promises.
			if rms > .01+.004*high || worst > .05+.02*high {
				t.Error("the CPU's water is elsewhere")
			}
		})
	}
}

// Jumping to a time shows the same sea and the same foam as living up to it.
func TestVulkanSeaFoamRepeats(t *testing.T) {
	s, o, _ := seaStage(t, 320, 180, OceanConfig{Sea: &SeaConfig{Wind: 17, FoamSeconds: 1.5, Seed: 5}})
	v := &s.p.Views[0]
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 30, 0}, mgl32.Vec3{20, 0, -60}, mgl32.Vec3{0, 1, 0})
	at := func(o *Ocean, seconds float64) []byte {
		t.Helper()
		s.p.Instances = s.p.Instances[:0]
		if err := o.Append(s.p, OceanFrame{Seconds: seconds}); err != nil {
			t.Fatal(err)
		}
		return bytes.Clone(s.draw().Pix)
	}
	jumped := at(o, 33.3)
	for i := range 40 {
		s.p.Instances = s.p.Instances[:0]
		if err := o.Append(s.p, OceanFrame{Seconds: 30 + float64(i)*.08}); err != nil {
			t.Fatal(err)
		}
	}
	if lived := at(o, 33.3); !bytes.Equal(jumped, lived) {
		t.Error("the foam depends on how the sea came to this time")
	}
	bare, err := s.r.NewOcean(OceanConfig{Sea: &SeaConfig{Wind: 17, Foam: -1, Seed: 5}})
	if err != nil {
		t.Fatal(err)
	}
	defer bare.Close()
	without := at(bare, 33.3)
	white, black, moved := 0, 0, 0
	for i := 0; i < len(without); i += 4 {
		d := int(jumped[i]) - int(without[i])
		if d > 40 {
			white++
		} else if d < -10 {
			black++
		}
	}
	later := at(o, 33.8)
	for i := 0; i < len(later); i += 4 {
		if mgl32.Abs(float32(later[i])-float32(jumped[i])) > 6 {
			moved++
		}
	}
	n := len(without) / 4
	t.Logf("foam whitens %d of %d pixels, half a second changes %d", white, n, moved)
	if white < n/200 || white > n/4 || black > white/4 || moved < n/4 {
		t.Error("no foam, too much of it, or a frozen sea", white, black, moved, n)
	}
}

// The sea reaches the horizon: far water is textured by waves and is not the
// colour of the sky.
func TestVulkanSeaReachesHorizon(t *testing.T) {
	s, o, _ := seaStage(t, 320, 180, OceanConfig{Radius: 8000, Sea: &SeaConfig{Wind: 9}})
	v := &s.p.Views[0]
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 12, 0}, mgl32.Vec3{0, 11, -100}, mgl32.Vec3{0, 1, 0})
	if err := o.Append(s.p, OceanFrame{Seconds: 12}); err != nil {
		t.Fatal(err)
	}
	img := s.draw()
	row := func(y int) (sum float64) {
		for x := range 320 {
			c := img.NRGBAAt(x, y)
			sum += float64(c.R) + float64(c.G)
		}
		return sum / 320
	}
	last := 0.
	edge := 0
	for y := 60; y < 100; y++ {
		if v := row(y); y > 60 && last-v > 12 {
			edge = y
			break
		} else {
			last = v
		}
	}
	if edge == 0 {
		t.Fatal("no horizon")
	}
}
