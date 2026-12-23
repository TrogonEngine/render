package main

import (
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

func openRoom(t *testing.T, options roomOptions, backend gfx.Backend) *wgpu.Device {
	t.Helper()
	selected := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend != "" && (testing.Short() || selected != backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for room readback", backend)
	}
	dev, err := options.open(selected)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	caps := dev.Caps()
	t.Log(caps.String())
	if backend != "" && caps.Backend != backend {
		t.Fatalf("requested %s, got %s", backend, caps.Backend)
	}
	return dev
}

func TestSweepLighting(t *testing.T) {
	for i := -4; i <= 4; i++ {
		lamp := lampAt(float32(i) * .475)
		if lamp.Position.Sub(vec{0, 1.36, 0}).Len() <= 1+lamp.Radius {
			t.Fatalf("lamp intersects sphere at %v", lamp.Position)
		}
	}
	if testing.Short() {
		return
	}
	var report lightingReport
	pixels := make(map[string]color.NRGBA)
	options := roomOptions{direct: true, rays: "off", gi: "proxy", bounces: 1, report: &report}
	dev := openRoom(t, options, "")
	err := options.capture(dev, 96, func(name string, img *image.NRGBA) error {
		pixels[name] = img.NRGBAAt(48, 36)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"direct", "indirect", "combined"} {
		if len(report.Shots[mode]) != 10 {
			t.Fatalf("missing captures for %s", mode)
		}
	}
	for _, shot := range report.Shots["combined"] {
		c, d, b := pixels[shot.Name], pixels["direct-"+shot.Name], pixels["indirect-"+shot.Name]
		if shot.Name == "blocked" {
			if c.R > 2 || c.G > 2 || c.B > 2 {
				t.Fatalf("light leaked through partition: %v", c)
			}
			continue
		}
		if b.R < 10 || b.B < 10 || c.R+2 < d.R || c.B+2 < d.B {
			t.Fatalf("%s: combined %v, direct %v, bounce %v", shot.Name, c, d, b)
		}
	}
	left, right := pixels["indirect-left"], pixels["indirect-right"]
	if left.R <= left.B || right.B <= right.R {
		t.Fatalf("wall colors lost: %v %v", left, right)
	}
}

func TestVulkanMeshLighting(t *testing.T) { checkMeshLighting(t, gfx.BackendVulkan) }
func TestDX12MeshLighting(t *testing.T)   { checkMeshLighting(t, gfx.BackendDX12) }
func TestMetalMeshLighting(t *testing.T)  { checkMeshLighting(t, gfx.BackendMetal) }

func checkMeshLighting(t *testing.T, backend gfx.Backend) {
	options := roomOptions{rays: "off", gi: "auto", bounces: 3, report: &lightingReport{}}
	dev := openRoom(t, options, backend)
	pixels := make(map[string]color.NRGBA)
	if err := options.capture(dev, 96, func(name string, img *image.NRGBA) error {
		pixels[name] = img.NRGBAAt(48, 36)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if options.report.GI != "gpu" {
		t.Fatalf("expected GPU mesh lighting, got %s", options.report.GI)
	}
	left, right, blocked := pixels["left"], pixels["right"], pixels["blocked"]
	if left.R <= left.B || right.B <= right.R || max(blocked.R, blocked.G, blocked.B) > 2 {
		t.Fatalf("wrong mesh bounce, left %v right %v blocked %v", left, right, blocked)
	}
	for _, name := range []string{"cutout", "blend"} {
		c := pixels[name]
		if c.B <= blocked.B || c.B >= right.B || c.B <= c.R {
			t.Fatalf("%s: expected partial blue light, got %v (blocked %v, open %v)", name, c, blocked, right)
		}
	}
	matched, glass := pixels["matched"], pixels["glass"]
	if matched.B == 0 || glass.B == 0 || matched == glass {
		t.Fatalf("expected distinct glass transmission, matched %v glass %v", matched, glass)
	}
}

func TestAutomaticRoomOptions(t *testing.T) {
	for _, opt := range []struct {
		direct  bool
		report  *lightingReport
		bounces int
		message string
	}{
		{false, nil, 3, "combined lighting only"},
		{true, &lightingReport{}, 3, "combined lighting only"},
		{true, nil, 0, "1 to 8 bounces"},
		{true, nil, 9, "1 to 8 bounces"},
	} {
		options := roomOptions{direct: opt.direct, rays: "off", gi: "automatic", bounces: opt.bounces, report: opt.report}
		_, err := options.open("")
		if err == nil || !strings.Contains(err.Error(), opt.message) {
			t.Fatalf("options %+v: %v", opt, err)
		}
	}
}

func TestRoomGPURequiresDesktopCompute(t *testing.T) {
	for _, gi := range []string{"automatic", "gpu"} {
		options := roomOptions{direct: true, rays: "off", gi: gi, bounces: 3}
		for _, backend := range []gfx.Backend{gfx.BackendSoftware, gfx.BackendGLES, gfx.BackendNull} {
			if _, err := options.open(backend); err == nil || !strings.Contains(err.Error(), "requires Vulkan, DX12 or Metal") {
				t.Fatalf("-gi %s on %s: %v", gi, backend, err)
			}
		}
	}
}

func TestVulkanAutomaticRoom(t *testing.T) { checkAutomaticRoom(t, gfx.BackendVulkan) }
func TestDX12AutomaticRoom(t *testing.T)   { checkAutomaticRoom(t, gfx.BackendDX12) }
func TestMetalAutomaticRoom(t *testing.T)  { checkAutomaticRoom(t, gfx.BackendMetal) }

func checkAutomaticRoom(t *testing.T, backend gfx.Backend) {
	options := roomOptions{direct: true, rays: "off", gi: "automatic", bounces: 3}
	dev := openRoom(t, options, backend)
	dir := os.Getenv("TROGON_PARITY_DIR")
	if dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	pixels := make(map[string]color.NRGBA)
	err := options.capture(dev, 512, func(name string, img *image.NRGBA) error {
		if dir != "" {
			f, err := os.OpenFile(filepath.Join(dir, "room-"+name+".png"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			if err := errors.Join(png.Encode(f, img), f.Close()); err != nil {
				return err
			}
		}
		pixels[name] = img.NRGBAAt(256, 192)
		// A center sample misses hard bands at probe boundaries. Check
		// adjacent pixels inside the smooth sphere, away from its rim.
		if name == "left" || name == "right" {
			checkSphereTransition(t, name, img)
			for y := 157; y <= 257; y++ {
				for x := 206; x <= 306; x++ {
					dx, dy := x-256, y-207
					if dx*dx+dy*dy >= 50*50 {
						continue
					}
					i := img.PixOffset(x, y)
					for _, step := range []int{4, img.Stride} {
						for channel := range 3 {
							a, b := int(img.Pix[i+channel]), int(img.Pix[i+step+channel])
							if max(a, b)-min(a, b) > 18 {
								t.Errorf("%s: abrupt sphere shading change at (%d,%d): %d to %d", name, x, y, a, b)
								return nil // Keep the remaining shots as evidence.
							}
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	left, right := pixels["left"], pixels["right"]
	blocked, ok := pixels["blocked"]
	t.Logf("automatic lighting: left %v right %v blocked %v", left, right, blocked)
	if !ok || len(pixels) != 3 || left.R <= left.B || right.B <= right.R || max(blocked.R, blocked.G, blocked.B) > 2 {
		t.Fatalf("automatic lighting: left %v right %v blocked %v", left, right, blocked)
	}
}

// A narrow dip can hide inside an otherwise smooth gradient, with neither
// pixel step large enough to trip the adjacent-pixel test. Compare a pixel
// to the dimmer of its two neighbours along each line. A monotone shadow
// ramp has no dip regardless of its slope.
func checkSphereTransition(t *testing.T, name string, img *image.NRGBA) {
	t.Helper()
	// Four times the display brightness, retaining quarter-level precision.
	brightness := func(x, y int) int {
		p := img.NRGBAAt(x, y)
		return int(p.R) + 2*int(p.G) + int(p.B)
	}
	var worst, atX, atY int
	for y := 147; y <= 267; y++ {
		for x := 196; x <= 316; x++ {
			dx, dy := x-256, y-207
			if dx*dx+dy*dy > 60*60 {
				continue // Stay inside the sphere, including the neighbourhood.
			}
			center := brightness(x, y)
			for _, dir := range [...]image.Point{{X: 1}, {Y: 1}, {X: 1, Y: 1}, {X: 1, Y: -1}} {
				for d := 2; d <= 3; d++ {
					u, v := dir.X*d, dir.Y*d
					dip := min(brightness(x-u, y-v), brightness(x+u, y+v)) - center
					if dip > worst {
						worst, atX, atY = dip, x, y
					}
				}
			}
		}
	}
	// Keep the contrast on the original shadow ramp. Blurring the entire
	// receiver to hide a defect must not pass. Bounced light fills the
	// shadow, which limits its contrast.
	side := 1
	if name == "right" {
		side = -1
	}
	contrast := brightness(256+side*10, 207) - brightness(256+side*25, 207)
	t.Logf("%s: largest dark dip %.2f at (%d,%d), shadow contrast %.2f", name, float32(worst)/4, atX, atY, float32(contrast)/4)
	if worst > 6*4 || contrast < 45*4 {
		t.Errorf("%s: uneven or washed out shadow transition", name)
	}
}
