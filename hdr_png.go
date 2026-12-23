package render

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"

	"github.com/trogonengine/core/contracts/gfx"
)

// WriteHDR10PNG captures an offscreen RGB10A2 view as a full-range BT.2100
// PQ PNG. The file carries the original ten significant bits per channel.
// The display pass has composited the scene, so the image is opaque.
// For a preview on an SDR display use ReadView instead.
func (r *Renderer) WriteHDR10PNG(view int, dst io.Writer) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if view < 0 || view >= len(r.views) {
		return gfx.ErrInvalidHandle
	}
	t := &r.views[view]
	if t.outFormat != gfx.FormatRGB10A2Unorm || t.surface || t.out == 0 {
		return gfx.ErrUnsupported
	}
	if dst == nil {
		return fmt.Errorf("render: missing HDR PNG writer")
	}
	img := pqImage{bounds: image.Rect(0, 0, int(t.nativeW), int(t.nativeH)), pixels: make([]byte, int(t.nativeW)*int(t.nativeH)*4)}
	if err := r.dev.ReadTextureRegion(t.out, t.nativeW, t.nativeH, img.pixels); err != nil {
		return err
	}
	return img.encode(dst)
}

// Adapt the packed readback directly to PNG. No second full-size image,
// inverse tone map or second round of PQ quantization is needed.
type pqImage struct {
	bounds image.Rectangle
	pixels []byte
}

func (p *pqImage) Bounds() image.Rectangle { return p.bounds }
func (*pqImage) Opaque() bool              { return true }
func (*pqImage) ColorModel() color.Model   { return color.RGBA64Model }
func (p *pqImage) At(x, y int) color.Color {
	if !image.Pt(x, y).In(p.bounds) {
		return color.RGBA64{}
	}
	code := binary.LittleEndian.Uint32(p.pixels[4*(y*p.bounds.Dx()+x):])
	expand := func(v uint32) uint16 { return uint16(((v&1023)*65535 + 511) / 1023) }
	return color.RGBA64{R: expand(code), G: expand(code >> 10), B: expand(code >> 20), A: 65535}
}

func (p *pqImage) encode(dst io.Writer) error {
	// The PNG signature and fixed-length IHDR always occupy 8+12+13 bytes.
	return png.Encode(&pqWriter{dst: dst, header: 33}, p)
}

// Insert PNG Third Edition colour metadata after IHDR, independent of
// where image/png splits its writes. Keep IDAT streaming to the caller.
type pqWriter struct {
	dst    io.Writer
	header int
}

func (w *pqWriter) Write(p []byte) (int, error) {
	n := 0
	if w.header > 0 {
		size := min(w.header, len(p))
		k, err := w.dst.Write(p[:size])
		if err != nil {
			return k, err
		}
		if k != size {
			return k, io.ErrShortWrite
		}
		n = k
		w.header -= k
		if w.header != 0 {
			return n, nil
		}
		// BT.2020 primaries, ST 2084 transfer, RGB matrix, full range.
		if err := w.chunk("cICP", []byte{9, 16, 0, 1}); err != nil {
			return n, err
		}
		if err := w.chunk("sBIT", []byte{10, 10, 10}); err != nil {
			return n, err
		}
	}
	if n == len(p) {
		return n, nil
	}
	k, err := w.dst.Write(p[n:])
	if err == nil && n+k != len(p) {
		err = io.ErrShortWrite
	}
	return n + k, err
}

func (w *pqWriter) chunk(name string, data []byte) error {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	b = append(b, name...)
	b = append(b, data...)
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[4:]))
	n, err := w.dst.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}
