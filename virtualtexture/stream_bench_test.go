package virtualtexture

import (
	"image"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// Count the payload submitted through the device API, excluding driver
// overhead, initial allocation and the pinned root.
type countingDevice struct {
	gfx.Device
	tableBytes int64
}

func (d *countingDevice) WriteTexture(id gfx.TextureID, _, _ uint32, data []byte) error {
	if id == 2 {
		d.tableBytes += int64(len(data))
	}
	return nil
}

func (d *countingDevice) WriteTextureRegion(id gfx.TextureID, _, _, _, _ uint32, data []byte) error {
	return d.WriteTexture(id, 0, 0, data)
}

type countingRenderer struct {
	gfx.Renderer
	d *countingDevice
}

func (r *countingRenderer) Device() gfx.Device { return r.d }

func BenchmarkMovingTile(b *testing.B) {
	const grid = 4096
	c, err := New(Config{Tile: 128, Pages: grid, Side: 4, Read: func(Page, *image.NRGBA) error { return nil }})
	if err != nil {
		b.Fatal(err)
	}
	d := &countingDevice{}
	binding := Binding{cache: c, renderer: &countingRenderer{d: d}, atlas: 1, table: 2, revision: c.revision, atlasRevision: c.atlasRevision}
	for i := range 15 {
		if _, err := c.Update(image.Rect(i*128, 0, i*128+1, 1), 0, 1); err != nil {
			b.Fatal(err)
		}
	}
	if err := binding.Sync(); err != nil {
		b.Fatal(err)
	}
	d.tableBytes = 0
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		x := ((15 + i) % grid) * 128
		if _, err := c.Update(image.Rect(x, 0, x+1, 1), 0, 1); err != nil {
			b.Fatal(err)
		}
		if err := binding.Sync(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(d.tableBytes)/float64(b.N), "table-bytes/op")
}
