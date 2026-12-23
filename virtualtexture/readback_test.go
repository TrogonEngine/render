package virtualtexture

import (
	"bytes"
	"image"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene/testdevice"
)

// Exercise the real copy path, including tightly packed multi-row table
// edits. The initial textures allow readback for byte-for-byte comparisons.
func TestSparseTextureReadback(t *testing.T) {
	d, err := testdevice.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	caps := d.Caps()
	t.Log(caps.String())
	source := func(format gfx.TextureFormat, seed int) *gfx.TextureData {
		tex := texture("map", 128, format)
		for i := range tex.Mips[0] {
			tex.Mips[0][i] = byte(seed + i*13 + i/512*7)
		}
		return &tex
	}
	c, err := FromMaterial(source(gfx.FormatRGBA8UnormSRGB, 0), source(gfx.FormatRGBA8Unorm, 17), source(gfx.FormatRGBA8Unorm, 41), 8, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	create := func(src gfx.TextureData) gfx.TextureID {
		id, err := d.CreateTexture(&gfx.TextureDesc{Label: src.Label, Width: src.Width, Height: src.Height, Format: src.Format, Usage: gfx.TextureCopyDst | gfx.TextureCopySrc | gfx.TextureSampled})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := d.Release(id.Resource()); err != nil {
				t.Error(err)
			}
		})
		if err := d.WriteTexture(id, 0, 0, src.Mips[0]); err != nil {
			t.Fatal(err)
		}
		return id
	}
	b := Binding{cache: c, renderer: &tileRenderer{dev: d}, atlas: create(c.atlas), table: create(c.table), detail: create(c.detail), revision: c.revision, atlasRevision: c.atlasRevision}
	read := func(step int, id gfx.TextureID, src gfx.TextureData) {
		got := make([]byte, len(src.Mips[0]))
		if err := gfx.ReadPixels(d, id, src.Format, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, src.Mips[0]) {
			t.Fatalf("step %d: stale %s", step, src.Label)
		}
	}
	for i := range 20 {
		x, y := 8*(i%12), 8*((i*3)%12)
		rects := []image.Rectangle{image.Rect(x, y, x+16, y+16), image.Rect(120, 120, 128, 128)}
		if i%5 == 3 {
			rects = []image.Rectangle{image.Rect(0, 0, 128, 128)}
		}
		stats, err := c.UpdateRegions(rects, 0, 4)
		if err != nil || stats.Loaded > 4 || stats.Resident > 9 {
			t.Fatal(stats, err)
		}
		if i%5 == 1 {
			continue
		} // a binding may skip a publication
		if err = b.Sync(); err != nil {
			t.Fatal(err)
		}
		read(i, b.atlas, c.atlas)
		read(i, b.detail, c.detail)
		read(i, b.table, c.table)
	}
}
