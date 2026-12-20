package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestAtlasOnDevice(t *testing.T) {
	t.Run("unlit", func(t *testing.T) { checkAtlas(t, false) })
	t.Run("PBR", func(t *testing.T) { checkAtlas(t, true) })
}

func checkAtlas(t *testing.T, lit bool) {
	dir := t.TempDir()
	if err := capture(dir, lit); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"step-0.png", "step-1.png", "step-2.png", "step-3.png"} {
		img := readStep(t, dir, name)
		for row := range 3 {
			// The central region of each checker square is gold. Mip fallback is blue.
			red, _, blue, _ := img.At(20, 20+row*73).RGBA()
			if (red > blue) != (row < i) || red == blue {
				t.Fatalf("%s row %d: red=%d blue=%d", name, row, red, blue)
			}
		}
	}
	if lit {
		dark := readStep(t, dir, "step-4.png")
		r, g, b, _ := dark.At(20, 20).RGBA()
		if r+g+b > 3*257 {
			t.Fatalf("sun behind surface still lights tile: %d %d %d", r, g, b)
		}
		lamp := readStep(t, dir, "step-5.png")
		r, g, b, _ = lamp.At(20, 20).RGBA()
		if r+b > 2*257 || g < 40*257 {
			t.Fatalf("point light response: %d %d %d", r, g, b)
		}
	}
}

func readStep(t *testing.T, dir, name string) image.Image {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}
