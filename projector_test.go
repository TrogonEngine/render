package render

import (
	"image"
	"image/color"
	"testing"
)

func TestProjectorDistribution(t *testing.T) {
	p, peak, err := ParseIES([]byte("IESNA:LM-63-2002\r\nTILT=NONE\r\n1 1000 2 3 1 1 2 0 0 0 1 1 50\n0 90 180\n0\n512 128 0"))
	if err != nil || peak != 1024 || p.Pixels[0] != 255 || p.Pixels[65535] != 0 || (p.Pixels[128*256] < 63 || p.Pixels[128*256] > 64) {
		t.Fatalf("IES peak %f, error %v", peak, err)
	}
	img := image.NewGray(image.Rect(0, 0, 2, 1))
	img.SetGray(0, 0, color.Gray{255})
	q, err := ProjectImage(img)
	if err != nil || q.Pixels[0] != 255 || q.Pixels[255] != 0 {
		t.Fatal("image projection", err)
	}
	if _, _, err := ParseIES([]byte("TILT=NONE\n1 50 2 999999 888888 1")); err == nil {
		t.Fatal("oversized distribution")
	}
}
