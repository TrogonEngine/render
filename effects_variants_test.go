package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// The benchmarks' variants: the plain frame of before, then the same frame
// with its looks textured, animated and soft, with its lights made
// rectangles and discs, and those casting shadows.
var effectsVariants = []string{"plain", "textured-soft", "area", "area-shadows"}

// effectsTexture is the atlas of the textured variant, per renderer.
var effectsTexture = map[*Renderer]gfx.TextureID{}

func prepareEffectsVariant(b testing.TB, r *Renderer, variant string) {
	if variant != "textured-soft" {
		return
	}
	id, err := r.UploadTexture(atlasTexture())
	if err != nil {
		b.Fatal(err)
	}
	effectsTexture[r] = id
}

func applyEffectsVariant(p *gfx.FramePacket, variant string) {
	switch variant {
	case "textured-soft":
		var tex gfx.TextureID
		for _, id := range effectsTexture {
			tex = id // one renderer at a time
		}
		for i := range p.Looks {
			p.Looks[i].Texture = tex
			p.Looks[i].Atlas = [2]uint16{2, 2}
			p.Looks[i].Flipbook = gfx.Flipbook{Blend: true}
			p.Looks[i].Soft = .5
		}
	case "light-extras":
		p.Elapsed = 1. / 60
		for i := range p.Lights {
			l := &p.Lights[i]
			l.Channels = uint8(i%3) << 1
			if i%2 == 0 {
				l.Type, l.Width, l.Height = gfx.LightTube, .8, .1
			} else {
				l.Image = 1
			}
		}
	case "area", "area-shadows":
		for i := range p.Lights {
			l := &p.Lights[i]
			l.Type, l.Width, l.Height, l.TwoSided = gfx.LightRect+gfx.LightType(i%2), .8, .4, i%4 == 0
			l.Up = mgl32.Vec3{0, 0, 1}
			l.Shadows = variant == "area-shadows"
		}
	}
}

// atlasTexture is a 2 by 2 atlas of 2 by 2 texel frames: red, green, blue
// and white.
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
