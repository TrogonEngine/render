package main

import (
	"image"
	"image/color"
	"os"
	"strings"
	"testing"
)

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
	err := capture(96, true, "off", "proxy", 1, &report, func(name string, img *image.NRGBA) error {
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

func TestVulkanMeshLighting(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	pixels := make(map[string]color.NRGBA)
	if err := capture(96, false, "off", "auto", 3, &lightingReport{}, func(name string, img *image.NRGBA) error {
		pixels[name] = img.NRGBAAt(48, 36)
		return nil
	}); err != nil {
		t.Fatal(err)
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
		err := capture(96, opt.direct, "off", "automatic", opt.bounces, opt.report, nil)
		if err == nil || !strings.Contains(err.Error(), opt.message) {
			t.Fatalf("options %+v: %v", opt, err)
		}
	}
}

func TestVulkanAutomaticRoom(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	pixels := make(map[string]color.NRGBA)
	err := capture(512, true, "off", "automatic", 3, nil, func(name string, img *image.NRGBA) error {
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
								t.Fatalf("%s: abrupt sphere shading change at (%d,%d): %d to %d", name, x, y, a, b)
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
	left, right, blocked := pixels["left"], pixels["right"], pixels["blocked"]
	if len(pixels) != 3 || left.R <= left.B || right.B <= right.R || max(blocked.R, blocked.G, blocked.B) > 2 {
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
	// receiver to hide a defect must not pass.
	side := 1
	if name == "right" {
		side = -1
	}
	contrast := brightness(256+side*10, 207) - brightness(256+side*25, 207)
	t.Logf("%s: largest dark dip %.2f at (%d,%d), shadow contrast %.2f", name, float32(worst)/4, atX, atY, float32(contrast)/4)
	if worst > 13*4 || contrast < 50*4 {
		t.Errorf("%s: uneven or washed out shadow transition", name)
	}
}
