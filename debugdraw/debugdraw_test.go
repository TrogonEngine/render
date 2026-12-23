package debugdraw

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
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

const viewW, viewH = 96, 64

var red = mgl32.Vec4{1, 0, 0, 1}

type fixture struct {
	t *testing.T
	r *render.Renderer
	p *Pass
	k gfx.FramePacket
}

// newFixture shows a unit cube at the origin from four metres away.
func newFixture(t *testing.T, cfg render.Config) *fixture {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	cfg.ShadowSize, cfg.ProbeSize, cfg.TargetBucket = 64, 16, 32
	cfg.Logger = slog.New(slog.NewTextHandler(new(bytes.Buffer), nil))
	r, err := render.New(dev, cfg)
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
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := p.Prewarm(gfx.FormatRGBA8Unorm); err != nil {
		t.Fatal(err)
	}
	cube, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, r: r, p: p}
	f.k = gfx.FramePacket{Sun: testscene.Sun(), Views: []gfx.View{{Width: viewW, Height: viewH,
		View: mgl32.LookAtV(mgl32.Vec3{0, 0, 4}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(mgl32.DegToRad(45), float32(viewW)/viewH, .1)}},
		Instances: []gfx.Instance{{Mesh: cube, Transform: mgl32.Scale3D(.5, .5, .5), Color: mgl32.Vec4{0, 0, 1, 1}}}}
	return f
}

func (f *fixture) draw(frames int) *image.NRGBA {
	f.t.Helper()
	for range frames {
		f.k.Frame++
		if err := f.r.Render(&f.k); err != nil {
			f.t.Fatal(err)
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, viewW, viewH))
	if err := f.r.ReadView(0, img.Pix); err != nil {
		f.t.Fatal(err)
	}
	return img
}

// at is the pixel that shows world point v.
func (f *fixture) at(img *image.NRGBA, v mgl32.Vec3) color.NRGBA {
	c := f.k.Views[0].Proj.Mul4(f.k.Views[0].View).Mul4x1(v.Vec4(1))
	return img.NRGBAAt(int((c[0]/c[3]*.5+.5)*viewW), int((.5-c[1]/c[3]*.5)*viewH))
}

// horizontal is a line through the whole view at height y and depth z.
func horizontal(y, z float32) (a, b mgl32.Vec3) {
	return mgl32.Vec3{-9, y, z}, mgl32.Vec3{9, y, z}
}

var configs = map[string]render.Config{
	"plain":    {},
	"temporal": {AntiAliasing: render.AATemporal},
	"scaled":   {ResolutionScale: .5},
	"msaa":     {AntiAliasing: render.AAMSAA4x},
}

func TestDepthTest(t *testing.T) {
	for name, cfg := range configs {
		t.Run(name, func(t *testing.T) {
			if cfg.AntiAliasing == render.AAMSAA4x && os.Getenv("GOD3_GFX_BACKEND") == "" {
				t.Skip("software has no multisampled depth")
			}
			f := newFixture(t, cfg)
			frames := 1
			if name == "temporal" {
				frames = 4
			}
			clean := f.draw(frames)
			center, side := mgl32.Vec3{0, 0, 0}, mgl32.Vec3{1.4, 0, 0}
			want := color.NRGBA{255, 0, 0, 255}

			a, b := horizontal(0, 1)
			f.p.Line(a, b, Style{Color: red, Width: 3})
			front := f.draw(frames)
			save(t, name+"-front", front)
			if got := f.at(front, center); got != want {
				t.Errorf("line in front of the cube is %v", got)
			}

			f.p.Clear()
			a, b = horizontal(0, -1)
			f.p.Line(a, b, Style{Color: red, Width: 3})
			behind := f.draw(frames)
			if got, was := f.at(behind, center), f.at(clean, center); got.R > was.R+3 {
				t.Errorf("line behind the cube shows: %v, was %v", got, was)
			}
			if got := f.at(behind, side); got != want {
				t.Errorf("line beside the cube is %v", got)
			}

			f.p.Clear()
			f.p.Line(a, b, Style{Color: red, Width: 3, Hidden: .5})
			ghost := f.draw(frames)
			if got, was := f.at(ghost, center), f.at(clean, center); math.Abs(float64(got.R)-(255+float64(was.R))/2) > 4 {
				t.Errorf("half-hidden line is %v over %v", got, was)
			}

			f.p.Clear()
			if got := f.draw(frames); name != "temporal" && !bytes.Equal(got.Pix, clean.Pix) {
				t.Error("lines remain after Clear")
			}
		})
	}
}

// Edges drawn exactly on a surface must not flicker into it.
func TestLinesOnSurface(t *testing.T) {
	f := newFixture(t, render.Config{})
	f.k.Views[0].View = mgl32.LookAtV(mgl32.Vec3{2, 1.5, 3}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	f.p.Line(mgl32.Vec3{-.5, 0, .5}, mgl32.Vec3{.5, 0, .5}, Style{Color: red, Width: 2})
	f.p.Line(mgl32.Vec3{.5, 0, .5}, mgl32.Vec3{.5, 0, -.5}, Style{Color: red, Width: 2})
	img := f.draw(1)
	save(t, "surface", img)
	for i := range 17 {
		s := float32(i)/16*.9 - .45
		for _, v := range []mgl32.Vec3{{s, 0, .5}, {.5, 0, s}} {
			if c := f.at(img, v); c.R < 128 {
				t.Errorf("line at %v is %v", v, c)
			}
		}
	}
}

// Every output encoding shows the same colour.
func TestOutputFormats(t *testing.T) {
	for _, format := range []gfx.TextureFormat{gfx.FormatRGBA8UnormSRGB, gfx.FormatRGBA16Float, gfx.FormatRGB10A2Unorm} {
		f := newFixture(t, render.Config{ColorFormat: format, Display: render.Display{PaperWhite: 200, Peak: 1000, UI: 200}})
		a, b := horizontal(0, 1)
		f.p.Line(a, b, Style{Color: mgl32.Vec4{.5, .05, .05, 1}, Width: 5})
		c := f.at(f.draw(1), mgl32.Vec3{})
		if d := math.Abs(float64(c.R) - 188); d > 3 || c.G < 58 || c.G > 67 || c.B != c.G {
			t.Errorf("format %v shows %v, want {188 63 63}", format, c)
		}
	}
}

func TestWidthAndNearPlane(t *testing.T) {
	f := newFixture(t, render.Config{})
	f.k.Instances = nil
	for _, w := range []float32{1, 2, 5, 9} {
		f.p.Clear()
		a, b := horizontal(0, 0)
		f.p.Line(a, b, Style{Color: red, Width: w})
		img := f.draw(1)
		var sum float64
		for y := range viewH {
			if img.NRGBAAt(viewW/2, y).R > 127 {
				sum++
			}
		}
		if math.Abs(sum-float64(w)) > 1 {
			t.Errorf("width %g covers %g pixels", w, sum)
		}
	}
	// One end is behind the camera.
	f.p.Clear()
	f.p.Line(mgl32.Vec3{0, -.5, 9}, mgl32.Vec3{0, 0, 0}, Style{Color: red, Width: 3})
	img := f.draw(1)
	save(t, "near", img)
	if c := f.at(img, mgl32.Vec3{0, 0, .1}); c.R < 200 {
		t.Errorf("clipped line is missing: %v", c)
	}
	if c := img.NRGBAAt(viewW/2, viewH-1); c.R < 200 {
		t.Errorf("clipped line does not reach the bottom edge: %v", c)
	}
	if c := img.NRGBAAt(viewW/2, 4); c.R > 50 {
		t.Errorf("clipped line wraps to the top: %v", c)
	}
	// Both ends are.
	f.p.Clear()
	f.p.Line(mgl32.Vec3{-1, 0, 9}, mgl32.Vec3{1, 0, 5}, Style{Color: red, Width: 3})
	for i, c := range f.draw(1).Pix {
		if i%4 == 0 && c > 50 {
			t.Fatal("a line behind the camera is drawn")
		}
	}
}

func TestShapes(t *testing.T) {
	f := newFixture(t, render.Config{})
	s := Style{Color: red, Width: 1, Hidden: .3}
	eye := mgl32.LookAtV(mgl32.Vec3{-1, .5, 1}, mgl32.Vec3{0, 0, -1}, mgl32.Vec3{0, 1, 0})
	for _, e := range []struct {
		name  string
		lines int
		add   func()
	}{
		{"box", 12, func() { f.p.Box(mgl32.Vec3{-.6, -.6, -.6}, mgl32.Vec3{.6, .6, .6}, s) }},
		{"frustum", 12, func() { f.p.Frustum(eye, gfx.PerspectiveReverseZ(1, 1, .1), 2, s) }},
		{"sphere", 3 * circleSteps, func() { f.p.Sphere(mgl32.Vec3{}, .9, s) }},
		{"capsule", 4*circleSteps + 4, func() { f.p.Capsule(mgl32.Vec3{0, -.5, 0}, mgl32.Vec3{0, .5, 0}, .5, s) }},
		{"arrow", 5, func() { f.p.Arrow(mgl32.Vec3{-1, 0, 1}, mgl32.Vec3{1, .5, 1}, s) }},
		{"axes", 3, func() { f.p.Axes(mgl32.Ident4(), 1, Style{Width: 2, Hidden: 1}) }},
		{"grid", 22, func() { f.p.Grid(mgl32.Vec3{0, -.5, 0}, .25, 5, s) }},
		{"path", 2, func() { f.p.Polyline(s, mgl32.Vec3{}, mgl32.Vec3{1, 0, 0}, mgl32.Vec3{1, 1, 0}) }},
	} {
		f.p.Clear()
		e.add()
		if f.p.Lines() != e.lines {
			t.Errorf("%s has %d lines, want %d", e.name, f.p.Lines(), e.lines)
		}
		save(t, "shape-"+e.name, f.draw(1))
	}
	// The far corners of a frustum are at the requested distance.
	f.p.Clear()
	f.p.Frustum(mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 1, .1), 2, s)
	far := float32(0)
	for i := 0; i < len(f.p.data); i += stride {
		far = min(far, math.Float32frombits(uint32(f.p.data[i+20])|uint32(f.p.data[i+21])<<8|uint32(f.p.data[i+22])<<16|uint32(f.p.data[i+23])<<24))
	}
	if math.Abs(float64(far)+2) > 1e-3 {
		t.Errorf("frustum ends at z %g, want -2", far)
	}
}

// The view cache must notice new lines, and nothing may leak.
func TestLifetime(t *testing.T) {
	dev := null.New(null.Config{})
	r, err := render.New(dev, render.Config{NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	v := gfx.View{Width: 64, Height: 32, View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 2, .1)}
	k := &gfx.FramePacket{Views: []gfx.View{{}, v, v}} // the first view is skipped
	drawn := func() bool {
		t.Helper()
		k.Frame++
		ok, err := r.RenderIfChanged(k, 1)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	k.Views = k.Views[1:]
	for range 20 {
		drawn()
	}
	if drawn() {
		t.Fatal("the static view keeps drawing")
	}
	p.Line(mgl32.Vec3{}, mgl32.Vec3{0, 0, -1}, Style{Color: red})
	if !drawn() {
		t.Error("a new line did not redraw the view")
	}
	k.Views = []gfx.View{{}, v}
	for i := range 6 {
		k.Views[1].Width += 200
		k.Frame++
		if err := r.Render(k); err != nil {
			t.Fatal(i, err)
		}
	}
	if len(p.depths) > 3 {
		t.Errorf("%d depth groups are kept", len(p.depths))
	}
	nan := float32(math.NaN())
	p.Line(mgl32.Vec3{nan}, mgl32.Vec3{}, Style{Color: red})
	if p.Lines() != 1 {
		t.Error("a line that is not finite was kept")
	}
	for range MaxLines + 4 {
		p.Line(mgl32.Vec3{}, mgl32.Vec3{1}, Style{Color: red})
	}
	if p.Lines() != MaxLines || p.Dropped() != 5 {
		t.Errorf("%d lines, %d dropped", p.Lines(), p.Dropped())
	}
	p.Close()
	if err := r.Render(k); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	if err := dev.Close(); err != nil {
		t.Error(err) // fails on leaked handles
	}
}

// save writes img when TROGON_DEBUGDRAW_OUT names a directory.
func save(t *testing.T, name string, img *image.NRGBA) {
	dir := os.Getenv("TROGON_DEBUGDRAW_OUT")
	if dir == "" {
		return
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
