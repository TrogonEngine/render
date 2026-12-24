package render

import (
	"bytes"
	"image"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func onVulkan() bool { return os.Getenv("GOD3_GFX_BACKEND") == "vulkan" }

func toLinear(c mgl32.Vec3) mgl32.Vec3 {
	for i, x := range c {
		if x <= .04045 {
			c[i] = x / 12.92
		} else {
			c[i] = float32(math.Pow(float64(x+.055)/1.055, 2.4))
		}
	}
	return c
}

// light is the mean of an area as light, which is what an eye far away sees.
func light(img *image.NRGBA, area image.Rectangle) (sum mgl32.Vec3) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			sum = sum.Add(toLinear(rgbOf(img.NRGBAAt(x, y))))
		}
	}
	return sum.Mul(1 / float32(area.Dx()*area.Dy()))
}

// unevenness is how much an area varies.
func unevenness(img *image.NRGBA, area image.Rectangle) (sum float32) {
	mean := meanOf(img, area)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			sum += rgbOf(img.NRGBAAt(x, y)).Sub(mean).Len()
		}
	}
	return sum / float32(area.Dx()*area.Dy())
}

// Sizes are for a height of 1080, so these pictures show a fifth of them.
const styleW, styleH = 384, 216

// eachStyleMode draws the same scene in every mode without a style, and checks
// that taking the style away brings that picture back. The software backend takes
// seconds for each picture, so there it is only the mode soft: "off", where a
// style adds the passes, or "fsr", where it goes between those that are there.
func eachStyleMode(t *testing.T, soft string, scene []lamp, test func(t *testing.T, s *stage, plain *image.NRGBA)) {
	for name, cfg := range lookModes() {
		if !onVulkan() && name != soft {
			continue
		}
		t.Run(name, func(t *testing.T) {
			s := newStage(t, styleW, styleH, cfg)
			s.lamps(scene...)
			plain := s.draw()
			if st := &s.r.views[0].look.style; st.u != 0 || st.graded.id != 0 || len(s.r.cache.programs[printShader].variants) > 0 {
				t.Fatal("something without a style")
			}
			test(t, s, plain)
			s.post(PostProcess{})
			if back := s.draw(); !s.r.temporal() && !bytes.Equal(back.Pix, plain.Pix) || change(back, plain, plain.Rect) > 2000 {
				t.Error("the picture did not come back")
			}
		})
	}
}

func wall(c mgl32.Vec3) lamp { return lamp{styleW / 2, styleH / 2, styleW, 20, c} }

// Dots leave the mean of an even area what the inks make it, and print nothing
// but ink on paper. Large pixels are even, and have the levels asked for.
func TestPrintImage(t *testing.T) {
	sideBySide(t)
	scene := []lamp{wall(mgl32.Vec3{.25, .12, .4}), {300, 60, 40, 10, mgl32.Vec3{.8, .5, .1}}}
	eachStyleMode(t, "off", scene, func(t *testing.T, s *stage, plain *image.NRGBA) {
		area := image.Rect(20, 20, 180, 180)
		c := light(plain, area)
		want := mgl32.Vec3{}
		for i := range c {
			want[i] = float32(math.Pow(float64(c[i]), .7))
		}
		s.post(PostProcess{Halftone: gfx.Halftone{Strength: 1, Size: 40}})
		dots := s.draw()
		if got := light(dots, area); got.Sub(want).Len() > .03 {
			t.Errorf("%v printed as %v, want %v", c, got, want)
		}
		if unevenness(dots, area) < .3 {
			t.Error("no dots")
		}
		s.post(PostProcess{Halftone: gfx.Halftone{Strength: 1, Size: 40, Mono: 1}})
		mono := s.draw()
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				if c := mono.NRGBAAt(x, y); absDiff(c.R, c.G) > 1 || absDiff(c.G, c.B) > 1 {
					t.Fatalf("a coloured dot %v", c)
				}
			}
		}

		s.post(PostProcess{PixelArt: gfx.PixelArt{Strength: 1, Size: 40, Levels: 3}})
		large := s.draw()
		seen := map[uint8]bool{}
		for y := range styleH {
			for x := range styleW {
				c := large.NRGBAAt(x, y)
				if o := large.NRGBAAt(x&^7, y&^7); absDiff(c.R, o.R) > 1 || absDiff(c.G, o.G) > 1 || absDiff(c.B, o.B) > 1 {
					t.Fatalf("%v at %d,%d in a pixel of %v", c, x, y, o)
				}
				seen[c.G] = true
			}
		}
		if len(seen) > 3 || len(seen) < 2 {
			t.Errorf("%d levels of 3", len(seen))
		}
		s.post(PostProcess{PixelArt: gfx.PixelArt{Strength: 1, Size: 10, Levels: 3, Dither: 1}})
		if got, want := meanOf(s.draw(), image.Rect(20, 20, 180, 180)), rgbOf(plain.NRGBAAt(100, 100)); got.Sub(want).Len() > .12 {
			t.Errorf("dithering made %v of %v", got, want)
		}
	})
}

func absDiff(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }

// Lines run around a box before a wall and nowhere on them. The shade gets
// strokes and the light does not, and paper takes the colours.
func TestInkImage(t *testing.T) {
	sideBySide(t)
	box := lamp{120, 108, 50, 6, mgl32.Vec3{.6, .6, .6}}
	scene := []lamp{wall(mgl32.Vec3{.6, .6, .6}), box, {290, 108, 50, 6, mgl32.Vec3{.03, .03, .03}}}
	eachStyleMode(t, "off", scene, func(t *testing.T, s *stage, plain *image.NRGBA) {
		s.post(PostProcess{Ink: gfx.Ink{Strength: 1, Width: 8, Color: mgl32.Vec3{.4, 0, 0}}})
		img := s.draw()
		if edge := meanOf(img, image.Rect(70, 80, 72, 130)); edge[1] > .7 || edge[0] < edge[1]+.1 { // the box is .8
			t.Errorf("the line is %v", edge)
		}
		for _, area := range []image.Rectangle{image.Rect(82, 70, 160, 146), image.Rect(10, 10, 60, 200), image.Rect(250, 70, 330, 146)} {
			if d := change(img, plain, area) / float32(area.Dx()*area.Dy()); d > .012 {
				t.Errorf("ink on an even area %v: %g", area, d)
			}
		}
		s.post(PostProcess{Ink: gfx.Ink{Hatching: 1, Paper: 1, Spacing: 40, Width: 8}})
		img = s.draw()
		lit, shade := image.Rect(82, 70, 160, 146), image.Rect(250, 70, 330, 146)
		if got := meanOf(img, lit); brightness(got) < .97 {
			t.Errorf("light on paper is %v", got)
		}
		if got := brightness(meanOf(img, shade)); got > .92 || got < .3 || unevenness(img, shade) < .08 {
			t.Errorf("strokes in the shade: mean %g, spread %g", got, unevenness(img, shade))
		}
	})
}

// A crease is a line by its angle, and a plane is none however flat it lies to
// the eye.
func TestInkCreases(t *testing.T) {
	sideBySide(t)
	s := newStage(t, styleW, styleH, Config{AntiAliasing: AAOff})
	mesh, white := s.mesh(testscene.CubeMesh()), s.unlit(mgl32.Vec4{1, 1, 1, 1})
	ink := func(creases float32, tr mgl32.Mat4, area image.Rectangle) float32 {
		s.p.Instances = []gfx.Instance{{Mesh: mesh, Material: white, Color: mgl32.Vec4{.5, .5, .5, 1}, Transform: tr}}
		s.post(PostProcess{})
		plain := s.draw()
		s.post(PostProcess{Ink: gfx.Ink{Strength: 1, Width: 8, Creases: creases}})
		return change(s.draw(), plain, area)
	}
	// Two sides of a cube, whose edge is in the middle of the picture.
	corner := mgl32.Translate3D(0, 0, -5).Mul4(mgl32.HomogRotate3DY(math.Pi / 4))
	middle := image.Rect(styleW/2-8, 90, styleW/2+8, 126)
	if a, b := ink(0, corner, middle), ink(-1, corner, middle); a < 20 || b > 1 {
		t.Errorf("an edge of a cube drew %g, and %g with outlines alone", a, b)
	}
	floor := mgl32.Translate3D(0, -1.5, -200).Mul4(mgl32.Scale3D(500, 1, 199))
	if a := ink(1, floor, image.Rect(0, 130, styleW, 200)); a > 5 {
		t.Errorf("a floor has lines: %g", a)
	}
	// In parallel projection too.
	s.p.Views[0].Proj = orthoReverseZ(4*float32(styleW)/styleH, 4, .1, 50)
	if a := ink(0, corner, middle); a < 20 {
		t.Errorf("no edge in parallel projection: %g", a)
	}
}

func orthoReverseZ(halfW, halfH, near, far float32) mgl32.Mat4 {
	return mgl32.Mat4{1 / halfW, 0, 0, 0, 0, 1 / halfH, 0, 0, 0, 0, 1 / (far - near), 0, 0, 0, far / (far - near), 1}
}

// Strokes are fixed to the world: moving the eye along a wall moves them.
func TestHatchingStays(t *testing.T) {
	sideBySide(t)
	s := newStage(t, styleW, styleH, Config{AntiAliasing: AAOff})
	s.lamps(wall(mgl32.Vec3{.03, .03, .03}))
	s.p.Instances[0].Transform = mgl32.Translate3D(0, 0, -20).Mul4(mgl32.Scale3D(200, 200, .001))
	s.post(PostProcess{Ink: gfx.Ink{Hatching: 1, Paper: 1, Spacing: 40, Width: 8}})
	a := s.draw()
	const step = 7 // pixels
	s.p.Views[0].View = mgl32.Translate3D(-step*2*20/s.p.Views[0].Proj[5]/styleH, 0, 0)
	b := s.draw()
	var moved, still float32
	for y := 40; y < 180; y++ {
		for x := 40; x < 300; x++ {
			at := rgbOf(b.NRGBAAt(x, y))
			moved += at.Sub(rgbOf(a.NRGBAAt(x+step, y))).Len()
			still += at.Sub(rgbOf(a.NRGBAAt(x, y))).Len()
		}
	}
	if moved > .1*still || still < 100 {
		t.Errorf("strokes that move with the wall differ by %g, with the picture by %g", moved, still)
	}
}

// Painting takes specks away and keeps edges.
func TestPainterlyImage(t *testing.T) {
	sideBySide(t)
	scene := []lamp{wall(mgl32.Vec3{.12, .2, .35}), {100, 108, 60, 10, mgl32.Vec3{.7, .35, .1}}}
	for i := range 60 {
		k := float32(i)
		scene = append(scene, lamp{220 + 14*float32(i%10), 50 + 20*float32(i/10), 1, 9, mgl32.Vec3{.3, .4, .6}.Mul(1 - .01*k)})
	}
	specks := image.Rect(215, 45, 355, 160)
	eachStyleMode(t, "fsr", scene, func(t *testing.T, s *stage, plain *image.NRGBA) {
		s.post(PostProcess{Painterly: gfx.Painterly{Strength: 1, Size: 16}})
		img := s.draw()
		if a, b := unevenness(plain, specks), unevenness(img, specks); b > .85*a {
			t.Errorf("specks vary by %g, before by %g", b, a)
		}
		in, out := rgbOf(img.NRGBAAt(155, 108)), rgbOf(img.NRGBAAt(165, 108))
		if in.Sub(rgbOf(plain.NRGBAAt(155, 108))).Len() > .03 || out.Sub(rgbOf(plain.NRGBAAt(165, 108))).Len() > .03 {
			t.Errorf("the edge became %v %v", in, out)
		}
		if d := change(img, plain, image.Rect(60, 70, 140, 146)) / (80 * 76); d > .01 {
			t.Errorf("an even area changed by %g", d)
		}
		// All of them together, over glass.
		s.p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -5}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{.3, .1, .1, .3}}}
		s.post(PostProcess{Painterly: gfx.Painterly{Strength: 1}, Ink: gfx.Ink{Strength: 1, Hatching: .5}, PixelArt: gfx.PixelArt{Strength: 1, Size: 20},
			Halftone: gfx.Halftone{Strength: .5, Size: 40}, Flare: gfx.Flare{Strength: 1}, LocalExposure: gfx.LocalExposure{Shadows: .3}})
		if all := s.draw(); change(all, plain, plain.Rect) < 1000 {
			t.Error("the looks do not combine")
		}
		s.p.Billboards = nil
	})
}

// HDR output prints on paper white, whatever the light behind it.
func TestStylesHDR(t *testing.T) {
	sideBySide(t)
	const paper = 200
	for _, format := range []gfx.TextureFormat{gfx.FormatRGBA16Float, gfx.FormatRGB10A2Unorm} {
		s := newStage(t, styleW, styleH, Config{ColorFormat: format, Display: Display{paper, 1000, 200}})
		s.lamps(lamp{styleW / 2, styleH / 2, styleW, 20, mgl32.Vec3{30, 30, 30}}, lamp{100, 108, 40, 6, mgl32.Vec3{.02, .02, .02}})
		read := func(p PostProcess) []mgl32.Vec4 {
			s.post(p)
			s.draw()
			v, err := s.r.ReadLinearView(0)
			if err != nil {
				t.Skip(err)
			}
			return v
		}
		at := styleH/2*styleW + 300
		white := read(PostProcess{Ink: gfx.Ink{Strength: 1, Paper: 1}})[at]
		plain := read(PostProcess{})[at]
		dots := read(PostProcess{Halftone: gfx.Halftone{Strength: 1, Size: 40}})[at]
		if plain[1] < 1.5*white[1] || abs32(dots[1]-white[1]) > .03*white[1] {
			t.Errorf("%v: light %g, paper %g, printed %g", format, plain[1], white[1], dots[1])
		}
	}
}

// Patterns follow the scene when the camera turns, and start over at a cut.
func TestPatternFollowsCamera(t *testing.T) {
	v := gfx.View{View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 16./9, .1)}
	var s styleTargets
	s.follow(&v, 1920, 1080)
	for i := 1; i <= 100; i++ {
		v.View = mgl32.HomogRotate3DY(.001 * float32(i)) // to the right
		s.follow(&v, 1920, 1080)
	}
	// What was in the middle went that far to the left.
	if want := .1 * float64(v.Proj[0]) * 960; math.Abs(s.at[0]-want) > .01*math.Abs(want) || math.Abs(s.at[1]) > .1 {
		t.Errorf("moved %v, want %g", s.at, want)
	}
	at := s.at
	v.View = mgl32.HomogRotate3DY(2)
	if s.follow(&v, 1920, 1080); s.at != at {
		t.Error("followed a cut")
	}
	v.Proj = orthoReverseZ(16, 9, .1, 50)
	s.follow(&v, 1920, 1080)
	at = s.at
	v.View = mgl32.Translate3D(-1, .5, 0).Mul4(v.View)
	s.follow(&v, 1920, 1080)
	if x, y := s.at[0]-at[0], s.at[1]-at[1]; math.Abs(x-60) > .1 || math.Abs(y-30) > .1 {
		t.Errorf("a parallel view moved it by %g, %g", x, y)
	}
}

// The curve that turns an amount of ink into the size of its dots, as in
// dot_ink of style_print.wgsl.
func TestDotArea(t *testing.T) {
	const n = 512
	for _, amount := range []float64{0, .05, .2, .5, .7, .95, 1} {
		x := 1 - 2*amount
		level := x * (.55229455 + x*x*(.67906203-.23136828*x*x))
		inside := 0
		for i := range n {
			for j := range n {
				if .5*(math.Cos(2*math.Pi*(float64(i)+.5)/n)+math.Cos(2*math.Pi*(float64(j)+.5)/n)) > level {
					inside++
				}
			}
		}
		if got := float64(inside) / (n * n); math.Abs(got-amount) > .011 {
			t.Errorf("%g of ink covers %g", amount, got)
		}
	}
}

// A style on a window keeps the HUD, makes nothing anew from frame to frame and
// gives all it made back.
func TestStyleResources(t *testing.T) {
	for _, aa := range []AntiAliasing{AAOff, AATemporal} {
		r, dev := newRenderer(t, null.Config{SurfaceWidth: 640, SurfaceHeight: 360}, Config{AntiAliasing: aa})
		m, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		if err := r.SetPostProcess(PostProcess{Painterly: gfx.Painterly{Strength: 1}, Ink: gfx.Ink{Strength: 1}, Halftone: gfx.Halftone{Strength: 1}}); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(dev.SurfaceFormat()); err != nil {
			t.Fatal(err)
		}
		p := packet([]gfx.MeshID{m}, 3)
		p.Views[0].Target = gfx.TargetSurface
		draw := func(hud *image.RGBA) {
			t.Helper()
			for range 3 {
				if err := r.SetSurfaceHUD(hud, 1); err != nil {
					t.Fatal(err)
				}
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
			}
		}
		hud := image.NewRGBA(image.Rect(0, 0, 200, 40))
		draw(hud)
		if !r.views[0].look.style.print {
			t.Fatal("prewarming left out the style")
		}
		draw(nil)
		before := dev.Counts().Creates
		draw(hud)
		draw(nil)
		if got := dev.Counts().Creates; got != before {
			t.Errorf("%s: resources made from frame to frame: %v, before %v", aa, got, before)
		}
		for _, size := range [][2]uint32{{1280, 720}, {300, 180}} {
			dev.SetSurfaceSize(size[0], size[1])
			draw(hud)
		}
		closeAll(t, r, dev)
	}
}

// In motion strokes and dots go along with the scene and stay as crisp as at
// rest, with temporal anti-aliasing too.
func TestStylesInMotion(t *testing.T) {
	sideBySide(t)
	modes, frames := []AntiAliasing{AAOff, AATemporal}, 12
	if !onVulkan() {
		modes, frames = modes[:1], 2
	}
	for _, aa := range modes {
		for name, look := range map[string]PostProcess{
			"strokes": {Ink: gfx.Ink{Hatching: 1, Paper: 1, Spacing: 40, Width: 8}},
			"dots":    {Halftone: gfx.Halftone{Strength: 1, Size: 50}},
		} {
			s := newStage(t, styleW, styleH, Config{AntiAliasing: aa})
			s.lamps(wall(mgl32.Vec3{.03, .03, .03}))
			s.p.Instances[0].Transform = mgl32.Translate3D(0, 0, -20).Mul4(mgl32.Scale3D(200, 200, .001))
			s.post(look)
			area := image.Rect(130, 60, 250, 150)
			var last, now *image.NRGBA
			rest := unevenness(s.draw(), area)
			const step = 3 // pixels in the middle of the picture
			for i := range frames {
				s.p.Views[0].View = mgl32.HomogRotate3DY(float32(math.Atan(float64(step*(i+1)) * 2 / styleH / float64(s.p.Views[0].Proj[5]))))
				last, now = now, s.draw()
			}
			var moved, still float32
			for y := area.Min.Y; y < area.Max.Y; y++ {
				for x := area.Min.X; x < area.Max.X; x++ {
					at := rgbOf(now.NRGBAAt(x, y))
					moved += at.Sub(rgbOf(last.NRGBAAt(x+step, y))).Len()
					still += at.Sub(rgbOf(last.NRGBAAt(x, y))).Len()
				}
			}
			if crisp := unevenness(now, area); moved > .15*still || crisp < .7*rest {
				t.Errorf("%s %s: differ by %g along with the wall and by %g in place; vary by %g, at rest %g", aa, name, moved, still, crisp, rest)
			}
		}
	}
}
