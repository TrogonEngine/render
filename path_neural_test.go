package render

import (
	"context"
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/pathdenoise"
	"github.com/trogonengine/render/testscene"
)

func neuralStage(t *testing.T) *stage {
	t.Helper()
	s := causticStage(t, 96, 72, Config{})
	s.p.Environment.Exposure = 1.3
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.3, .5, .9}, Horizon: mgl32.Vec3{.6, .6, .7}, Ground: mgl32.Vec3{.2, .2, .2}}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{.4, 1.6, 4}, mgl32.Vec3{0, .5, 0}, mgl32.Vec3{0, 1, 0})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.8, float32(s.w)/float32(s.h), .05)
	s.put(testscene.CubeMesh(), matte(.6), mgl32.Vec3{0, -.1, 0}, mgl32.Vec3{3, .1, 3})
	s.put(testscene.SphereMesh(24, 32), gfx.MaterialParams{BaseColor: mgl32.Vec4{.9, .6, .2, 1}, Metallic: 1, Roughness: .3}, mgl32.Vec3{-.8, .5, 0}, mgl32.Vec3{.5, .5, .5})
	s.put(testscene.CubeMesh(), matte(.3), mgl32.Vec3{.5, .4, -.6}, mgl32.Vec3{.3, .4, .3})
	s.put(testscene.SphereMesh(24, 32), gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .045, GlassIOR: 1.5, Optics: gfx.MaterialOptics{SolidGlass: true}},
		mgl32.Vec3{.9, .4, .8}, mgl32.Vec3{.4, .4, .4})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-.5, -.8, -.3}.Normalize(), Color: mgl32.Vec3{2, 1.8, 1.5}, Shadows: true}
	return s
}

// The shader computes what the package trains. Both smooth the same noise:
// the frame counter decides it, and two renderers count alike.
func TestNeuralFilter(t *testing.T) {
	shoot := func(smoothed bool) *pathdenoise.Image {
		s := neuralStage(t)
		s.p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Neural: true}
		s.traced(gfx.TracedFull, 2)
		for s.r.stats.Frames < 90 {
			s.settle(1)
		}
		if s.r.stats.Frames != 90 {
			t.Fatal("the scene took too long to load")
		}
		s.p.Views[0].Lens.Cut = true
		im, err := s.r.CaptureTracedLight(s.p, smoothed)
		if err != nil {
			t.Fatal(err)
		}
		return im
	}
	noisy, got := shoot(false), shoot(true)
	m, err := pathdenoise.Trained()
	if err != nil {
		t.Fatal(err)
	}
	want := m.Filter(noisy)
	kinds, sum, off, changed := [2]int{}, 0., 0., 0.
	for i := range want {
		s := &noisy.Surface[i]
		if s.Z <= 0 {
			continue
		}
		if s.Glass {
			kinds[1]++
		} else {
			kinds[0]++
		}
		if s.Diffuse != got.Surface[i].Diffuse || s.Z != got.Surface[i].Z {
			t.Fatal("the two pictures show different surfaces")
		}
		a, b, c := s.Shade(&want[i]), s.Shade(&got.Light[i]), s.Shade(&noisy.Light[i])
		for k := range 3 {
			sum += float64(a[k])
			off += math.Abs(float64(a[k] - b[k]))
			changed += math.Abs(float64(a[k] - c[k]))
		}
	}
	t.Logf("%v opaque and glass pixels, %.3f%% apart, smoothing changed %.1f%%", kinds, 100*off/sum, 100*changed/sum)
	if kinds[0] < 1000 || kinds[1] < 100 {
		t.Error("the scene does not show both kinds of surface")
	}
	// Parameters have eight bits on the GPU, and light half precision.
	if off > .01*sum || changed < 5*off {
		t.Errorf("shader and package differ by %.2f%%", 100*off/sum)
	}
}

// The network's memory comes and goes with the setting, and without it the
// picture is what it was.
func TestNeuralToggle(t *testing.T) {
	s := neuralStage(t)
	s.p.Environment.LightTracing.Mode = gfx.TracedFull
	s.traced(gfx.TracedFull, 2)
	before := s.r.Stats().Device.Memory[gfx.MemRenderTarget]
	if s.r.path.neural[0] != 0 || s.r.path.weights != 0 {
		t.Error("the network is loaded without being asked for")
	}
	s.p.Environment.LightTracing.Neural = true
	s.traced(gfx.TracedFull, 2)
	if grown := s.r.Stats().Device.Memory[gfx.MemRenderTarget] - before; grown < 96*72*pathNetBytes {
		t.Error("memory is not counted", grown)
	}
	s.p.Environment.LightTracing.Neural = false
	s.traced(gfx.TracedFull, 2)
	if now := s.r.Stats().Device.Memory[gfx.MemRenderTarget]; now != before {
		t.Error("left", now-before, "bytes")
	}
	s.p.Environment.LightTracing.Mode = gfx.TracedLightOff
	s.settle(3)
	if _, err := s.r.CaptureTracedLight(s.p, false); err == nil {
		t.Error("captured without traced lighting")
	}
}

func TestPackedNetwork(t *testing.T) {
	m := new(pathdenoise.Model)
	for i := range m {
		m[i] = float32(i + 1)
	}
	data := packedNetwork(m)
	if len(data) != 729*16 {
		t.Fatal("size", len(data))
	}
	word := func(i int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(data[4*i:])) }
	row := 9*pathdenoise.Inputs + 1
	// The first vector holds the first weight of outputs 0 to 3.
	for i := range 4 {
		if word(i) != float32(i*row+1) {
			t.Error("output", i, word(i))
		}
	}
	// 34 results fill nine vectors, whose last two values are unused.
	if word(4*729-1) != 0 || word(4*729-2) != 0 || word(4*729-3) != float32(pathdenoise.Floats) {
		t.Error("end", word(4*729-3), word(4*729-2), word(4*729-1))
	}
}

func TestHalfFloat(t *testing.T) {
	for h, want := range map[uint16]float32{0: 0, 0x3c00: 1, 0xc000: -2, 0x3555: .33325195, 1: 5.9604645e-8, 0x7bff: 65504} {
		if got := halfFloat(h); got != want {
			t.Errorf("%#x: %g, want %g", h, got, want)
		}
	}
}

// The network comes closer to the reference tracer than the hand-made
// filter, on a scene that training never saw. cmd/rays -judge measures more.
func TestNeuralBetter(t *testing.T) {
	s := neuralStage(t)
	v := &s.p.Views[0]
	v.Width, v.Height = 240, 180
	s.p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Bounces: 5}
	frames := func(neural bool, n int) (psnr float64) {
		s.p.Environment.LightTracing.Neural = neural
		for i := 0; s.r.LightTracingActive(0) != gfx.TracedFull || i < 3; i++ {
			if err := s.r.Render(s.p); err != nil || i > 600 {
				t.Fatal("no traced light", err)
			}
		}
		want, err := s.r.TraceReference(context.Background(), s.p, ReferenceSettings{Scene: true, Centred: true, Samples: 256, Bounces: 10, Seed: 3})
		if err != nil {
			t.Fatal(err)
		}
		const takes = 4
		for range takes {
			v.Lens.Cut = true
			for range n - 1 {
				if err := s.r.Render(s.p); err != nil {
					t.Fatal(err)
				}
				v.Lens.Cut = false
			}
			im, err := s.r.CaptureTracedLight(s.p, true)
			if err != nil {
				t.Fatal(err)
			}
			for i, px := range want.Pixels {
				c := px.Direct.Add(px.Indirect)
				if im.Surface[i].Glass {
					c = px.Beauty()
				}
				im.Want[i] = c
			}
			p, _, _ := im.Error()
			psnr += p / takes
		}
		return psnr
	}
	for _, n := range []int{1, 4, 16} {
		hand, net := frames(false, n), frames(true, n)
		t.Logf("%d frames: %.2f dB by hand, %.2f dB with the network", n, hand, net)
		if net < hand+.1 {
			t.Errorf("%d frames: the network reaches %.2f dB, the filter %.2f dB", n, net, hand)
		}
	}
}
