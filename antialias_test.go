package render

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestReferenceSampling(t *testing.T) {
	for _, backend := range []gfx.Backend{gfx.BackendSoftware, gfx.BackendVulkan} {
		for _, preset := range []string{"", "Low", "Default", "High"} {
			original := AAOff
			if backend == gfx.BackendVulkan && (preset == "Default" || preset == "High") {
				original = AAMSAA4x
			}
			if got, err := resolveAA("", preset, backend); err != nil || got != original {
				t.Fatal(backend, preset, "default", got, err)
			}
			automatic := AAFXAA
			if original == AAMSAA4x {
				automatic = AAMSAA4x
			}
			if got, err := resolveAA(AAAuto, preset, backend); err != nil || got != automatic {
				t.Fatal(backend, preset, "auto", got, err)
			}
		}
	}
}

func TestAntiAliasingPolicy(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if r.AntiAliasing() != AAOff {
		t.Fatal("unfiltered offscreen contract changed")
	}
	if err := r.SetAntiAliasing(AAAuto); err != nil || r.AntiAliasing() != AAFXAA {
		t.Fatal("automatic viewport AA", err)
	}
	for _, test := range []struct {
		preset     string
		mode, want AntiAliasing
	}{
		{"Low", AAAuto, AAFXAA}, {"High", AAAuto, AAMSAA4x}, {"Default", AAOff, AAOff},
		{"High", AASpatial, AASpatial}, {"Low", AAQuality, AAQuality},
		{"High", AAFXAA, AAFXAA}, {"Low", AAMSAA4x, AAMSAA4x}, {"Low", AAAuto, AAFXAA},
	} {
		if err := r.SetAntiAliasing(test.mode); err != nil {
			t.Fatal(err)
		}
		if err := r.SetPreset(test.preset); err != nil {
			t.Fatal(err)
		}
		if r.AntiAliasing() != test.want || r.msaa() != (test.want == AAMSAA4x || test.want == AAQuality) {
			t.Fatal(test, r.AntiAliasing())
		}
		for _, format := range []gfx.TextureFormat{gfx.FormatRGBA8Unorm, gfx.FormatBGRA8UnormSRGB} {
			k := r.tonemapKey(format)
			if (k.Features&2 != 0) != (test.want == AAFXAA) || (k.Features&1 != 0) == format.IsSRGB() {
				t.Fatal(test, k)
			}
		}
	}
	if r.SetAntiAliasing("invalid") == nil || r.AntiAliasing() != AAFXAA {
		t.Fatal("invalid override changed active policy")
	}
	if a, err := resolveAA(AAAuto, "High", gfx.BackendSoftware); err != nil || a != AAFXAA {
		t.Fatal(a, err)
	}
	if a, err := resolveAA(AAQuality, "High", gfx.BackendSoftware); err != nil || a != AASpatial {
		t.Fatal(a, err)
	}
	if _, err := resolveAA(AAMSAA4x, "Low", gfx.BackendSoftware); err == nil {
		t.Fatal("accepted unsupported sample count")
	}
}

// Exercise the public device path with an oblique edge, flat interiors and
// an odd-sized viewport smaller than its allocation bucket.
func TestAntiAliasingImage(t *testing.T) {
	testEdgeImage(t, 0)
}

func TestSupersamplingImage(t *testing.T) {
	testEdgeImage(t, 2)
}

func testEdgeImage(t *testing.T, scale float32) {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	caps := dev.Caps()
	t.Log(caps.String())
	r, err := New(dev, Config{ResolutionScale: scale, AntiAliasing: AAFXAA, ShadowSize: 64, ProbeSize: 16, TargetBucket: 32})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 97, 63
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Views[0].Width, p.Views[0].Height = w, h
	p.Views[0].Proj = gfx.PerspectiveReverseZ(1, float32(w)/h, .1)
	p.Instances[0].Transform = mgl32.Translate3D(-1.15, -.78, -2).Mul4(mgl32.Scale3D(2.3, 1.55, 1))
	p.Sun.Ambient = 1
	p.Environment.NoBloom = true // Isolate edge coverage from the blur pyramid.
	draw := func(mode AntiAliasing) *image.NRGBA {
		t.Helper()
		if err := r.SetAntiAliasing(mode); err != nil {
			t.Fatal(err)
		}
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
		if dir := os.Getenv("TROGON_AA_OUT"); dir != "" && r.Preset() == "" && scale == 0 {
			f, err := os.Create(filepath.Join(dir, string(backend)+"-"+string(mode)+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
		}
		return img
	}
	base := draw(AAOff)
	// Use the actual endpoints after tone mapping and output encoding.
	dark, lit := base.NRGBAAt(0, 0), base.NRGBAAt(29, 42)
	if int(lit.R)-int(dark.R) < 150 {
		t.Fatal("missing contrast", lit, dark)
	}
	if scale == 2 {
		s := r.Stats()
		if s.InternalWidth != 2*w || s.InternalHeight != 2*h || s.SceneSamples != 1 {
			t.Fatal("unexpected supersampling dimensions", s.InternalWidth, s.InternalHeight, s.SceneSamples)
		}
		// Even without MSAA or any edge filter, true subpixel coverage
		// must survive the final resolve into a native-sized readback.
		levels := map[byte]int{}
		for y := range h {
			for x := range w {
				v := base.NRGBAAt(x, y).R
				if v > dark.R+3 && v < lit.R-3 {
					levels[v]++
				}
			}
		}
		t.Log("intermediate red levels", levels)
		if len(levels) < 3 {
			t.Fatal("missing partial coverage", levels)
		}
		if bytes.Equal(base.Pix, draw(AASpatial).Pix) {
			t.Fatal("missing post filter after supersampling")
		}
		return
	}
	check := func(mode AntiAliasing) {
		t.Helper()
		img := draw(mode)
		changed, intermediate := 0, 0
		for y := range h {
			for x := range w {
				a, b := base.NRGBAAt(x, y), img.NRGBAAt(x, y)
				if a == b {
					continue
				}
				changed++
				if x < 6 || x >= w-6 || y < 5 || y >= h-5 || (x >= 23 && x <= 34 && y >= 36 && y <= 46) {
					t.Fatalf("changed flat region at %d,%d: %v -> %v", x, y, a, b)
				}
				if b.R > dark.R+3 && b.R < lit.R-3 {
					intermediate++
				}
			}
		}
		t.Logf("%s changed %d pixels, %d intermediate edge samples", mode, changed, intermediate)
		if changed < 20 || changed > 500 || intermediate < 40 {
			t.Fatal("expected localized edge filtering")
		}
	}
	check(AAFXAA)
	check(AASpatial)
	check(AAQuality)
	if backend == gfx.BackendVulkan {
		check(AAMSAA4x)
	}
	if !bytes.Equal(draw(AAOff).Pix, base.Pix) {
		t.Fatal("switching off did not restore the original frame")
	}

	// Low upscales an odd-sized image from the top-left region of a bucket.
	// Exercise the actual automatic path with bloom enabled.
	p.Environment.NoBloom = false
	if err := r.SetPreset("Low"); err != nil {
		t.Fatal(err)
	}
	low := draw(AAOff)
	filtered := draw(AAAuto)
	if s := r.Stats(); r.AntiAliasing() != AAFXAA || s.SceneSamples != 1 || s.InternalWidth != 73 || s.InternalHeight != 48 ||
		bytes.Equal(low.Pix, filtered.Pix) {
		t.Fatal("missing scaled FXAA", s.InternalWidth, s.InternalHeight)
	}
	for y := range h {
		if low.NRGBAAt(w-1, y) != filtered.NRGBAAt(w-1, y) {
			t.Fatal("filtered padded texels at row", y)
		}
	}
	spatial := draw(AASpatial)
	if bytes.Equal(low.Pix, spatial.Pix) || r.views[0].edges.color == 0 {
		t.Fatal("missing scaled spatial resolve")
	}
	for y := range h {
		if spatial.NRGBAAt(w-1, y) != spatial.NRGBAAt(w-2, y) {
			t.Fatal("spatial resolve sampled padding", y)
		}
	}
}
