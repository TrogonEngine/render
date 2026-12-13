package window

import (
	"bytes"
	"image"
	"testing"
)

func TestOverlayUpload(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1440, 900))
	for i := range img.Pix {
		img.Pix[i] = byte(1 + i%251)
	}
	var p Plugin
	for _, r := range []image.Rectangle{
		image.Rect(0, 152, 237, 792),     // hierarchy on a 1440x900 surface
		image.Rect(1277, 113, 1440, 900), // nonzero origin and final texel
		image.Rect(1439, 899, 1440, 900),
		image.Rect(0, 0, 64, 3),
	} {
		b, layout, err := p.overlayData(img, r)
		if err != nil {
			t.Fatal(err)
		}
		stride := layout.BytesPerRow
		if stride%256 != 0 || stride < r.Dx()*4 || stride-r.Dx()*4 >= 256 || layout.Offset != 0 || len(b) != stride*r.Dy() {
			t.Fatal(r, layout, len(b))
		}
		for y := range r.Dy() {
			at := img.PixOffset(r.Min.X, r.Min.Y+y)
			line := b[y*stride : (y+1)*stride]
			if !bytes.Equal(line[:4*r.Dx()], img.Pix[at:at+4*r.Dx()]) {
				t.Fatalf("%v row %d differs", r, y)
			}
			for _, v := range line[4*r.Dx():] {
				if v != 0 {
					t.Fatal("stale row padding", r, y)
				}
			}
		}
	}
	wide := image.Rect(5, 28, 1440, 900)
	b, layout, err := p.overlayData(img, wide)
	if err != nil || &b[0] != &img.Pix[0] || layout.Offset != img.PixOffset(5, 28) || layout.BytesPerRow != img.Stride {
		t.Fatal(layout, err)
	}
	img.Pix = img.Pix[:len(img.Pix)-1]
	if _, _, err := p.overlayData(img, image.Rect(1300, 400, 1440, 900)); err == nil {
		t.Fatal("accepted short data")
	}
}

func TestOverlayUploadReuse(t *testing.T) {
	var p Plugin
	img := image.NewRGBA(image.Rect(0, 0, 1440, 900))
	r := image.Rect(0, 152, 237, 792)
	if n := testing.AllocsPerRun(50, func() {
		_, _, err := p.overlayData(img, r)
		if err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("steady uploads allocated %g times", n)
	}
}
