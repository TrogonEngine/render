package render

import (
	"image"
	"image/color"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// quarters is a picture with red and green on top, blue and white below.
func quarters(size int) []float32 {
	px := make([]float32, 0, size*size*3)
	for y := range size {
		for x := range size {
			c := [2][2][3]float32{{{1, 0, 0}, {0, 1, 0}}, {{0, 0, 1}, {1, 1, 1}}}[y*2/size][x*2/size]
			px = append(px, c[:]...)
		}
	}
	return px
}

func flat(size int, r, g, b float32) []float32 {
	return slices.Repeat([]float32{r, g, b}, size*size)
}

func TestLightImageTexels(t *testing.T) {
	for _, c := range [][3]float32{{0, 0, 0}, {1, .5, .25}, {.001, .002, .003}, {900, 3, 0}, {.99999, 0, 0}, {60000, 60000, 60000}} {
		w := packRGB9E5(c[0], c[1], c[2])
		scale := math.Ldexp(1, int(w>>27)-24)
		for i, v := range c {
			got := float64(w>>(9*i)&511) * scale
			if top := float64(max(c[0], c[1], c[2])); math.Abs(got-float64(v)) > top/256 {
				t.Errorf("%v: channel %d is %v", c, i, got)
			}
		}
	}
	// Levels blur, but weigh only the picture: an even one stays even, and
	// the last level is the mean.
	var f lightImageFilter
	dst := make([]byte, lightImageTexels(64)*4)
	f.pyramid(dst, flat(64, .5, .25, 2), 64)
	want := packRGB9E5(.5, .25, 2)
	for i := range lightImageTexels(64) {
		if got := uint32(dst[i*4]) | uint32(dst[i*4+1])<<8 | uint32(dst[i*4+2])<<16 | uint32(dst[i*4+3])<<24; got != want {
			t.Fatalf("texel %d of an even picture is %x, want %x", i, got, want)
		}
	}
	if m := f.pyramid(dst, quarters(64), 64); m.Sub(mgl32.Vec3{.5, .5, .5}).Len() > 1e-4 {
		t.Errorf("mean %v", m)
	}
	if m := f.from[:3]; math.Abs(float64(m[0]-.5)) > .02 || math.Abs(float64(m[2]-.5)) > .02 {
		t.Errorf("last level %v", m)
	}
}

func TestNewLightImage(t *testing.T) {
	im := image.NewNRGBA(image.Rect(3, 5, 3+64, 5+32))
	for y := range 32 {
		for x := range 64 {
			c := color.NRGBA{R: 255, A: 255}
			if x >= 32 {
				c = color.NRGBA{G: 188, A: 255}
			}
			im.Set(3+x, 5+y, c)
		}
	}
	li, err := NewLightImage(im, 2, 1, 16)
	if err != nil || len(li.Frames) != 2 {
		t.Fatal(err, li)
	}
	if a, b := li.Frames[0][:3], li.Frames[1][:3]; a[0] != 1 || a[1] != 0 || b[0] != 0 || math.Abs(float64(b[1])-.5) > .01 {
		t.Errorf("frames start with %v and %v, want linear red and half green", a, b)
	}
	if _, err := NewLightImage(im, 1, 1, 48); err == nil {
		t.Error("accepted a side of 48 texels")
	}
	if _, err := NewLightImage(im, 65, 1, 16); err == nil {
		t.Error("accepted more columns than pixels")
	}
	for name, bad := range map[string]*LightImage{
		"nil": nil, "empty": {Size: 16}, "short": {Size: 16, Frames: [][]float32{{1}}},
		"negative": {Size: 16, Frames: [][]float32{flat(16, -1, 0, 0)}}, "nan": {Size: 16, FPS: float32(math.NaN()), Frames: [][]float32{flat(16, 1, 0, 0)}},
	} {
		dev := null.New(null.Config{})
		if _, err := New(dev, Config{LightImages: []*LightImage{bad}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func pictureStage(t *testing.T, images ...*LightImage) *lightStage {
	t.Helper()
	s := stageOf(t, newStage(t, 64, 64, Config{LightImages: images, ProbeSize: 16, AntiAliasing: AAOff, NoBackgroundPrewarm: true}).r)
	rough, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.add(0, 0, 0, 8, 8).Material = rough
	return s
}

func wantHue(t *testing.T, name string, got [3]byte, r, g, b bool) {
	t.Helper()
	for i, on := range []bool{r, g, b} {
		if on && got[i] < 60 || !on && got[i] > 25 {
			t.Errorf("%s: %v", name, got)
			return
		}
	}
}

// A spot throws its picture upright: seen from the lamp, along its
// direction, the picture reads as it does on the page.
func TestSpotPicture(t *testing.T) {
	s := pictureStage(t, &LightImage{Size: 64, Frames: [][]float32{quarters(64)}})
	// The camera looks down with -Z up, a lamp pointing down with +Z up.
	s.p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 3, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .8, Inner: .7,
		Color: mgl32.Vec3{1, 1, 1}, Intensity: 12, Range: 50, Image: 1}}
	at := s.draw(t)
	// The lamp's right is then -X.
	wantHue(t, "top left, red", at(42, 42), true, false, false)
	wantHue(t, "top right, green", at(22, 42), false, true, false)
	wantHue(t, "bottom left, blue", at(42, 22), false, false, true)
	wantHue(t, "bottom right, white", at(22, 22), true, true, true)
	// A picture the renderer does not have is no picture.
	s.p.Lights[0].Image = 2
	wantHue(t, "unknown picture", s.draw(t)(42, 42), true, true, true)
	if s.p.Lights[0].Image != 2 || s.p.Lights[0].Color != (mgl32.Vec3{1, 1, 1}) {
		t.Errorf("drawing changed the packet's light: %+v", s.p.Lights[0])
	}
}

// A point light throws a panorama; its bottom half, here blue and white,
// is what a floor below it takes.
func TestPointPicture(t *testing.T) {
	s := pictureStage(t, &LightImage{Size: 64, Frames: [][]float32{append(flat(64, 1, 0, 0)[:64*32*3], flat(64, 0, 0, 1)[:64*32*3]...)}})
	s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{0, 2, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 8, Range: 50, Image: 1}}
	wantHue(t, "floor", s.draw(t)(40, 32), false, false, true)
	s.p.Lights[0].Direction = mgl32.Vec3{0, 1, 0}
	wantHue(t, "floor, turned over", s.draw(t)(40, 32), true, false, false)
}

// Flipbooks play by the packet's time, fade when asked to, and change when
// a frame is replaced.
func TestPicturePlayback(t *testing.T) {
	s := pictureStage(t, &LightImage{Size: 16, FPS: 10, Frames: [][]float32{flat(16, 1, 0, 0), flat(16, 0, 1, 0), flat(16, 0, 0, 1)}},
		&LightImage{Size: 16, Smooth: true, Frames: [][]float32{flat(16, 1, 0, 0), flat(16, 0, 1, 0)}})
	s.p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 3, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .8,
		Color: mgl32.Vec3{1, 1, 1}, Intensity: 12, Range: 50, Image: 1}}
	s.p.Elapsed = 0
	wantHue(t, "first frame", s.draw(t)(32, 32), true, false, false)
	// Drawing may take more than one frame: place the clock by hand.
	step := func(frame float32) [3]byte {
		t.Helper()
		if err := s.r.ShowLightImage(1, frame); err != nil {
			t.Fatal(err)
		}
		s.p.Elapsed = .1
		if err := s.r.Render(s.p); err != nil {
			t.Fatal(err)
		}
		s.p.Elapsed = 0
		return s.draw(t)(32, 32)
	}
	wantHue(t, "second", step(0), false, true, false)
	wantHue(t, "third", step(1), false, false, true)
	wantHue(t, "round again", step(2.5), true, false, false)
	if err := s.r.UpdateLightImage(1, 0, flat(16, 0, 1, 1)); err != nil {
		t.Fatal(err)
	}
	wantHue(t, "replaced", s.draw(t)(32, 32), false, true, true)
	s.p.Lights[0].Image = 2
	if err := s.r.ShowLightImage(2, .5); err != nil {
		t.Fatal(err)
	}
	if c := s.draw(t)(32, 32); c[0] < 60 || c[1] < 60 || c[2] > 25 {
		t.Errorf("halfway through a fade: %v", c)
	}
	if s.r.ShowLightImage(2, 2) == nil || s.r.UpdateLightImage(3, 0, nil) == nil || s.r.UpdateLightImage(1, 0, flat(8, 1, 1, 1)) == nil {
		t.Error("accepted a frame or a picture that is not there")
	}
	// A running flipbook keeps a view from being reused, a still one does not.
	if !s.r.shared.images.playing(&gfx.FramePacket{Lights: []gfx.Light{{Image: 1}}}) || s.r.shared.images.playing(s.p) {
		t.Error("playing")
	}
}

// panelLight is the reference: the light of a picture on a rectangle at a
// floor point, by summing its texels.
func panelLight(at mgl32.Vec3, l *gfx.Light, px []float32, size int) (sum mgl32.Vec3) {
	front, right, up := areaFrame(l)
	for y := range size {
		for x := range size {
			u, v := (float32(x)+.5)/float32(size)*2-1, 1-(float32(y)+.5)/float32(size)*2
			to := l.Position.Add(right.Mul(u)).Add(up.Mul(v)).Sub(at)
			d2 := to.LenSqr()
			w := max(0, to[1]) * max(0, -to.Dot(front)) / (d2 * d2)
			c := px[(y*size+x)*3:]
			sum = sum.Add(mgl32.Vec3{c[0], c[1], c[2]}.Mul(w))
		}
	}
	// Radiance is colour times intensity over the area.
	return sum.Mul(l.Intensity / float32(size*size))
}

// A floor in front of a screen takes the colours of the screen's parts near
// it, as summing the light of every texel gives.
func TestPanelPicture(t *testing.T) {
	sideBySide(t)
	const size = 64
	// Red to the left, green to the right, blue below.
	var px []float32
	for i := range size * size {
		x, y := (float32(i%size)+.5)/size, (float32(i/size)+.5)/size
		px = append(px, 1-x, x, y)
	}
	s := pictureStage(t, &LightImage{Size: size, Frames: [][]float32{px, quarters(size)}})
	screen := gfx.Light{Type: gfx.LightRect, Position: mgl32.Vec3{0, .9, -2}, Direction: mgl32.Vec3{0, 0, 1}, Width: 3, Height: 1.6,
		Color: mgl32.Vec3{1, 1, 1}, Intensity: 6, Range: 100, Image: 1}
	step := 6 * float32(math.Tan(.6)) / 32
	for _, q := range [][2]int{{24, 20}, {40, 20}, {20, 30}, {44, 30}, {32, 44}} {
		x, z := (float32(q[0])+.5-32)*step, (float32(q[1])+.5-32)*step
		s.p.Lights = []gfx.Light{screen}
		got := s.draw(t)(q[0], q[1])
		e := panelLight(mgl32.Vec3{x, 0, z}, &screen, px, size)
		s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{x, 2, z}, Color: e, Intensity: 4, Range: 100, Radius: -1}}
		want := s.draw(t)(q[0], q[1])
		t.Logf("%.2f %.2f: %v, reference %v", x, z, got, want)
		for c := range got {
			if d := int(got[c]) - int(want[c]); d < -20 || d > 20 {
				t.Errorf("at %.2f, %.2f the screen gives %v, its texels %v", x, z, got, want)
				break
			}
		}
	}
	// A polished floor shows the picture itself, upside down.
	metal, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Metallic: 1, Roughness: .08}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.r.ShowLightImage(1, 1); err != nil {
		t.Fatal(err)
	}
	s.p.Instances[0].Material = metal
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.2, 4}, mgl32.Vec3{0, 0, 0}, mgl32.Vec3{0, 1, 0})
	s.p.Lights = []gfx.Light{screen}
	at := s.draw(t)
	where := func(x, y float32) (int, int) {
		// The floor point that mirrors a point of the screen to the camera.
		eye := mgl32.Vec3{0, 1.2, 4}
		k := eye[1] / (eye[1] + y)
		floor := mgl32.Vec3{x * k, 0, eye[2] + (-2-eye[2])*k}
		clip := s.p.Views[0].Proj.Mul4(s.p.Views[0].View).Mul4x1(floor.Vec4(1))
		return int((clip[0]/clip[3]*.5 + .5) * 64), int((.5 - clip[1]/clip[3]*.5) * 64)
	}
	for _, c := range []struct {
		name    string
		x, y    float32
		r, g, b bool
	}{{"red", -.8, 1.35, true, false, false}, {"green", .8, 1.35, false, true, false}, {"blue", -.8, .5, false, false, true}, {"white", .8, .5, true, true, true}} {
		x, y := where(c.x, c.y)
		wantHue(t, "mirrored "+c.name, at(x, y), c.r, c.g, c.b)
	}
}

// The fog in front of a slide projector takes its colours.
func TestPictureFog(t *testing.T) {
	px := flat(32, 1, 0, 0)
	for y := range 32 {
		for x := 16; x < 32; x++ {
			copy(px[(y*32+x)*3:], []float32{0, 0, 1})
		}
	}
	for _, half := range []bool{false, true} {
		s := pictureStage(t, &LightImage{Size: 32, Frames: [][]float32{px}})
		s.p.Instances = nil
		s.p.Environment.HalfResolutionAtmosphere = half
		s.p.Environment.Fog = gfx.VolumetricFog{Density: .15, Distance: 12, Steps: 24}
		s.p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 0, 3.5}, Direction: mgl32.Vec3{0, 0, -1}, Outer: .7, Inner: .6,
			Color: mgl32.Vec3{1, 1, 1}, Intensity: 60, Range: 20, Volumetric: 4, Image: 1}}
		at := s.draw(t)
		// The beam goes up the picture, its right at the right.
		l, r := at(24, 24), at(40, 24)
		if l[0] < 40 || int(l[0]) < 2*int(l[2]) || r[2] < 40 || int(r[2]) < 2*int(r[0]) {
			t.Errorf("half resolution %v: beam %v on the left, %v on the right", half, l, r)
		}
	}
}

// A new device gets the pictures as they were when the old one was lost.
func TestPictureRecovery(t *testing.T) {
	dev := null.New(null.Config{})
	rp := NewPlugin(Config{Logger: quietLogger(), ProbeSize: 16, NoBackgroundPrewarm: true,
		LightImages: []*LightImage{{Size: 16, Frames: [][]float32{flat(16, 1, 1, 1), flat(16, 1, 1, 1)}}}})
	app := core.NewApp(&devicePlugin{dev: dev}, rp)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	first := rp.Renderer()
	if err := first.UpdateLightImage(1, 1, flat(16, 0, 0, .5)); err != nil {
		t.Fatal(err)
	}
	if err := first.ShowLightImage(1, 1); err != nil {
		t.Fatal(err)
	}
	rp.DeviceLost()
	if err := app.Frame(time.Second / 60); err != nil {
		t.Fatal(err)
	}
	r := rp.Renderer()
	if m := r.shared.images.sets[0].mean(); r == first || m != (mgl32.Vec3{0, 0, .5}) {
		t.Errorf("after a lost device the picture's mean is %v", m)
	}
}
