package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"io"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestHDR10PNG(t *testing.T) {
	src := pqImage{bounds: image.Rect(0, 0, 1024, 2), pixels: make([]byte, 1024*2*4)}
	for i := range 2048 {
		code := uint32(i % 1024)
		binary.LittleEndian.PutUint32(src.pixels[4*i:], code|(1023-code)<<10|uint32(i/2)<<20|3<<30)
	}
	var buf bytes.Buffer
	if err := src.encode(&buf); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if len(b) < 64 || b[24] != 16 || b[25] != 2 || !bytes.Equal(b[37:45], []byte("cICP\x09\x10\x00\x01")) || !bytes.Equal(b[53:60], []byte("sBIT\x0a\x0a\x0a")) {
		t.Fatal("expected 16-bit RGB with full-range PQ and ten significant bits")
	}
	img, err := png.Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2048 {
		r, g, b, a := img.At(i%1024, i/1024).RGBA()
		if r>>6 != uint32(i%1024) || g>>6 != uint32(1023-i%1024) || b>>6 != uint32(i/2) || a != 65535 {
			t.Fatalf("pixel %d lost a PQ code", i)
		}
	}
	// Passing all bytes at once and passing one at a time must produce
	// identical output, including the order and CRC of both chunks.
	var a, b2 bytes.Buffer
	one, many := pqWriter{&a, 33}, pqWriter{&b2, 33}
	if _, err := one.Write(src.pixels); err != nil {
		t.Fatal(err)
	}
	for i := range src.pixels {
		if _, err := many.Write(src.pixels[i : i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(a.Bytes(), b2.Bytes()) {
		t.Fatal("fragmented PNG metadata")
	}
}

func TestHDR10PNGView(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.WriteHDR10PNG(-1, io.Discard); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteHDR10PNG(0, io.Discard); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal("accepted SDR capture", err)
	}
}

// Check the PNG against the original attachment, before conversion to
// display-linear RGB or SDR clipping.
func checkHDR10Capture(t *testing.T, r *Renderer) {
	t.Helper()
	v := &r.views[0]
	raw := make([]byte, int(v.nativeW)*int(v.nativeH)*4)
	if err := r.dev.ReadTextureRegion(v.out, v.nativeW, v.nativeH, raw); err != nil {
		t.Fatal(err)
	}
	var capture bytes.Buffer
	if err := r.WriteHDR10PNG(0, &capture); err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(&capture)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, int(v.nativeW), int(v.nativeH)) {
		t.Fatal("wrong capture dimensions", img.Bounds())
	}
	for i := range len(raw) / 4 {
		red, green, blue, _ := img.At(i%img.Bounds().Dx(), i/img.Bounds().Dx()).RGBA()
		got := red>>6 | (green>>6)<<10 | (blue>>6)<<20
		if want := binary.LittleEndian.Uint32(raw[4*i:]) & 0x3fffffff; got != want {
			t.Fatalf("PQ code changed at pixel %d, got %x, want %x", i, got, want)
		}
	}
}
