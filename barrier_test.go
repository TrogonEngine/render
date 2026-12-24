package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestCatchmentBarrier(t *testing.T) {
	const n = 16
	for axis := range 2 {
		grid := make([]WaterCell, n*n)
		for i := range grid {
			if [2]int{i % n, i / n}[axis] < 8 {
				grid[i].Depth = 1
			}
		}
		h, err := NewCatchment(mgl32.Vec2{}, .25, n, grid)
		if err != nil {
			t.Fatal(err)
		}
		barrier := func(a, b int, closed bool) {
			t.Helper()
			var err error
			if axis == 0 {
				err = h.SetBarrier(8, a, 8, b, closed)
			} else {
				err = h.SetBarrier(a, 8, b, 8, closed)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		barrier(n, 0, true)
		for _, line := range [][4]int{{0, 0, n, 0}, {2, 2, 2, 2}, {2, 2, 4, 3}, {-1, 7, 8, 7}} {
			old := h.Snapshot()
			if h.SetBarrier(line[0], line[1], line[2], line[3], false) == nil || !slices.Equal(old, h.cells) {
				t.Fatal("invalid wall", line)
			}
		}
		saved := h.Snapshot()
		h, err = NewCatchment(h.Min, h.spacing, n, saved)
		if err != nil {
			t.Fatal(err)
		}
		step := func() {
			t.Helper()
			if err := h.Step(.05, Forecast{}, nil, 0); err != nil {
				t.Fatal(err)
			}
		}
		step()
		for i, c := range h.cells {
			if c.Depth != grid[i].Depth {
				t.Fatal("leak", axis, i, c)
			}
		}
		barrier(6, 10, false)
		step()
		point := mgl32.Vec2{2, 2}
		point[axis] = 7.5 * h.spacing
		v := h.Current(point[0], point[1])
		if v[axis] <= 0 || mgl32.Abs(v[1-axis]) > .001 {
			t.Fatal("wrong current", v)
		}
		barrier(6, 10, true)
		if h.Current(point[0], point[1])[axis] != 0 {
			t.Fatal("gate failed to stop flux")
		}
		for range 10 {
			step()
		}
		var mass float64
		for _, c := range h.cells {
			mass += float64(c.Depth)
		}
		if math.Abs(mass-128) > .0001 {
			t.Fatal("mass changed", mass)
		}
	}
}

func TestLocalWaterMesh(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	if _, err := r.NewOcean(OceanConfig{CellSize: .25, Radius: 64}); err == nil {
		t.Fatal("ambiguous spacing")
	}
	o, err := r.NewOcean(OceanConfig{CellSize: .25, Grid: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	grid := make([]WaterCell, 17*17)
	for i := range grid {
		grid[i].Depth = 1
	}
	grid[8*17+9].Depth = 1.5
	h, err := NewCatchment(mgl32.Vec2{10, -42}, .25, 17, grid)
	if err != nil {
		t.Fatal(err)
	}
	if err = o.Append(&gfx.FramePacket{}, OceanFrame{Water: h, Center: mgl32.Vec3{12, 0, -40}}); err != nil {
		t.Fatal(err)
	}
	for _, q := range [][3]float32{{10, -42, 1}, {12.25, -40, 1.5}, {12.125, -40, 1.25}, {14, -38, 1}} {
		if y, ok := o.HeightAt(q[0], q[1]); !ok || y != q[2] {
			t.Fatal(q, y, ok)
		}
	}
	if _, ok := o.HeightAt(14.01, -40); ok {
		t.Fatal("mesh extends past catchment")
	}
}

// A gate breaks above ever steeper beds. No water may be reported faster than
// a fall down the whole slope makes it, and a restored checkpoint reports the
// same current.
func TestCurrentOnSteepBeds(t *testing.T) {
	const n = 32
	for _, drop := range []float32{0, .05, .2, 1} {
		grid := make([]WaterCell, n*n)
		for i := range grid {
			grid[i].Bed = -drop * float32(i%n)
			if i%n < 8 {
				grid[i].Depth = 1
			}
		}
		h, err := NewCatchment(mgl32.Vec2{}, .5, n, grid)
		if err != nil {
			t.Fatal(err)
		}
		limit, fastest := float32(math.Sqrt(2*9.81*float64(1+drop*n))), float32(0)
		for range 300 {
			if err := h.Step(1./60, Forecast{}, nil, 0); err != nil {
				t.Fatal(err)
			}
			for i := range grid {
				fastest = max(fastest, h.Current(float32(i%n)*.5, float32(i/n)*.5).Len())
			}
		}
		t.Logf("drop %g: %.1f m/s, limit %.1f", drop, fastest, limit)
		if fastest > limit || fastest < 1 {
			t.Errorf("drop %g per cell: %.1f m/s, want 1 to %.1f", drop, fastest, limit)
		}
		restored, err := NewCatchment(h.Min, h.spacing, n, h.Snapshot())
		if err != nil {
			t.Fatal(err)
		}
		for i := range grid {
			x, z := float32(i%n)*.5, float32(i/n)*.5
			if a, b := h.Current(x, z), restored.Current(x, z); a != b {
				t.Fatalf("restored current %v, want %v", b, a)
			}
		}
	}
}
