//go:build !nullbackend

package render

import (
	"bytes"
	"errors"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestFidelityFXNative(t *testing.T) {
	path := os.Getenv("TROGON_FSR3")
	if testing.Short() || path == "" {
		t.Skip("set TROGON_FSR3 to a trusted native provider")
	}
	const w, h = 320, 192
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, ResolutionScale: .5, DisableRayTracing: true, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	gen := os.Getenv("TROGON_FSR3_UPSCALE_ONLY") == ""
	caps := r.Caps()
	t.Log(caps.String(), "interpolation", gen)
	p.Elapsed = 1.0 / 60
	p.Instances = []gfx.Instance{{MotionID: 1, Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, .04, .01, 1}), Transform: mgl32.Translate3D(-.72, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}
	if !caps.Features.Has(gfx.FeatureNativeStorageRead) && !errors.Is(r.SetFSR3(path, true), gfx.ErrUnsupported) {
		t.Fatal("unsupported interpolation accepted")
	}
	if err := r.SetFSR3(path, gen); err != nil {
		t.Fatal(err)
	}
	base := s.draw()
	t.Log("first", base.NRGBAAt(128, 96))
	if _, ok, err := r.InterpolateView(0); ok || err != nil {
		t.Fatal("first frame", ok, err)
	}
	// A copy of either endpoint can have the right color but the wrong position.
	center := func(img []byte) float64 {
		var sum, mass float64
		for i := 0; i < len(img); i += 4 {
			weight := float64(max(0, int(img[i])-int(img[i+1])))
			sum += weight * float64(i/4%w)
			mass += weight
		}
		if mass < 10000 {
			t.Fatal("no visible subject")
		}
		return sum / mass
	}
	prev := center(base.Pix)
	var midError float64
	var times []time.Duration
	raw := make([]byte, w*h*4)
	for i := range 32 {
		p.Frame++
		p.Instances[0].Transform[12] += .045
		start := time.Now()
		pic := s.draw()
		if gen {
			id, ok, err := r.InterpolateView(0)
			if err != nil || !ok {
				t.Fatal("pair", i, ok, err)
			}
			if err = r.dev.ReadTextureRegion(id, w, h, raw); err != nil {
				t.Fatal(err)
			}
		}
		times = append(times, time.Since(start))
		now := center(pic.Pix)
		if gen && i >= 4 {
			midError += math.Abs(center(raw) - .5*(prev+now))
		}
		prev = now
		if i == 31 {
			px := pic.NRGBAAt(192, 96)
			k := 4 * (96*w + 192)
			t.Log("last", px)
			if gen {
				t.Log("midpoint", raw[k:k+4], "mean position error in pixels", midError/28)
			}
			if bytes.Equal(base.Pix, pic.Pix) || px.R < 210 || px.G > 95 || px.B >= px.G || gen && (raw[k] < 180 || bytes.Equal(raw, pic.Pix)) {
				t.Fatal("frozen, empty or wrong color")
			}
		}
	}
	if prev-center(base.Pix) < 55 || midError/28 >= .85 {
		t.Fatal("motion placement", prev, midError/28)
	}
	slices.Sort(times)
	t.Log("32 captured frames, wall p50/p95/p99", times[15], times[30], times[31])
	p.Views[0].Lens.Cut = true
	p.Frame++
	s.draw()
	if _, ok, err := r.InterpolateView(0); ok || err != nil || r.fidelity.views[0].f.Reset != 1 {
		t.Fatal("cut", ok, err)
	}
	p.Views[0].Lens.Cut = false
	if err := r.SetResolutionScale(.75); err != nil {
		t.Fatal(err)
	}
	p.Frame++
	s.draw()
	if _, ok, err := r.InterpolateView(0); ok || err != nil || r.fidelity.views[0].f.Width != 240 {
		t.Fatal("resize", ok, err)
	}
	// Submit without capture to exercise native descriptor reuse in flight.
	for range 12 {
		p.Frame++
		p.Instances[0].Transform[12] -= .03
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.SetTemporalAdapter(nil); err != nil {
		t.Fatal(err)
	}
	p.Frame++
	s.draw()
}
