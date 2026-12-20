package wgpu

import (
	"bytes"
	"os"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestWriteTextureRegion(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	d, err := Open(Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "partial", Width: patW, Height: patH, Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureCopySrc | gfx.TextureCopyDst | gfx.TextureSampled})
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte{1, 2, 3, 4}, patW*patH)
	check := func() {
		t.Helper()
		got := make([]byte, len(want))
		if err := gfx.ReadPixels(d, tex, gfx.FormatRGBA8Unorm, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("region changed neighboring pixels or shifted rows: got %v, want %v", got, want)
		}
	}
	if err := d.WriteTexture(tex, 0, 0, want); err != nil {
		t.Fatal(err)
	}
	check()
	for _, r := range [][4]uint32{{2, 1, 3, 2}, {9, 6, 4, 3}, {12, 8, 1, 1}} {
		x, y, w, h := r[0], r[1], r[2], r[3]
		data := make([]byte, w*h*4)
		for i := range data {
			data[i] = byte(i + 10)
		}
		if err := d.WriteTextureRegion(tex, x, y, w, h, data); err != nil {
			t.Fatal(err)
		}
		for row := range h {
			copy(want[((y+row)*patW+x)*4:], data[row*w*4:(row+1)*w*4])
		}
		clear(data)
		check()
	}
	for _, r := range [][4]uint32{{0, 0, 0, 1}, {patW, 0, 1, 1}, {0, patH, 1, 1}, {^uint32(0), 3, 1, 1}, {2, 3, 2, 1}} {
		if err := d.WriteTextureRegion(tex, r[0], r[1], r[2], r[3], make([]byte, 4)); err == nil {
			t.Fatal("accepted invalid update", r)
		}
	}
	if err := d.Release(tex.Resource()); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteTextureRegion(tex, 0, 0, 1, 1, make([]byte, 4)); err == nil {
		t.Fatal("accepted stale texture")
	}
}
