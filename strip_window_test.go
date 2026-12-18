package render

import (
	"math"
	"testing"
)

func TestStripCoverage(t *testing.T) {
	w := StripWindow{Size: 32, Behind: 48, Ahead: 185, Prefetch: 1}
	for _, origin := range []float64{0, -96, 8e9, -8e9} {
		base := int64(origin / 32)
		for _, offset := range []float64{0, 15.9, 16, 16.275, 31.99, 32, 48} {
			r := w.At(origin + offset)
			if r.First > r.DrawFirst || r.Last < r.DrawLast+w.Prefetch {
				t.Fatal("incomplete window", r)
			}
			for i := base - 4; i <= base+9; i++ {
				left := float64(i*32) - origin - offset
				intersects := left <= w.Ahead && left+32 > -w.Behind
				if intersects != (r.DrawFirst <= i && i <= r.DrawLast) {
					t.Fatalf("at %f strip %d intersects=%v range=%+v", origin+offset, i, intersects, r)
				}
			}
			limit := w.ForwardLimit(r.Last)
			if limit < origin+offset || w.At(limit).DrawLast > r.Last {
				t.Fatalf("unsafe limit %v for %+v", limit, r)
			}
		}
	}
}

func TestStripWindowAlignedEdge(t *testing.T) {
	w := StripWindow{Size: 32, Behind: 32, Ahead: 64}
	if r := w.At(-32); r != (StripRange{-1, -2, 1, -2, 1}) {
		t.Fatal(r)
	}
	if r := w.At(math.Nextafter(32, 0)); r.Current != 0 || r.DrawFirst != -1 || r.DrawLast != 2 {
		t.Fatal(r)
	}
}
