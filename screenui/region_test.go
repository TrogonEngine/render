package screenui

import (
	"bytes"
	"errors"
	"image"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

type uploadRenderer struct {
	gfx.Renderer
	d gfx.Device
}

func (r uploadRenderer) Device() gfx.Device { return r.d }
func (r uploadRenderer) Defer(gfx.Resource) {}

type wholeDevice struct {
	gfx.Device
	full, created int
	bytes         int
	data          []byte
}

func (d *wholeDevice) CreateTexture(*gfx.TextureDesc) (gfx.TextureID, error) {
	d.created++
	return gfx.TextureID(d.created), nil
}
func (d *wholeDevice) WriteTexture(_ gfx.TextureID, _, _ uint32, data []byte) error {
	d.full++
	d.data = append(d.data[:0], data...)
	d.bytes = len(data)
	return nil
}

type partialDevice struct {
	wholeDevice
	patch image.Rectangle
	fail  bool
}

func (d *partialDevice) WriteTextureRegion(_ gfx.TextureID, x, y, w, h uint32, data []byte) error {
	if d.fail {
		return errors.New("upload failed")
	}
	d.patch = image.Rect(int(x), int(y), int(x+w), int(y+h))
	d.data = append(d.data[:0], data...)
	d.bytes = len(data)
	return nil
}

func TestDirtyLayer(t *testing.T) {
	d := &partialDevice{}
	p := Pass{r: uploadRenderer{d: d}}
	img := image.NewRGBA(image.Rect(-3, 7, 10, 16))
	l := Layer{Image: img, Dirty: image.Rect(-2, 8, 1, 10)}
	show := func(full, created int) {
		t.Helper()
		if err := p.Show([]Layer{l}); err != nil {
			t.Fatal(err)
		}
		if d.full != full || d.created != created {
			t.Fatalf("full uploads=%d textures=%d, want %d and %d", d.full, d.created, full, created)
		}
	}
	show(1, 1)
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	show(1, 1)
	want := append([]byte(nil), img.Pix[56:68]...)
	want = append(want, img.Pix[108:120]...)
	if d.patch != image.Rect(1, 1, 4, 3) || !bytes.Equal(d.data, want) {
		t.Fatal(d.patch, d.data)
	}
	// Reusing the packing scratch must not retain old rows or padding.
	l.Changed = true
	l.Dirty = image.Rect(8, 14, 10, 16)
	show(1, 1)
	if d.patch != image.Rect(11, 7, 13, 9) || len(d.data) != 16 || !bytes.Equal(d.data[8:], img.Pix[len(img.Pix)-8:]) {
		t.Fatal(d.patch, d.data)
	}
	l.Dirty = image.Rect(-3, 8, 10, 10)
	show(1, 1)
	if !bytes.Equal(d.data, img.Pix[52:156]) {
		t.Fatal("full rows")
	}
	l.Dirty = image.Rectangle{}
	show(2, 1)
	l.Changed = false
	show(2, 1)
	// Reusing an image header for other pixels requires a full refresh.
	l.Dirty = image.Rect(0, 8, 1, 9)
	img.Pix = make([]byte, len(img.Pix))
	show(3, 1)
	l.Image = image.NewRGBA(img.Rect)
	show(4, 1)
	*l.Image = *image.NewRGBA(image.Rect(-3, 7, 11, 16))
	show(5, 2)
	l.Image = nil
	l.Dirty = image.Rectangle{}
	show(5, 2)
	l.Image = img
	l.Dirty = image.Rect(0, 8, 1, 9)
	show(6, 3)
}

func TestDirtyLayerRecovery(t *testing.T) {
	d := &partialDevice{}
	p := Pass{r: uploadRenderer{d: d}}
	layers := []Layer{{Image: image.NewRGBA(image.Rect(0, 0, 8, 8))}}
	if err := p.Show(layers); err != nil {
		t.Fatal(err)
	}
	layers[0].Dirty = image.Rect(6, 6, 9, 8)
	if p.Show(layers) == nil {
		t.Fatal("accepted update outside image")
	}
	layers[0].Dirty = image.Rect(1, 1, 2, 2)
	if err := p.Show(layers); err != nil || d.full != 2 {
		t.Fatal("validation retry", err, d.full)
	}
	d.fail = true
	if p.Show(layers) == nil {
		t.Fatal("ignored upload failure")
	}
	layers[0].Dirty = image.Rectangle{}
	if err := p.Show(layers); err != nil || d.full != 3 {
		t.Fatal("write retry", err, d.full)
	}
	// A backend without region writes still refreshes the whole picture.
	p.r = uploadRenderer{d: &d.wholeDevice}
	layers[0].Dirty = image.Rect(1, 2, 4, 6)
	if err := p.Show(layers); err != nil || d.full != 4 || d.bytes != 8*8*4 {
		t.Fatal("fallback", err, d.full, d.bytes)
	}
}

// Measures CPU packing and a synchronous copy into mock device storage.
func BenchmarkDirtyLayer4K(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 3840, 2160))
	for _, tc := range []struct {
		name  string
		dirty image.Rectangle
	}{
		{"full", image.Rectangle{}},
		{"label", image.Rect(200, 100, 360, 132)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			d := &partialDevice{}
			p := Pass{r: uploadRenderer{d: d}}
			layers := []Layer{{Image: img, Dirty: tc.dirty, Changed: true}}
			for range 2 {
				if err := p.Show(layers); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := p.Show(layers); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(d.bytes), "upload-B/op")
		})
	}
}
