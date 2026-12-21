package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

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

// A textured particle's mip level follows its size on screen, as a GPU's
// slopes would pick it, without the fragment shader taking any: 4 texels
// over 24 pixels show the first level, over 2 the second, over 1 the last.
func TestParticleTextureLevel(t *testing.T) {
	r := effectsRenderer(t)
	tex, err := r.UploadTexture(mipTexture())
	if err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	v := &p.Views[0]
	v.Width, v.Height = 32, 32
	v.View, v.Proj = mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 1, .1)
	p.Environment = gfx.Environment{NoBloom: true}
	p.Sun = gfx.DirectionalLight{}
	p.Looks = []gfx.ParticleLook{{Texture: tex}}
	// Pixels per metre 2 m away; the centre of pixel 16, 16.
	ppm := v.Proj[0] * 16 / 2
	at := mgl32.Vec3{.5 / ppm, -.5 / ppm, -2}
	for _, c := range []struct {
		pixels float32 // half the side
		want   byte
	}{{12, 'r'}, {1, 'g'}, {.5, 'b'}} {
		s := c.pixels / ppm
		p.Billboards = []gfx.Billboard{{Position: at, HalfSize: mgl32.Vec2{s, s}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: 1}}
		if got := softwareView(t, r, p)(16, 16); dominant(got) != c.want {
			t.Errorf("%g pixels across: %v is %c, want %c", 2*c.pixels, got, dominant(got), c.want)
		}
	}
}
