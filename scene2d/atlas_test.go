package scene2d

import (
	"image"
	"image/color"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// atlasTexture is a 2 by 2 atlas of 2 by 2 texel frames: red, green, blue
// and white, as the 3D renderer's tests use.
func atlasTexture() *gfx.TextureData {
	cells := [4][4]byte{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 255, 255}}
	px := make([]byte, 0, 4*4*4)
	for y := range 4 {
		for x := range 4 {
			px = append(px, cells[y/2*2+x/2][:]...)
		}
	}
	return &gfx.TextureData{Label: "atlas", Width: 4, Height: 4, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{px}}
}

// mipTexture is 4 by 4 texels of red, its next level green and its last
// blue.
func mipTexture() *gfx.TextureData {
	level := func(n int, c [4]byte) []byte {
		b := make([]byte, 0, n*n*4)
		for range n * n {
			b = append(b, c[:]...)
		}
		return b
	}
	return &gfx.TextureData{Label: "mips", Width: 4, Height: 4, Format: gfx.FormatRGBA8Unorm,
		Mips: [][]byte{level(4, [4]byte{255, 0, 0, 255}), level(2, [4]byte{0, 255, 0, 255}), level(1, [4]byte{0, 0, 255, 255})}}
}

// dominant names the strongest channel of a pixel: r, g or b, w when all
// three are bright and close, y for red and green, 0 for dark.
func dominant(c color.NRGBA) byte {
	lo, hi := min(c.R, c.G, c.B), max(c.R, c.G, c.B)
	switch {
	case hi < 60:
		return '0'
	case int(lo)*10 > int(hi)*7:
		return 'w'
	case c.B < hi/3 && int(min(c.R, c.G))*10 > int(hi)*6:
		return 'y'
	case hi == c.R:
		return 'r'
	case hi == c.G:
		return 'g'
	}
	return 'b'
}

// A textured look shows its atlas's frames in 2D as in 3D: by age over the
// life, by seconds at a rate, looped or held, by seed and cross-faded; its
// mip level follows the particle's size on screen; and a destroyed texture
// draws as none.
func TestParticleAtlas(t *testing.T) {
	r := newRenderer(t)
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	atlas, err := r.UploadTexture(atlasTexture())
	if err != nil {
		t.Fatal(err)
	}
	mips, err := r.UploadTexture(mipTexture())
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 32, 32
	s := Scene{Width: w, Height: h, Camera: Camera{Scale: 1}}
	fx := gfx.FramePacket{Billboards: []gfx.Billboard{{HalfSize: mgl32.Vec2{12, 12}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: 1}}}
	var frame uint64
	draw := func(look gfx.ParticleLook) color.NRGBA {
		t.Helper()
		fx.Looks = []gfx.ParticleLook{look}
		p.Show(&s, nil, Effects{Packet: &fx, X: 16.5, Y: 16.5, Unit: 1})
		frame++
		if err := r.Render(&gfx.FramePacket{Frame: frame, Views: []gfx.View{{Width: w, Height: h,
			View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1)}}}); err != nil {
			t.Fatal(err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err := r.ReadView(0, img.Pix); err != nil {
			t.Fatal(err)
		}
		return img.NRGBAAt(16, 16)
	}
	q := &fx.Billboards[0]
	for _, c := range []struct {
		name               string
		book               gfx.Flipbook
		age, seconds, seed float32
		want               byte
	}{
		{"first frame", gfx.Flipbook{}, 0, 0, 0, 'r'},
		{"over the life", gfx.Flipbook{}, .3, 0, 0, 'g'},
		{"over the life, last", gfx.Flipbook{}, .99, 0, 0, 'w'},
		{"two frames over the life", gfx.Flipbook{Frames: 2}, .99, 0, 0, 'g'},
		{"by rate", gfx.Flipbook{Rate: 2}, 0, 1.1, 0, 'b'},
		{"by rate, held", gfx.Flipbook{Rate: 2}, 0, 2.6, 0, 'w'},
		{"by rate, looped", gfx.Flipbook{Rate: 2, Loop: true}, 0, 2.6, 0, 'g'},
		{"random start", gfx.Flipbook{Random: true}, 0, 0, .55, 'b'},
		{"blended halfway", gfx.Flipbook{Rate: 1, Blend: true}, 0, .5, 0, 'y'},
	} {
		q.Age, q.Seconds, q.Seed = c.age, c.seconds, c.seed
		if got := draw(gfx.ParticleLook{Texture: atlas, Atlas: [2]uint16{2, 2}, Flipbook: c.book}); dominant(got) != c.want {
			t.Errorf("%s: %v is %c, want %c", c.name, got, dominant(got), c.want)
		}
	}
	// 4 texels over 24 pixels show the first level, over 2 pixels the
	// second, over 1 the last.
	q.Age, q.Seconds, q.Seed = 0, 0, 0
	for _, c := range []struct {
		half float32
		want byte
	}{{12, 'r'}, {1, 'g'}, {.5, 'b'}} {
		q.HalfSize = mgl32.Vec2{c.half, c.half}
		if got := draw(gfx.ParticleLook{Texture: mips}); dominant(got) != c.want {
			t.Errorf("%g pixels across: %v is %c, want %c", 2*c.half, got, dominant(got), c.want)
		}
	}
	q.HalfSize = mgl32.Vec2{12, 12}
	// Showing textured particles again allocates nothing.
	fx.Looks = []gfx.ParticleLook{{Texture: atlas, Atlas: [2]uint16{2, 2}}, {Texture: mips}}
	fx.Billboards = append(fx.Billboards, gfx.Billboard{HalfSize: mgl32.Vec2{2, 2}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: 2})
	effects := []Effects{{Packet: &fx, X: 16.5, Y: 16.5, Unit: 1}}
	p.Show(&s, nil, effects...)
	if a := testing.AllocsPerRun(20, func() { p.Show(&s, nil, effects...) }); a != 0 {
		t.Errorf("Show: %v allocations", a)
	}
	fx.Billboards = fx.Billboards[:1]
	if err := r.DestroyTexture(atlas); err != nil {
		t.Fatal(err)
	}
	if got := draw(gfx.ParticleLook{Texture: atlas, Atlas: [2]uint16{2, 2}, Flipbook: gfx.Flipbook{Rate: 2}}); dominant(got) != 'w' {
		t.Errorf("without its texture: %v", got)
	}
	if e := p.textures[atlas]; len(p.textures) != 1 || e.group != 0 {
		t.Errorf("texture groups kept: %+v, want the destroyed one's empty entry", p.textures)
	}
	p.Set(nil)
	if len(p.textures) != 0 {
		t.Errorf("%d texture groups kept after Set", len(p.textures))
	}
}

func TestSpriteSheetAndPose(t *testing.T) {
	r := newRenderer(t)
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	id, err := r.UploadTexture(atlasTexture())
	if err != nil {
		t.Fatal(err)
	}
	s := Scene{Camera: Camera{Scale: 1}, Sprites: []Sprite{{Rect: Rect{0, 0, 24, 24}, Art: Art{Texture: id, Columns: 2, Rows: 2}, Parallax: .5}}, Scroll: [2]float32{8, 0}}
	if err := s.Pose([]Bone{{Parent: -1, Sprite: -1, Angle: 1.5707963}, {Parent: 0, Sprite: 0, Pivot: mgl32.Vec2{12, 12}, Offset: mgl32.Vec2{4, 0}}}, mgl32.Vec2{20, 12}); err != nil {
		t.Fatal(err)
	}
	if s.Hit(16, 16) != 0 {
		t.Fatal("pose missed centre")
	}
	for i, want := range []byte("rgbwr") {
		s.Sprites[0].Art.Animate(float64(i)/2, 2, 4, true)
		p.Show(&s, nil)
		if err := r.Render(&gfx.FramePacket{Frame: uint64(i + 1), Views: []gfx.View{{Width: 32, Height: 32, View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1)}}}); err != nil {
			t.Fatal(err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
		if err := r.ReadView(0, img.Pix); err != nil {
			t.Fatal(err)
		}
		if got := dominant(img.NRGBAAt(16, 16)); got != want {
			t.Fatalf("frame %d got %c want %c", i, got, want)
		}
	}
}
