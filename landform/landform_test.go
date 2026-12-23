package landform

import (
	"math"
	"slices"
	"testing"
)

func TestErosionConservesMaterial(t *testing.T) {
	h := make([]float32, 81)
	h[40] = 9
	if err := Erode(h, 9, .5, .75, 12); err != nil {
		t.Fatal(err)
	}
	var sum float32
	for i, v := range h {
		if v < 0 || (i%9 == 0 || i%9 == 8 || i < 9 || i >= 72) && v != 0 {
			t.Fatal(i, v)
		}
		sum += v
	}
	if math.Abs(float64(sum-9)) > .0001 || h[40] >= 9 || h[41] == 0 {
		t.Fatal(h)
	}
	before := slices.Clone(h)
	if Erode(h, 5, 1, 1, 1) == nil || !slices.Equal(before, h) {
		t.Fatal("accepted invalid shape")
	}
}
func TestScatterBordersAndSlopes(t *testing.T) {
	cfg := Scatter{Size: 16, MinHeight: -5, MaxHeight: 5, MinUp: .8, Density: 1, Divisions: 8}
	collect := func(k int64, slope float32) (out []Site) {
		if err := cfg.Cell(k, 0, func(x, z float32) float32 { return x * slope }, func(p Site) { p.X += 16 * float32(k); out = append(out, p) }); err != nil {
			t.Fatal(err)
		}
		return
	}
	a, b := collect(-1, 0), collect(0, 0)
	if len(a) != 64 || !slices.Equal(a, collect(-1, 0)) || len(collect(0, 2)) != 0 {
		t.Fatal("unstable scatter or bad slope rejection")
	}
	for _, p := range a {
		for _, q := range b {
			if q.X-p.X < .47999 {
				t.Fatal(p, q)
			}
		}
	}
}
