package bc

import (
	"bytes"
	"image"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/texcodec"
)

// Decode, SampleGrid and AlphaPlane take the ETC2, EAC and ASTC formats
// and agree with texcodec.
func TestMobileFormats(t *testing.T) {
	const n = 16
	pix := make([]byte, 4*n*n)
	for i := range n * n {
		x, y := i%n, i/n
		copy(pix[4*i:], []byte{byte(16 * x), byte(16 * y), 90, byte(255 - 8*x)})
	}
	for _, f := range []gfx.TextureFormat{gfx.FormatETC2RGBA8UnormSRGB, gfx.FormatEACR11Unorm, gfx.FormatASTC4x4Unorm, gfx.FormatASTC8x8UnormSRGB} {
		enc, err := texcodec.Encode(f, pix, n, n)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := texcodec.Decode(f, n, n, enc)
		got, err := Decode(f, n, n, enc)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: Decode differs from texcodec (%v)", f, err)
		}
		if DecodedFormat(f) != f.Decompressed() {
			t.Errorf("%s decodes to %s", f, DecodedFormat(f))
		}
		dst := image.NewNRGBA(image.Rect(0, 0, 4, 4))
		at := func(i int) int { return 3*i + 1 }
		if err := SampleGrid(f, n, enc, dst, at, at); err != nil {
			t.Fatal(err)
		}
		for j := range 4 {
			for i := range 4 {
				o := 4 * (at(j)*n + at(i))
				if !bytes.Equal(dst.Pix[dst.PixOffset(i, j):][:4], want[o:o+4]) {
					t.Fatalf("%s: SampleGrid (%d, %d) differs", f, i, j)
				}
			}
		}
		plane, err := AlphaPlane(f, n, n, enc)
		if err != nil {
			t.Fatal(err)
		}
		if f == gfx.FormatEACR11Unorm {
			if plane != nil {
				t.Errorf("%s: opaque format has an alpha plane", f)
			}
			continue
		}
		if len(plane) != n*n || plane[5] != want[4*5+3] {
			t.Errorf("%s: alpha plane %d bytes", f, len(plane))
		}
	}
}
