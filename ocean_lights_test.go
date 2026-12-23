package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// No emissive geometry, planar reflections, bloom or sun. Moving the
// fixture must move the light on the surface itself.
func TestVulkanOceanFixtures(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	const w, h = 192, 128
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	ocean, err := s.r.NewOcean(OceanConfig{Grid: 64, Radius: 80, Amplitude: .015})
	if err != nil {
		t.Fatal(err)
	}
	defer ocean.Close()
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.7, 0}, mgl32.Vec3{0, 0, -5}, mgl32.Vec3{0, 1, 0})
	if err := ocean.Append(p, OceanFrame{Calm: 1}); err != nil {
		t.Fatal(err)
	}
	draw := func(lights ...gfx.Light) []byte {
		p.Lights = lights
		p.Frame++
		return s.draw().Pix
	}
	dark := draw()
	lamp := gfx.Light{Position: mgl32.Vec3{-1.75, .72, -4}, Intensity: 4, Range: 2.15, Radius: .18, Color: mgl32.Vec3{1, 0, 0}}
	check := func(side int) {
		t.Helper()
		pixels := draw(lamp)
		count, other := 0, 0
		for y := range h {
			for x := range w {
				k := 4 * (y*w + x)
				if int(pixels[k])-int(dark[k]) > 10 {
					if (x < w/2) == (side < 0) {
						count++
					} else {
						other++
					}
				}
			}
		}
		t.Logf("type %v, illuminated pixels %d, opposite side %d", lamp.Type, count, other)
		if count < 60 || other > count/20 {
			t.Fatal("misplaced or absent reflected light")
		}
	}
	check(-1)
	lamp.Type = gfx.LightSpot
	lamp.Position[0] = 1.75
	lamp.Direction = mgl32.Vec3{0, -1, 0}
	lamp.Inner, lamp.Outer = .5, .88
	check(1)
	lamp.Direction[1] = 1
	if !bytes.Equal(dark, draw(lamp)) || !bytes.Equal(dark, draw()) {
		t.Fatal("light remained outside beam or after removal")
	}
	for _, shape := range []gfx.LightType{gfx.LightRect, gfx.LightDisc} {
		lamp = gfx.Light{Type: shape, Position: mgl32.Vec3{1.75, .72, -4}, Direction: mgl32.Vec3{0, -1, 0}, Width: .74, Height: .52, Intensity: 8, Range: 1.65, Color: mgl32.Vec3{1, 0, 0}}
		check(1)
		lamp.Direction[1] = 1
		if !bytes.Equal(dark, draw(lamp)) {
			t.Fatalf("back of one-sided %v illuminated water", shape)
		}
	}
}
