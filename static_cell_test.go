package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func cellFixture(t testing.TB, r *Renderer, n int) ([]gfx.Instance, []gfx.Instance) {
	t.Helper()
	var ids []gfx.MeshID
	for range 5 {
		id, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	src := packet(ids[:4], n).Instances
	for i := range src {
		src[i].Entity[0] = byte(i)
		src[i].Transform = mgl32.Translate3D(float32(i%64)*.24-7, float32(i/64%64)*.21-6, 0)
	}
	grouped, err := ClusterFoliage(src, 8, ids[4], 0)
	if err != nil {
		t.Fatal(err)
	}
	return src, grouped
}

func TestStaticCellTravel(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	src, grouped := cellFixture(t, r, 512)
	original := slices.Clone(src)
	c, err := r.NewStaticCell(src, CellLOD{20, 25, src[:64], false}, CellLOD{50, 60, grouped, false})
	if err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	marker := gfx.Instance{Mesh: 77}
	p.Instances = []gfx.Instance{marker}
	check := func(d float32, level int) {
		t.Helper()
		p.Instances = p.Instances[:1]
		stats, err := r.AppendCells(p, []CellPlacement{{c, mgl32.Vec3{0, 0, -d}}})
		if err != nil {
			t.Fatal(err)
		}
		want := []int{len(src), 64, len(grouped)}[level]
		if stats.Source != len(src) || stats.Candidates != want || stats.Full+stats.Reduced != 1 || c.Level() != level || len(p.Instances) != 1+want || p.Instances[0] != marker {
			t.Fatalf("distance %g level %d want %d, stats %+v", d, c.Level(), level, stats)
		}
		for _, in := range p.Instances[1:] {
			if in.Transform[14] != -d {
				t.Fatal("accumulated offset")
			}
		}
	}
	for _, step := range []struct {
		d float32
		k int
	}{{22, 0}, {25, 0}, {26, 1}, {23, 1}, {62, 2}, {53, 2}, {49, 1}, {20, 0}, {900, 2}, {18, 0}} {
		check(step.d, step.k)
	}
	p.Views = append(p.Views, p.Views[0])
	p.Views[1].View = mgl32.Translate3D(0, 0, 83)
	check(100, 0)
	p.Views = p.Views[:1]
	check(100, 2)
	p.Sun.Shadows = true
	check(100, 0)
	p.Sun.Shadows = false
	p.Probes = []gfx.ProbePlacement{{}}
	check(100, 0)
	p.Probes = nil
	p.Environment.RayTracing = true
	check(100, 0)
	p.Environment.RayTracing = false
	check(100, 2)
	if !slices.Equal(src, original) {
		t.Fatal("changed source objects")
	}
}

func TestStaticCellEdits(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	src, grouped := cellFixture(t, r, 256)
	lod := CellLOD{10, 14, grouped, false}
	a, err := r.NewStaticCell(src, lod)
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.NewStaticCell(src, lod)
	if err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	placements := []CellPlacement{{a, mgl32.Vec3{-20, 0, -110}}, {b, mgl32.Vec3{20, 0, -110}}}
	check := func(n int) {
		t.Helper()
		p.Instances = p.Instances[:0]
		stats, err := r.AppendCells(p, placements)
		if err != nil || len(p.Instances) != n {
			t.Fatal(err, stats, n)
		}
	}
	check(2 * len(grouped))
	before := b.levels[1].batch
	for _, bad := range []CellLOD{{10, 9, src, false}, {10, 15, nil, false}, {1, 2, []gfx.Instance{{Mesh: 99}}, false}, {1, float32(math.NaN()), src, false}} {
		if a.Replace(src[:5], bad) == nil {
			t.Fatal("accepted bad level")
		}
		check(2 * len(grouped))
	}
	if err := a.Replace(src[:17]); err != nil {
		t.Fatal(err)
	}
	check(17 + len(grouped))
	if b.levels[1].batch != before || a.Level() != 0 || b.Level() != 1 {
		t.Fatal("rebuilt unaffected cell or kept old proxy")
	}
	if err := a.Replace(nil); err != nil {
		t.Fatal(err)
	}
	check(len(grouped))
	placements[1].Offset[0] = 5000
	check(0)
	p.Instances = append(p.Instances, src[0])
	if _, err := r.AppendCells(p, append(placements, CellPlacement{})); err == nil || len(p.Instances) != 1 {
		t.Fatal("partially applied invalid placements")
	}
	if _, err := r.AppendCells(p, append(placements, placements[1])); err == nil || len(p.Instances) != 1 {
		t.Fatal("duplicate placement")
	}
	check(0)
}

func TestClusterFoliage(t *testing.T) {
	src := packet([]gfx.MeshID{1}, 3).Instances
	for i, x := range []float32{-1.5, -.5, .5} {
		src[i].Transform = mgl32.Translate3D(x, 1, 2)
		src[i].Entity[0] = 42
		src[i].Color[0] = float32(i)
	}
	original := slices.Clone(src)
	got, err := ClusterFoliage(src, 4, 7, 8)
	if err != nil || len(got) != 2 {
		t.Fatal(err, len(got))
	}
	want := gfx.Instance{Mesh: 7, Material: 8, Transform: mgl32.Translate3D(-1, 1, 2).Mul4(mgl32.Scale3D(1.5, 1.5, 1.5)), Color: mgl32.Vec4{.5, 1, 1, 1}}
	if got[0] != want {
		t.Fatal("invalid cluster", got[0])
	}
	repeated, err := ClusterFoliage(src, 4, 7, 8)
	if err != nil || !slices.Equal(repeated, got) || !slices.Equal(original, src) {
		t.Fatal("nondeterministic cluster or modified source")
	}
	if _, err := ClusterFoliage(src, 0, 7, 8); err == nil {
		t.Fatal("zero spacing")
	}
	src[1].Transform[12] = float32(math.Inf(1))
	if _, err := ClusterFoliage(src, 1, 7, 8); err == nil {
		t.Fatal("infinite position")
	}
}

func BenchmarkCellDetail(b *testing.B) {
	for _, reduced := range []bool{false, true} {
		name := "full"
		if reduced {
			name = "grouped"
		}
		b.Run(name, func(b *testing.B) {
			r, dev := newRenderer(b, null.Config{}, Config{})
			defer closeAll(b, r, dev)
			if err := r.PrewarmBuiltins(); err != nil {
				b.Fatal(err)
			}
			src, grouped := cellFixture(b, r, 4096)
			var levels []CellLOD
			if reduced {
				levels = []CellLOD{{35, 40, grouped, false}}
			}
			var cells []CellPlacement
			for i := range 25 {
				c, err := r.NewStaticCell(src, levels...)
				if err != nil {
					b.Fatal(err)
				}
				cells = append(cells, CellPlacement{c, mgl32.Vec3{float32(i%5-2) * 21, 0, -120 - float32(i/5)*25}})
			}
			p := packet(nil, 0)
			draw := func() {
				p.Instances = p.Instances[:0]
				if _, err := r.AppendCells(p, cells); err != nil {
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
			b.ReportMetric(float64(len(r.batches)), "batches/frame")
			b.ReportMetric(float64(len(r.order)), "instances/frame")
		})
	}
}
