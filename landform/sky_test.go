package landform

import (
	"math"
	"slices"
	"testing"
)

func TestSkyView(t *testing.T) {
	h := make([]float32, 49)
	h[24+2] = 2
	h[24+3] = 3
	before := slices.Clone(h)
	open, err := SkyView(h, 7, 1, 1)
	if err != nil || open[24] != 1 {
		t.Fatal("radius", err)
	}
	covered, err := SkyView(h, 7, 1, 4)
	// Two ridges on the same 45 degree sightline occlude half of one sector.
	if err != nil || covered[24] != .9375 || covered[27] != 1 || !slices.Equal(before, h) {
		t.Fatal("occlusion or mutation", covered, err)
	}
	for k := range h {
		h[k] = h[k]*2 + 8
	}
	scaled, err := SkyView(h, 7, 2, 8)
	if err != nil || !slices.Equal(covered, scaled) {
		t.Fatal("world scale", err)
	}
	if _, err := SkyView(h, 6, 2, 8); err == nil {
		t.Fatal("invalid dimensions")
	}
	if _, err := SkyView(h, 7, 0, 8); err == nil {
		t.Fatal("zero spacing")
	}
	h[15] = float32(math.NaN())
	if _, err := SkyView(h, 7, 2, 8); err == nil {
		t.Fatal("invalid elevation")
	}
}

func TestSkyViewTileBorder(t *testing.T) {
	// The two adjacent tiles use the same height samples in their border.
	// Even a high ridge just beyond the cut must shade both sides equally
	// to an evaluation over the entire field.
	const cols, rows, pad = 23, 11, 4
	grid := make([]float32, cols*rows)
	for y := range rows {
		grid[y*cols+cols/2+1] = 4 + float32(y%3)
		grid[y*cols+cols/2-2] = float32(y % 4)
	}
	evaluate := func(h []float32, width int) []float32 {
		t.Helper()
		sky, err := SkyView(h, width, .5, pad*.5)
		if err != nil {
			t.Fatal(err)
		}
		return sky
	}
	whole := evaluate(grid, cols)
	for _, span := range [][2]int{{0, cols/2 + pad}, {cols/2 - pad, cols}} {
		left, right := span[0], span[1]
		width := right - left
		var tile []float32
		for y := range rows {
			tile = append(tile, grid[y*cols+left:y*cols+right]...)
		}
		sky := evaluate(tile, width)
		for y := range rows {
			for x := pad; x < width-pad; x++ {
				if sky[y*width+x] != whole[y*cols+left+x] {
					t.Fatalf("tile seam at (%d, %d)", left+x, y)
				}
			}
		}
	}
}
