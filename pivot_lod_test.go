package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestPivotLOD(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	full, _ := cellFixture(t, r, 200)
	var reduced []gfx.Instance
	// Two parts to one proxy. Reverse the proxy order so pairing by index
	// would pick the wrong object. Large runs straddle both thresholds.
	for i := range full {
		full[i].Transform = mgl32.Translate3D(0, 0, -float32(i/2))
		if i%2 == 0 {
			reduced = append(reduced, full[i])
		}
	}
	slices.Reverse(reduced)
	cell, err := r.NewStaticCell(full, CellLOD{Near: 20, Far: 40, Instances: reduced, CrossFade: true}, CellLOD{Near: 110, Far: 120, CrossFade: true})
	if err != nil {
		t.Fatal(err)
	}
	cell.PivotLOD = true
	cell.ShadowLOD = true
	p := packet(nil, 0)
	p.Sun.Shadows = true
	places := []CellPlacement{{Cell: cell, Offset: mgl32.Vec3{0, 0, -2}}}
	draw := func() {
		t.Helper()
		p.Instances = p.Instances[:0]
		s, err := r.AppendCells(p, places)
		if err != nil || s.Source != 200 || s.Candidates != len(p.Instances) {
			t.Fatalf("append: %v, %+v", err, s)
		}
	}
	check := func(second bool) {
		t.Helper()
		draw()
		var counts [100][3]int
		for _, in := range p.Instances {
			i := int(in.Entity[0]) / 2
			d := float32(i + 2)
			if in.Transform[14] != -d {
				t.Fatal("offset applied incorrectly")
			}
			if second {
				d = min(d, float32(math.Abs(float64(92-d))))
			}
			switch {
			case d <= 20:
				if in.Fade != 0 {
					t.Fatal("near fade", d)
				}
				counts[i][0]++
			case d >= 40:
				if in.Fade != 0 {
					t.Fatal("far fade", d)
				}
				counts[i][2]++
			default:
				u := (d - 20) / 20
				if math.Abs(math.Abs(float64(in.Fade))-float64(u*u*(3-2*u))) > 1e-5 {
					t.Fatal("incorrect blend", d, in.Fade)
				}
				if in.Fade > 0 {
					counts[i][0]++
				} else {
					counts[i][1]++
				}
			}
		}
		for i, got := range counts {
			d := i + 2
			if second {
				d = min(d, int(math.Abs(float64(92-d))))
			}
			want := [3]int{2, 1, 0}
			if d <= 20 {
				want = [3]int{2, 0, 0}
			} else if d >= 40 {
				want = [3]int{0, 0, 1}
			}
			if got != want {
				t.Fatalf("pivot %d: got %v want %v", i, got, want)
			}
		}
	}
	check(false)
	p.Views = append(p.Views, p.Views[0])
	p.Views[1].View = mgl32.Translate3D(0, 0, 92)
	check(true)
	p.Views = p.Views[:1]
	cell.ShadowLOD = false
	draw()
	if len(p.Instances) != 200 {
		t.Fatal("shadow fallback lost geometry")
	}
	cell.ShadowLOD = true
	p.Environment.RayTracing = true
	draw()
	if len(p.Instances) != 200 {
		t.Fatal("RT fallback lost geometry")
	}
	p.Environment.RayTracing = false
	places[0].Offset[2] = -150
	draw()
	if len(p.Instances) != 0 {
		t.Fatal("final cell retirement failed")
	}
	places[0].Offset[2] = -2
	check(false)
	cell.PivotLOD = false
	draw()
	if len(p.Instances) != 200 {
		t.Fatal("whole-cell selection changed")
	}
}

func TestPivotFadeOnly(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	full, _ := cellFixture(t, r, 3)
	for i, z := range []float32{-5, -15, -25} {
		full[i].Transform = mgl32.Translate3D(0, 0, z)
	}
	cell, err := r.NewStaticCell(full, CellLOD{Near: 10, Far: 20, CrossFade: true})
	if err != nil {
		t.Fatal(err)
	}
	cell.PivotLOD = true
	p := packet(nil, 0)
	if _, err = r.AppendCells(p, []CellPlacement{{Cell: cell}}); err != nil {
		t.Fatal(err)
	}
	if len(p.Instances) != 2 {
		t.Fatal("retiring empty proxy", p.Instances)
	}
	for _, in := range p.Instances {
		if (in.Transform[14] == -5 && in.Fade != 0) || (in.Transform[14] == -15 && in.Fade != .5) {
			t.Fatal("invalid fade", in)
		}
	}
}

// A large shadow-casting stand straddles the first detail transition.
// Four parts at each tree root share a single distant replacement.
func BenchmarkPivotLOD(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		b.Fatal(err)
	}
	full, proxy := cellFixture(b, r, 4*128*128)
	proxy = proxy[:0]
	for i := range full {
		tree := i / 4
		full[i].Transform = mgl32.Translate3D(float32(tree%128)-64, 0, -float32(tree/128)-1)
		if i%4 == 0 {
			proxy = append(proxy, full[i])
		}
	}
	cell, err := r.NewStaticCell(full, CellLOD{Near: 39, Far: 54, CrossFade: true, Instances: proxy})
	if err != nil {
		b.Fatal(err)
	}
	cell.ShadowLOD = true
	placements := []CellPlacement{{Cell: cell}}
	for _, mode := range []string{"cell", "pivot"} {
		b.Run(mode, func(b *testing.B) {
			cell.PivotLOD = mode == "pivot"
			p := packet(nil, 0)
			p.Sun.Shadows = true
			draw := func() {
				p.Instances = p.Instances[:0]
				if _, err := r.AppendCells(p, placements); err != nil {
					b.Fatal(err)
				}
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			draw()
			b.ReportAllocs()
			for b.Loop() {
				draw()
			}
			b.ReportMetric(float64(len(p.Instances)), "instances/frame")
		})
	}
}
