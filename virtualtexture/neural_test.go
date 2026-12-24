package virtualtexture

import (
	"bytes"
	"image"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
)

func TestNeuralTexturePages(t *testing.T) {
	tex := &gfx.TextureData{Width: 48, Height: 48, Format: gfx.FormatRGBA8UnormSRGB}
	for _, n := range []int{48, 24} {
		b := make([]byte, n*n*4)
		for i := range n * n {
			copy(b[4*i:], []byte{byte(i % n * 5), byte(i / n * 5), byte(n), 255})
		}
		tex.Mips = append(tex.Mips, b)
	}
	data, err := neuraltexture.Compress(tex)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := neuraltexture.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, repeat := range []bool{false, true} {
		c, err := FromNeuralTexture(data, 6, 2, repeat)
		if err != nil {
			t.Fatal(err)
		}
		full, err := fromTexture(ref, 6, 2, repeat)
		if err != nil {
			t.Fatal(err)
		}
		a, b := image.NewNRGBA(c.scratch.Rect), image.NewNRGBA(c.scratch.Rect)
		for _, page := range []Page{{0, 0, 0}, {7, 3, 0}, {1, 3, 1}, {1, 1, 2}, {0, 0, 3}} {
			if err := c.cfg.Read(page, a); err != nil {
				t.Fatal(err)
			}
			if err := full.cfg.Read(page, b); err != nil || !bytes.Equal(a.Pix, b.Pix) {
				t.Fatal(page, repeat, err)
			}
		}
	}
	if _, err := FromNeuralTexture(data[:len(data)-1], 6, 2, false); err == nil {
		t.Fatal("accepted truncated block")
	}
}
