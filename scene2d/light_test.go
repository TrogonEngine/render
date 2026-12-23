package scene2d

import (
	"image"
	"image/color"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Sprites and particles merge by layer, and particles of one look share a
// draw.
func TestOrder(t *testing.T) {
	p := Pass{shaders: map[gfx.ParticleShader]shader{gfx.ParticleShaderOf("a"): {"prog/a", true}, gfx.ParticleShaderOf("broken"): {"prog/broken", false}}}
	s := Scene{Camera: Camera{Scale: 1}, Sprites: []Sprite{
		{Rect: Rect{0, 0, 1, 1}, Layer: 2}, {Rect: Rect{0, 0, 1, 1}}, {Rect: Rect{0, 0, 1, 1}, Layer: 1},
	}}
	fx := gfx.FramePacket{Looks: []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("a")}, {Shader: gfx.ParticleShaderOf("broken"), Light: 1}}, Billboards: []gfx.Billboard{
		{Look: 2}, {Look: 1, Emitter: 1}, {Look: 1, Emitter: 1, Position: mgl32.Vec3{0, 0, -1}}, {Layer: -1},
	}}
	p.Show(&s, nil, Effects{Packet: &fx, Layer: 1}, Effects{Packet: &fx, Layer: 5})
	a, disc, lit := look{shader: "prog/a"}, look{shader: particlePrefix}, look{shader: particlePrefix, lit: true}
	want := []run{
		{first: 0, count: 2}, {particles: true, look: disc, first: 0, count: 1}, {particles: true, look: lit, first: 1, count: 1}, {particles: true, look: a, first: 2, count: 2},
		{first: 2, count: 1}, {particles: true, look: disc, first: 4, count: 1}, {particles: true, look: lit, first: 5, count: 1}, {particles: true, look: a, first: 6, count: 2},
	}
	if len(p.runs) != len(want) {
		t.Fatalf("%+v", p.runs)
	}
	for i := range want {
		if p.runs[i] != want[i] {
			t.Errorf("run %d: %+v, want %+v", i, p.runs[i], want[i])
		}
	}
	if p.particles[2].z != -1 {
		t.Error("the nearer particle is drawn first")
	}
	p.Set(nil)
	if len(p.runs) != 0 || p.light != [lightSize]byte{} {
		t.Error("Set left the last scene behind")
	}
}

// Light in the 2D scene: falls off, casts shadows, catches bevels, carries
// over from an effect, and leaves unlit sprites exact.
func TestLight(t *testing.T) {
	r := newRenderer(t)
	caps := r.Caps()
	t.Log(caps.String())
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	const w, h = 64, 32
	s := Scene{Width: w, Height: h, Camera: Camera{Scale: 1}, Sprites: []Sprite{
		{Rect: Rect{0, 0, w, h}, Layer: -1, Color: color.NRGBA{200, 200, 200, 255}, Light: 1},
		{Rect: Rect{20, 8, 4, 16}, Color: color.NRGBA{200, 100, 100, 255}, Light: 1, Height: 6, Bevel: 2},
		{Rect: Rect{0, 0, 4, 4}, Color: color.NRGBA{12, 34, 56, 255}},
	}}
	var frame uint64
	draw := func(l *Lighting, fx ...Effects) *image.NRGBA {
		t.Helper()
		p.Show(&s, l, fx...)
		frame++
		if err := r.Render(&gfx.FramePacket{Frame: frame, Views: []gfx.View{{Width: w, Height: h,
			View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 2, .1)}}}); err != nil {
			t.Fatal(err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err := r.ReadView(0, img.Pix); err != nil {
			t.Fatal(err)
		}
		if got := img.NRGBAAt(1, 1); got != (color.NRGBA{12, 34, 56, 255}) {
			t.Errorf("the unlit sprite is %v", got)
		}
		return img
	}
	if got := draw(nil).NRGBAAt(40, 16); got != (color.NRGBA{A: 255}) {
		t.Errorf("dark: %v", got)
	}
	// Full ambient light shows the sprite's own colour.
	if got := draw(&Lighting{Ambient: mgl32.Vec3{1, 1, 1}}).NRGBAAt(40, 16); got.R < 198 || got.R > 202 {
		t.Errorf("ambient: %v", got)
	}
	// A light to the left of the post: near is brighter than far, the far
	// side of the post lies in its shadow, and only its left edge is bright.
	lamp := &Lighting{Unit: 8, Lights: []gfx.Light{{Position: mgl32.Vec3{10, 16, 5}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 1.2, Range: 20}}}
	img := draw(lamp)
	near, far, shadow := img.NRGBAAt(12, 16).R, img.NRGBAAt(10, 30).R, img.NRGBAAt(28, 16).R
	if near < far+30 || far < shadow+20 || shadow != 0 {
		t.Errorf("near %d, far %d, shadow %d", near, far, shadow)
	}
	if l, rr := img.NRGBAAt(20, 16).R, img.NRGBAAt(23, 16).R; l < rr+20 {
		t.Errorf("bevel: left %d, right %d", l, rr)
	}
	// The four-pixel post still blocks a long ray towards the sun.
	sun := draw(&Lighting{Sun: gfx.DirectionalLight{
		Direction: mgl32.Vec3{2, 0, -1}, Color: mgl32.Vec3{1, 1, 1},
	}})
	if lit, shaded := sun.NRGBAAt(12, 16).R, sun.NRGBAAt(28, 16).R; lit == 0 || shaded != 0 {
		t.Errorf("sun: lit %d, shadow %d", lit, shaded)
	}
	// The same light from an effect, whose Y points up, in metres.
	fx := gfx.FramePacket{Lights: []gfx.Light{{Position: mgl32.Vec3{0, 1, .125}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 1.2, Range: 20}}}
	same := draw(&Lighting{Unit: 8}, Effects{Packet: &fx, X: 10, Y: 24})
	for _, at := range []image.Point{{12, 16}, {10, 30}, {28, 16}} {
		if a, b := int(img.NRGBAAt(at.X, at.Y).R), int(same.NRGBAAt(at.X, at.Y).R); a-b > 2 || b-a > 2 {
			t.Errorf("at %v: %d from a light, %d from an effect", at, a, b)
		}
	}
	lamp.Occluders = []Polygon{{Points: []mgl32.Vec2{{8, 11}, {12, 11}, {10, 12}}, Height: 6}}
	if got := draw(lamp).NRGBAAt(10, 7).R; got != 0 || img.NRGBAAt(10, 7).R == 0 {
		t.Fatalf("polygon cast %d, original %d", got, img.NRGBAAt(10, 7).R)
	}
	// Only the last light, last post and final polygon affect these pixels.
	large := *lamp
	sprites := s.Sprites
	for range 22 {
		large.Lights = append([]gfx.Light{{Range: 20, Intensity: 1}}, large.Lights...)
		large.Occluders = append([]Polygon{{Height: 1, Points: []mgl32.Vec2{{61, 29}, {62, 29}, {62, 30}}}}, large.Occluders...)
		s.Sprites = append([]Sprite{{Rect: Rect{55, 27, 2, 2}, Layer: -1, Color: color.NRGBA{A: 255}, Height: 1}}, s.Sprites...)
	}
	many := draw(&large)
	if many.NRGBAAt(12, 16).R != near || many.NRGBAAt(28, 16).R != 0 || many.NRGBAAt(10, 7).R != 0 {
		t.Fatal("truncated late light, box or polygon")
	}
	s.Sprites = sprites
	lamp.Occluders = nil
	normal, err := r.UploadTexture(&gfx.TextureData{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{255, 128, 128, 255}}})
	if err != nil {
		t.Fatal(err)
	}
	s.Sprites[0].Art.Normal = normal
	if got := draw(lamp).NRGBAAt(14, 16).R; got > 5 {
		t.Errorf("normal facing away %d", got)
	}
	s.Sprites[0].Art.Normal = 0
	// A lit particle takes the light on the side that faces it; y is up in
	// its shader; additive ones never darken.
	if err := p.AddParticleShader("half", "fn surface(p: Particle) -> Surface {\n    return painted(vec4<f32>(p.color.rgb, step(0.0, p.uv.y)));\n}"); err != nil {
		t.Fatal(err)
	}
	if p.AddParticleShader("half", "fn surface(") == nil || p.AddParticleShader("", disc) == nil {
		t.Error("a wrong shader was accepted")
	}
	ball := gfx.FramePacket{Looks: []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("half"), Light: 1, Round: 1}}, Billboards: []gfx.Billboard{
		{Position: mgl32.Vec3{0, 0, 0}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: 1}}}
	s.Sprites = s.Sprites[2:]
	lamp.Lights[0].Position = mgl32.Vec3{20, 14, 2}
	img = draw(lamp, Effects{Packet: &ball, X: 40, Y: 16, Layer: 9})
	if l, rr, below := img.NRGBAAt(35, 14).R, img.NRGBAAt(45, 14).R, img.NRGBAAt(35, 18).R; l < rr+40 || below != 0 {
		t.Errorf("ball: left %d, right %d, below %d", l, rr, below)
	}
}
