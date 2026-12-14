package worldui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/gameui"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

// The view the GPU tests draw: small, because the software backend is slow.
const viewW, viewH = 64, 48

var (
	background = color.RGBA{30, 40, 70, 255}
	colors     = map[gameui.ID]color.RGBA{"a": {230, 60, 40, 255}, "b": {40, 200, 90, 255}}
)

// screen is a 24 by 16 unit panel with two buttons side by side.
func screen(t *testing.T) *gameui.Screen {
	t.Helper()
	s, err := gameui.Compile(&gameui.Widget{ID: "root", Box: gameui.Fill(0), Style: "panel", Children: []*gameui.Widget{
		{ID: "a", Text: "A", Action: "terminal.a", Box: gameui.Box{Offsets: gameui.Rect{Left: 2, Top: 3, Right: 10, Bottom: 11}}},
		{ID: "b", Text: "B", Action: "terminal.b", Box: gameui.Box{Offsets: gameui.Rect{Left: 14, Top: 5, Right: 22, Bottom: 14}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// show lays the screen out at scale physical pixels per unit and paints
// each control flat in its colour: a texel belongs to a control when its
// centre is inside the control's clip, as for gameui/paint.
func show(t *testing.T, pl *Panel, s *gameui.Screen, scale float64) {
	t.Helper()
	w, h := int(24*scale), int(16*scale)
	frame, err := s.Layout(gameui.Viewport{Width: float64(w), Height: float64(h), Scale: scale}, nil)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, background)
		}
	}
	for item := range frame.Items() {
		c, ok := colors[item.ID]
		if !ok {
			continue
		}
		r := item.Clip
		for y := int(math.Ceil(r.Top - .5)); y < int(math.Ceil(r.Bottom-.5)); y++ {
			for x := int(math.Ceil(r.Left - .5)); x < int(math.Ceil(r.Right-.5)); x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	if err := pl.Show(frame, img); err != nil {
		t.Fatal(err)
	}
}

// colorFor is what a pixel shows according to the hit test.
func colorFor(h Hit) color.NRGBA {
	c := background
	if h.Control {
		c = colors[h.Event.Source]
	}
	return color.NRGBA{c.R, c.G, c.B, c.A}
}

func view() gfx.View {
	return gfx.View{Width: viewW, Height: viewH,
		View:  mgl32.LookAtV(mgl32.Vec3{}, mgl32.Vec3{0, 0, -1}, mgl32.Vec3{0, 1, 0}),
		Proj:  gfx.PerspectiveReverseZ(mgl32.DegToRad(45), float32(viewW)/viewH, 0.1),
		Clear: gfx.Color{R: 0.02, G: 0.02, B: 0.02, A: 1}}
}

type fixture struct {
	t     *testing.T
	r     *render.Renderer
	pass  *Pass
	frame uint64
	cube  gfx.MeshID
	inst  []gfx.Instance
}

func newFixture(t *testing.T) *fixture {
	r := newRenderer(t)
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	// The sRGB variant is what a window's swapchain format uses.
	if err := p.Prewarm(gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB); err != nil {
		t.Fatal(err)
	}
	cube, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, r: r, pass: p, cube: cube}
}

func (f *fixture) draw() *image.NRGBA {
	f.t.Helper()
	f.frame++
	v := view()
	p := gfx.FramePacket{Frame: f.frame, Views: []gfx.View{v}, Instances: f.inst, Sun: testscene.Sun()}
	if err := f.r.Render(&p); err != nil {
		f.t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, viewW, viewH))
	if err := f.r.ReadView(0, img.Pix); err != nil {
		f.t.Fatal(err)
	}
	return img
}

// pick probes the scene depth under (x, y) in a drawn frame and picks
// there, as a game does on a press or release.
func (f *fixture) pick(x, y float32) Hit {
	f.t.Helper()
	f.pass.SetProbe(0, x, y)
	f.draw()
	d, err := f.pass.ProbeDepth()
	if err != nil {
		f.t.Fatal(err)
	}
	v := view()
	return f.pass.Pick(&v, x, y, d)
}

// ambiguous says a pixel's centre is too close to a texel or panel edge
// for float rounding on the GPU and here to agree on which side it is.
func ambiguous(pl *Panel, x, y int) bool {
	v := view()
	c, _ := pl.coords(&v, float32(x)+.5, float32(y)+.5)
	near := func(s float64) bool { return math.Abs(s-math.Round(s)) < 2e-3 }
	return near(c.u*float64(pl.w)) || near(c.v*float64(pl.h)) ||
		math.Abs(math.Abs(c.a)-1) < 1e-3 || math.Abs(math.Abs(c.b)-1) < 1e-3
}

// TestHitAreasMatchPixels draws the panel at several sizes, distances and
// angles and checks every pixel against the hit test: a pixel the pointer
// hits a control on shows that control's colour, a pixel on the panel
// outside the controls shows the background, and every other pixel is
// what the view shows without the panel.
func TestHitAreasMatchPixels(t *testing.T) {
	f := newFixture(t)
	s := screen(t)
	pl := f.pass.NewPanel()
	under := f.draw()
	rot := func(deg float32, v mgl32.Vec3) mgl32.Vec3 {
		return mgl32.HomogRotate3DY(mgl32.DegToRad(deg)).Mul4x1(v.Vec4(0)).Vec3()
	}
	for _, c := range []struct {
		name              string
		scale             float64
		center, right, up mgl32.Vec3
	}{
		{"near", 1, mgl32.Vec3{0, 0, -3}, mgl32.Vec3{1.2, 0, 0}, mgl32.Vec3{0, .8, 0}},
		{"far", 1, mgl32.Vec3{.3, .2, -7}, mgl32.Vec3{1.2, 0, 0}, mgl32.Vec3{0, .8, 0}},
		{"angled-hidpi", 1.5, mgl32.Vec3{-.1, 0, -3}, rot(40, mgl32.Vec3{1.2, 0, 0}), mgl32.Vec3{0, .78, .15}},
		{"stretched", 2, mgl32.Vec3{0, -.2, -4}, mgl32.Vec3{1.8, 0, 0}, mgl32.Vec3{0, .5, 0}},
		{"overflow", 1, mgl32.Vec3{-.3, .1, -1.4}, mgl32.Vec3{1.2, 0, 0}, mgl32.Vec3{0, .8, 0}},
		{"back", 1, mgl32.Vec3{0, 0, -3}, mgl32.Vec3{-1.2, 0, 0}, mgl32.Vec3{0, .75, -.28}},
	} {
		show(t, pl, s, c.scale)
		pl.Center, pl.Right, pl.Up = c.center, c.right, c.up
		img := f.draw()
		save(t, c.name, img)
		v := view()
		bad, skipped, panel := 0, 0, 0
		count := map[gameui.ID]int{}
		for y := range viewH {
			for x := range viewW {
				if ambiguous(pl, x, y) {
					skipped++
					continue
				}
				h := f.pass.Pick(&v, float32(x)+.5, float32(y)+.5, 0)
				want := under.NRGBAAt(x, y)
				if h.Panel != nil {
					want = colorFor(h)
					panel++
					count[h.Event.Source]++
				}
				if got := img.NRGBAAt(x, y); got != want {
					if bad++; bad <= 5 {
						t.Errorf("%s: pixel %d,%d is %v, want %v (hit %+v)", c.name, x, y, got, want, h)
					}
				}
			}
		}
		if bad > 0 {
			t.Errorf("%s: %d pixels differ", c.name, bad)
		}
		t.Logf("%s: %d panel pixels, %d skipped, controls %v", c.name, panel, skipped, count)
		if count["a"] < 4 || count["b"] < 4 || skipped*10 > panel {
			t.Errorf("%s: %d panel pixels, %d skipped near edges, control pixels %v", c.name, panel, skipped, count)
		}
	}
	// Hidden, the panel draws nothing and nothing hits it.
	pl.Hidden = true
	if img := f.draw(); !bytes.Equal(img.Pix, under.Pix) {
		t.Error("hidden panel drawn")
	}
	v := view()
	if h := f.pass.Pick(&v, viewW/2, viewH/2, 0); h.Panel != nil {
		t.Errorf("hidden panel hit: %+v", h)
	}
}

// center returns a pixel well inside control id, by the hit test.
func center(t *testing.T, pass *Pass, id gameui.ID) (float32, float32) {
	t.Helper()
	v := view()
	var sx, sy, n float32
	for y := range viewH {
		for x := range viewW {
			if h := pass.Pick(&v, float32(x)+.5, float32(y)+.5, 0); h.Control && h.Event.Source == id {
				sx, sy, n = sx+float32(x)+.5, sy+float32(y)+.5, n+1
			}
		}
	}
	if n == 0 {
		t.Fatalf("control %s not on screen", id)
	}
	return sx / n, sy / n
}

// TestActivateOnceAndOcclusion clicks the controls through the depth probe
// of drawn frames. A visible control activates exactly once per click; a
// control behind a cube is not drawn and does not activate.
func TestActivateOnceAndOcclusion(t *testing.T) {
	f := newFixture(t)
	pl := f.pass.NewPanel()
	show(t, pl, screen(t), 1)
	pl.Center, pl.Right, pl.Up = mgl32.Vec3{0, 0, -3}, mgl32.Vec3{1.2, 0, 0}, mgl32.Vec3{0, .8, 0}
	ax, ay := center(t, f.pass, "a")
	bx, by := center(t, f.pass, "b")

	if _, err := f.pass.ProbeDepth(); err == nil {
		t.Error("depth read before a frame probed it")
	}
	// Nothing in front: the probe reads the cleared far depth.
	if h := f.pick(ax, ay); !h.Control || h.Event != (gameui.Event{Source: "a", Action: "terminal.a"}) || h.Occluded {
		t.Fatalf("visible control: %+v", h)
	}

	var c Clicker
	var events []gameui.Event
	click := func(press, release Hit, repeats int) {
		for range 1 + repeats {
			c.Press(press) // a held button's repeats change nothing
		}
		for range 1 + repeats {
			if ev, ok := c.Release(release); ok {
				events = append(events, ev)
			}
		}
	}
	a, b := f.pick(ax, ay), f.pick(bx, by)
	click(a, a, 3)
	if len(events) != 1 || events[0].Source != "a" {
		t.Fatalf("one click on a: %v", events)
	}
	if p, id := c.Pressed(); p != nil || id != "" {
		t.Errorf("still pressed after release: %v", id)
	}
	click(a, b, 0) // dragged off before releasing
	off := f.pick(1, 1)
	click(off, a, 0) // pressed outside the panel
	if off.Panel != nil || len(events) != 1 {
		t.Fatalf("clicks that leave a control activated: %v (off %+v)", events, off)
	}
	c.Press(b)
	c.Cancel()
	if _, ok := c.Release(b); ok {
		t.Error("cancelled click activated")
	}
	click(b, b, 1)
	if len(events) != 2 || events[1].Source != "b" {
		t.Fatalf("one click on b: %v", events)
	}

	// A cube between the camera and b. Its front face is 1.25 m away.
	world := func(px, py float64) mgl32.Vec3 { // a panel texel to the world
		return pl.Center.Add(pl.Right.Mul(float32(px/12 - 1))).Add(pl.Up.Mul(float32(1 - py/8)))
	}
	target := world(18, 9.5).Mul(.5)
	cube := []gfx.Instance{{Mesh: f.cube, Color: mgl32.Vec4{.9, .9, .2, 1},
		Transform: mgl32.Translate3D(target[0], target[1], target[2]).Mul4(mgl32.Scale3D(.25, .25, .25))}}
	pl.Hidden = true
	empty := f.draw()
	f.inst = cube
	cubeOnly := f.draw()
	pl.Hidden = false
	img := f.draw()
	save(t, "occluded", img)

	v := view()
	bad, hidden := 0, map[gameui.ID]int{}
	for y := range viewH {
		for x := range viewW {
			if ambiguous(pl, x, y) {
				continue
			}
			h := f.pass.Pick(&v, float32(x)+.5, float32(y)+.5, 0)
			got := img.NRGBAAt(x, y)
			switch {
			case h.Panel == nil:
				if got != cubeOnly.NRGBAAt(x, y) {
					bad++
				}
			case got == colorFor(h):
			case got == cubeOnly.NRGBAAt(x, y) && got != empty.NRGBAAt(x, y):
				hidden[h.Event.Source]++ // the cube is drawn over the panel
			default:
				bad++
				if bad <= 5 {
					t.Errorf("pixel %d,%d is %v, want panel %v or cube %v", x, y, got, colorFor(h), cubeOnly.NRGBAAt(x, y))
				}
			}
		}
	}
	t.Logf("hidden %v", hidden)
	if bad > 0 || hidden["b"] == 0 || hidden["a"] != 0 {
		t.Errorf("occluded drawing: %d bad pixels, hidden %v", bad, hidden)
	}

	hb := f.pick(bx, by)
	d, err := f.pass.ProbeDepth()
	if err != nil {
		t.Fatal(err)
	}
	// Reverse-Z with an infinite far plane: depth is near / distance.
	if want := float32(.1 / (-target[2] - .25)); math.Abs(float64(d-want)) > 1e-5 {
		t.Errorf("probed depth %v, want %v", d, want)
	}
	if hb.Panel != pl || !hb.Occluded || hb.Control || hb.Depth >= d {
		t.Errorf("occluded control: %+v", hb)
	}
	click(hb, hb, 2)
	ha := f.pick(ax, ay)
	click(ha, ha, 2)
	if len(events) != 3 || events[2].Source != "a" {
		t.Errorf("after occlusion: %v, want only a third click on a", events)
	}
}

func TestShowAndKeys(t *testing.T) {
	if PanelKey(gfx.FormatRGBA8Unorm).Features != 0 || PanelKey(gfx.FormatBGRA8UnormSRGB).Features != 1 {
		t.Error("LINEAR_OUT must be set exactly for sRGB outputs")
	}
	f := newFixture(t)
	s := screen(t)
	pl := f.pass.NewPanel()
	frame, err := s.Layout(gameui.Viewport{Width: 24, Height: 16, Scale: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pl.Show(frame, image.NewRGBA(image.Rect(0, 0, 20, 16))); err == nil {
		t.Error("image of another size than the frame accepted")
	}
	if err := pl.Show(nil, nil); err == nil {
		t.Error("nil frame accepted")
	}
	v := view()
	pl.Center, pl.Right, pl.Up = mgl32.Vec3{0, 0, -3}, mgl32.Vec3{1.2, 0, 0}, mgl32.Vec3{0, .8, 0}
	if h := f.pass.Pick(&v, viewW/2, viewH/2, 0); h.Panel != nil {
		t.Error("panel hit before it was shown")
	}
	show(t, pl, s, 1)
	if h := f.pass.Pick(&v, viewW/2, viewH/2, 0); h.Panel != pl || pl.Frame() == nil {
		t.Errorf("shown panel not hit: %+v", h)
	}
	// Behind the camera: not hit.
	pl.Center = mgl32.Vec3{0, 0, 3}
	if h := f.pass.Pick(&v, viewW/2, viewH/2, 0); h.Panel != nil {
		t.Errorf("panel behind the camera hit: %+v", h)
	}
	// A nearer panel covers a farther one, in drawing and in picking.
	pl.Center = mgl32.Vec3{0, 0, -3}
	front := f.pass.NewPanel()
	show(t, front, s, 2) // a larger image: Show makes a new texture
	show(t, front, s, 1) // and back
	front.Center, front.Right, front.Up = mgl32.Vec3{.3, 0, -2}, mgl32.Vec3{.4, 0, 0}, mgl32.Vec3{0, .3, 0}
	img := f.draw()
	x, y := center(t, f.pass, "b")
	if h := f.pass.Pick(&v, x, y, 0); h.Panel != front || !h.Control || img.NRGBAAt(int(x), int(y)) != colorFor(h) {
		t.Errorf("front panel: %+v, pixel %v", h, img.NRGBAAt(int(x), int(y)))
	}
	if h := f.pass.Pick(&v, 12, viewH/2, 0); h.Panel != pl {
		t.Errorf("back panel beside the front one: %+v", h)
	}
	front.Close()

	// The probe records only while set, and only for a view drawn.
	f.pass.SetProbe(1, 0, 0)
	f.draw()
	if _, err := f.pass.ProbeDepth(); err == nil {
		t.Error("depth of a view not drawn")
	}
	f.pass.SetProbe(0, 0, 0)
	f.draw()
	if d, err := f.pass.ProbeDepth(); err != nil || d != 0 {
		t.Errorf("depth of an empty pixel: %v, %v", d, err)
	}
	f.pass.ClearProbe()
	if _, err := f.pass.ProbeDepth(); err == nil {
		t.Error("depth after ClearProbe")
	}
	if f.pass.Name() != "worldui" || !f.pass.OwnTargets() {
		t.Error("pass name or targets")
	}
	if _, err := Register(f.r); err == nil {
		t.Error("registered the same shaders twice")
	}

	pl.Close()
	pl.Close()
	if len(f.pass.panels) != 0 || pl.Show(frame, image.NewRGBA(image.Rect(0, 0, 24, 16))) == nil {
		t.Error("closed panel still in the pass or accepts images")
	}
	f.draw() // the closed panel is not drawn
}

func newRenderer(t *testing.T) *render.Renderer {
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

// save writes img when TROGON_WORLDUI_OUT names a directory.
func save(t *testing.T, name string, img *image.NRGBA) {
	dir := os.Getenv("TROGON_WORLDUI_OUT")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Log(err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
		t.Log(err)
	}
}
