package scene2d

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/wgpu"
)

// The view the GPU tests draw: small, because the software backend is slow.
const viewW, viewH = 96, 64

func TestFit(t *testing.T) {
	for _, c := range []struct {
		integer bool
		want    Camera
	}{
		{true, Camera{Scale: 2, OffsetX: 8, OffsetY: 8}},
		{false, Camera{Scale: 2.4, OffsetX: 0, OffsetY: 3.2}},
	} {
		got := Fit(SampleWidth, SampleHeight, viewW, viewH, c.integer)
		if got.Scale != c.want.Scale || abs(got.OffsetX-c.want.OffsetX) > 1e-4 || abs(got.OffsetY-c.want.OffsetY) > 1e-4 {
			t.Errorf("integer %v: got %+v, want %+v", c.integer, got, c.want)
		}
	}
	if got := Fit(SampleWidth, SampleHeight, 20, 10, true); got.Scale != 1 {
		t.Errorf("integer scale below 1: %+v", got)
	}
	// Touching sprites touch on screen at a fractional scale: the shared
	// edge rounds once.
	cam := Camera{Scale: 2.4, OffsetY: 3.2}
	a, b := cam.Pixels(Rect{0, 0, 3, 1}), cam.Pixels(Rect{3, 0, 3, 1})
	if a.Max.X != b.Min.X || a.Dx() != 7 || b.Dx() != 7 {
		t.Errorf("shared edge: %v %v", a, b)
	}
}

func TestKey(t *testing.T) {
	if Key(gfx.FormatRGBA8Unorm).Features != 0 || Key(gfx.FormatBGRA8UnormSRGB).Features != 1 {
		t.Error("LINEAR_OUT must be set exactly for sRGB outputs")
	}
}

func TestHitAndOrder(t *testing.T) {
	s := Scene{Width: SampleWidth, Height: SampleHeight, Sprites: SampleSprites()}
	s.Fit(viewW, viewH, true)
	at := func(x, y float32) string { // world point to the sprite hit there
		t.Helper()
		if i := s.Hit(s.Camera.OffsetX+x*s.Camera.Scale, s.Camera.OffsetY+y*s.Camera.Scale); i >= 0 {
			return s.Sprites[i].Name
		}
		return ""
	}
	for _, c := range []struct {
		x, y float32
		want string
	}{
		{5, 6, "red"}, {12, 10, "green"}, // green is later in the same layer
		{8, 12, "red"}, {8, 17, "blue"}, // blue is a layer below
		{25, 15, ""}, {1, 1, "frame-top"}, {31, 5, "marker"},
	} {
		if got := at(c.x+.25, c.y+.25); got != c.want {
			t.Errorf("hit at %v,%v: %q, want %q", c.x, c.y, got, c.want)
		}
	}
	// Order: by layer, then by index.
	names := []string{}
	for _, i := range s.Order() {
		names = append(names, s.Sprites[i].Name)
	}
	if want := "frame-top frame-bottom blue red green marker"; strings.Join(names, " ") != want {
		t.Errorf("order %q, want %q", strings.Join(names, " "), want)
	}
	// A press raises the sprite over the movable ones, not over the marker.
	press := func(x, y float32) {
		s.Apply(core.InputEvent{Kind: core.InputPointer, X: s.Camera.OffsetX + x*s.Camera.Scale, Y: s.Camera.OffsetY + y*s.Camera.Scale})
		s.Apply(core.InputEvent{Kind: core.InputPress, Device: core.DeviceMouse})
		s.Apply(core.InputEvent{Kind: core.InputRelease, Device: core.DeviceMouse})
	}
	press(8.5, 17.5)
	if at(8.25, 12.25) != "blue" || at(12.25, 13.25) != "blue" || s.Sprites[4].Layer != 1 {
		t.Errorf("blue not raised: layer %d", s.Sprites[4].Layer)
	}
	press(8.5, 17.5) // already on top: no change
	if s.Sprites[4].Layer != 1 {
		t.Errorf("raised again: layer %d", s.Sprites[4].Layer)
	}
	press(1, 1) // fixed: neither raised nor dragged
	if s.Sprites[0].Layer != -1 || s.Dragging() != -1 {
		t.Error("fixed sprite picked")
	}
	press(36, 22.5) // nothing movable there
	if s.Dragging() != -1 {
		t.Error("drag without a sprite")
	}
}

// TestSample draws the sample on the software backend and checks every
// pixel against the hit test: a pixel a sprite is hit on shows exactly
// that sprite's colour, and every other pixel is what the view shows
// without the overlay. It covers integer and fractional scaling, draw
// order, a drag driven by input events, and the overlay on the 3D scene.
func TestSample(t *testing.T) {
	r := newRenderer(t)
	s, err := NewSample(r)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Pass.Close()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	// The sRGB variant is what a window's swapchain format uses.
	if err := s.Pass.Prewarm(gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB); err != nil {
		t.Fatal(err)
	}
	var frame uint64
	draw := func(overlay bool) *image.NRGBA {
		t.Helper()
		var p gfx.FramePacket
		frame++
		p.Frame = frame
		s.Frame(&p, viewW, viewH, gfx.TargetOffscreen)
		if !overlay {
			s.Pass.Set(nil)
		}
		if err := r.Render(&p); err != nil {
			t.Fatal(err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, viewW, viewH))
		if err := r.ReadView(0, img.Pix); err != nil {
			t.Fatal(err)
		}
		return img
	}
	check := func(name string, img, under *image.NRGBA) {
		t.Helper()
		bad := 0
		for y := range viewH {
			for x := range viewW {
				want := under.NRGBAAt(x, y)
				if i := s.Scene.Hit(float32(x)+.5, float32(y)+.5); i >= 0 {
					want = s.Scene.Sprites[i].Color
				}
				if got := img.NRGBAAt(x, y); got != want {
					if bad++; bad <= 5 {
						t.Errorf("%s: pixel %d,%d is %v, want %v", name, x, y, got, want)
					}
				}
			}
		}
		if bad > 0 {
			t.Errorf("%s: %d pixels differ", name, bad)
		}
		save(t, name, img)
	}

	// Integer scaling: every world unit is two pixels.
	s.Integer = true
	under := draw(false)
	check("integer", draw(true), under)
	for _, sp := range s.Scene.Sprites {
		if r := s.Scene.Camera.Pixels(sp.Rect); r.Dx() != int(2*sp.Rect.W) || r.Dy() != int(2*sp.Rect.H) {
			t.Errorf("integer: %s is %v", sp.Name, r)
		}
	}

	// A drag from the same events a window delivers: press on blue (under
	// red), move 8 by 6 pixels, release. Blue comes to the top and moves
	// by exactly the pointer's motion.
	blue := &s.Scene.Sprites[4]
	before := s.Scene.Camera.Pixels(blue.Rect)
	x, y := float32(before.Min.X)+1.5, float32(before.Max.Y)-1.5
	s.Apply(
		core.InputEvent{Kind: core.InputPointer, X: x, Y: y},
		core.InputEvent{Kind: core.InputPress, Device: core.DeviceMouse},
		core.InputEvent{Kind: core.InputPointer, X: x + 3, Y: y + 1},
		core.InputEvent{Kind: core.InputPointer, X: x + 8, Y: y + 6},
		core.InputEvent{Kind: core.InputRelease, Device: core.DeviceMouse},
		core.InputEvent{Kind: core.InputPointer, X: 0, Y: 0},
	)
	if got := s.Scene.Camera.Pixels(blue.Rect); got != before.Add(image.Pt(8, 6)) {
		t.Errorf("drag: blue at %v, want %v", got, before.Add(image.Pt(8, 6)))
	}
	dragged := draw(true)
	check("drag", dragged, under)
	if c := dragged.NRGBAAt(before.Min.X+9, before.Min.Y+7); c != blue.Color {
		t.Errorf("drag: blue not over green: %v", c)
	}

	// Fractional scaling fills the width: 2.4 pixels a unit.
	s.Integer = false
	under = draw(false)
	check("fractional", draw(true), under)
	if s.Scene.Camera.Scale != 2.4 {
		t.Errorf("fractional scale %v", s.Scene.Camera.Scale)
	}

	// Over the 3D scene: sprite pixels are exact and the 3D scene shows
	// round them, the same as without the overlay.
	s.Over3D = true
	under = draw(false)
	check("over3d", draw(true), under)
	if distinct(under) < 50 {
		t.Errorf("over3d: the 3D scene drew only %d colours", distinct(under))
	}
}

func newRenderer(t testing.TB) *render.Renderer {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	r, err := render.New(dev, render.Config{ShadowSize: 64, ProbeSize: 16, TargetBucket: 32,
		Logger: slog.New(slog.NewTextHandler(new(bytes.Buffer), nil))})
	if err != nil {
		dev.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

// save writes img when TROGON_SCENE2D_OUT names a directory.
func save(t *testing.T, name string, img *image.NRGBA) {
	dir := os.Getenv("TROGON_SCENE2D_OUT")
	if dir == "" {
		return
	}
	if err := writePNG(filepath.Join(dir, name+".png"), img); err != nil {
		t.Log(err)
	}
}

func distinct(img *image.NRGBA) int {
	seen := map[color.NRGBA]bool{}
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			seen[img.NRGBAAt(x, y)] = true
		}
	}
	return len(seen)
}

func abs(v float32) float32 { return max(v, -v) }

func writePNG(name string, img image.Image) error {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return err
	}
	return os.WriteFile(name, b.Bytes(), 0o644)
}
