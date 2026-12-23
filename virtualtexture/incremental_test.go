package virtualtexture

import (
	"bytes"
	"errors"
	"image"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

type tileDevice struct {
	gfx.Device
	regions, tables int
	fail            bool
	t               *testing.T
}

func (d *tileDevice) WriteTextureRegion(id gfx.TextureID, x, y, w, h uint32, pixels []byte) error {
	if id == 2 {
		if x != 0 || y != 0 || w != 1 || h != 1 || !bytes.Equal(pixels, []byte{1, 0, 0, 255}) {
			d.t.Fatal("unexpected page table region", x, y, w, h, pixels)
		}
		d.tables++
		return nil
	}
	d.regions++
	if w != 130 || h != 130 || x != 130 || y != 0 || len(pixels) != 67600 {
		d.t.Fatalf("unexpected tile at %d %d, %dx%d, %d bytes", x, y, w, h, len(pixels))
	}
	if id == 3 {
		if d.fail {
			return errors.New("detail upload failed")
		}
		if !bytes.Equal(pixels, bytes.Repeat([]byte{47, 61, 83, 91}, 130*130)) {
			d.t.Fatal("incorrect detail including border")
		}
	} else if id != 1 {
		d.t.Fatalf("unexpected texture %d", id)
	}
	return nil
}
func (d *tileDevice) WriteTexture(id gfx.TextureID, mip, layer uint32, data []byte) error {
	d.t.Fatal("unexpected full upload", id, len(data))
	return nil
}

type tileRenderer struct {
	gfx.Renderer
	dev gfx.Device
}

func (r *tileRenderer) Device() gfx.Device { return r.dev }

func TestIncrementalMaterialRetry(t *testing.T) {
	tex := func(pixel []byte) *gfx.TextureData {
		return &gfx.TextureData{Width: 512, Height: 512, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{bytes.Repeat(pixel, 512*512)}}
	}
	base := tex([]byte{1, 2, 3, 255})
	base.Format = gfx.FormatRGBA8UnormSRGB
	c, err := FromMaterial(base, tex([]byte{47, 61, 200, 255}), tex([]byte{99, 83, 91, 255}), 128, 9, true)
	if err != nil {
		t.Fatal(err)
	}
	d := &tileDevice{t: t, fail: true}
	b := Binding{cache: c, renderer: &tileRenderer{dev: d}, atlas: 1, table: 2, detail: 3, revision: c.revision, atlasRevision: c.atlasRevision}
	other := b
	if _, err = c.Update(image.Rect(1, 1, 33, 33), 0, 1); err != nil {
		t.Fatal(err)
	}
	if err = b.Sync(); err == nil || d.tables != 0 {
		t.Fatal("published before detail")
	}
	d.fail = false
	for _, binding := range []*Binding{&b, &b, &other} {
		if err = binding.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	if d.tables != 2 || d.regions != 6 {
		t.Fatal("unexpected updates", d.tables, d.regions)
	}
}
