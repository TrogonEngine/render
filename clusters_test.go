package render

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// clusterAt is the shader's cluster_of: the cluster of a pixel at a view
// distance in a w by h view.
func clusterAt(px, py, w, h, d float32) int {
	grid, z := clusterGrid()
	tx := min(int(px*grid[0]/w), int(grid[0])-1)
	ty := min(int(py*grid[1]/h), int(grid[1])-1)
	s := float32(math.Log(float64(max(d, 1e-4))))*z[0] + z[1]
	slice := int(min(max(s, 0), grid[2]-1))
	return (slice*int(grid[1])+ty)*int(grid[0]) + tx
}

// Every visible point a light reaches is in a cluster that lists the
// light: binning is conservative.
func TestClustersCoverLights(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	const w, h = 320, 180
	view := mgl32.LookAtV(mgl32.Vec3{0, 3, 6}, mgl32.Vec3{0, 0, -4}, mgl32.Vec3{0, 1, 0})
	proj := gfx.PerspectiveReverseZ(mgl32.DegToRad(60), w/float32(h), 0.1)
	inv := proj.Mul4(view).Inv()
	var lights []gfx.Light
	for range 200 {
		lights = append(lights, gfx.Light{Type: gfx.LightPoint, Intensity: 1,
			Position: mgl32.Vec3{rng.Float32()*30 - 15, rng.Float32()*6 - 1, rng.Float32()*40 - 35},
			Range:    0.2 + rng.Float32()*rng.Float32()*8})
	}
	for range 100 {
		dir := mgl32.Vec3{rng.Float32()*2 - 1, rng.Float32()*2 - 1, rng.Float32()*2 - 1}
		lights = append(lights, gfx.Light{Type: gfx.LightSpot, Intensity: 1, Direction: dir, Outer: 0.1 + rng.Float32()*1.4,
			Position: mgl32.Vec3{rng.Float32()*30 - 15, rng.Float32()*6 - 1, rng.Float32()*40 - 35},
			Range:    0.5 + rng.Float32()*10})
	}
	// A light just behind the near plane, reaching in front of it.
	lights = append(lights, gfx.Light{Type: gfx.LightPoint, Intensity: 1, Position: mgl32.Vec3{0, 3, 6.05}, Range: 1})
	order := make([]int32, len(lights))
	for i := range order {
		order[i] = int32(i)
	}
	var lb lightBuffers
	lb.reset()
	lb.setView(view, proj)
	near := projNear(proj)
	loose := 0
	for _, i := range order {
		s := lightSpan(&lights[i], view, proj, near)
		if !s.empty() {
			loose += int((s.x1 - s.x0 + 1) * (s.y1 - s.y0 + 1) * (s.z1 - s.z0 + 1))
		}
		lb.add(&lights[i], -1, s)
	}
	if over := lb.fill(); over != 0 {
		t.Fatalf("%d entries overflowed", over)
	}
	listed := func(c, light int) bool {
		off := binary.LittleEndian.Uint32(lb.clusterData[c*8:])
		n := binary.LittleEndian.Uint32(lb.clusterData[c*8+4:])
		for k := off; k < off+n; k++ {
			if int(binary.LittleEndian.Uint32(lb.indexData[k*4:])) == light {
				return true
			}
		}
		return false
	}
	eye := mgl32.Vec3{0, 3, 6}
	checked := 0
	for range 20000 {
		// A random pixel and depth, unprojected to world space.
		px, py := rng.Float32()*w, rng.Float32()*h
		d := 0.12 + rng.Float32()*rng.Float32()*60
		ndc := mgl32.Vec4{px/w*2 - 1, 1 - py/h*2, 0.1 / d, 1} // reverse-Z infinite: depth = near / d
		p := inv.Mul4x1(ndc)
		world := p.Vec3().Mul(1 / p[3])
		if vd := -view.Mul4x1(world.Vec4(1))[2]; math.Abs(float64(vd-d)) > 1e-3*float64(d) {
			t.Fatalf("view distance %v, want %v", vd, d)
		}
		c := clusterAt(px, py, w, h, d)
		for i, l := range lights {
			to := world.Sub(l.Position)
			_, outer := spotCone(&l)
			if l.Type == gfx.LightSpot && to.Normalize().Dot(l.Direction.Normalize()) <= float32(math.Cos(float64(outer))) {
				continue // beside its cone
			}
			if to.Len() < effectiveRange(&l)*0.999 {
				checked++
				if !listed(c, i) {
					t.Fatalf("pixel (%v, %v) at %v m (%v from the eye) is in reach of light %d at %v (range %v) but its cluster %d does not list it",
						px, py, d, world.Sub(eye).Len(), i, l.Position, l.Range, c)
				}
			}
		}
	}
	if checked < 1000 {
		t.Fatalf("only %d lit points checked", checked)
	}
	// And binning culls: on average a cluster lists few of the lights.
	total := len(lb.indexData) / 4
	if avg := float64(total) / clusterCount; avg > 8 {
		t.Errorf("%.1f lights per cluster on average, want few", avg)
	}
	if total*2 > loose {
		t.Errorf("%d entries, want less than half of the %d in the lights' boxes", total, loose)
	}
	t.Logf("%d entries, %d in the lights' boxes", total, loose)
}

// A light around the camera touches every tile of the screen, yet few of
// the clusters in them. Counting them all overflowed the index list in a
// room of many lights, and the dimmest ones went out as the camera turned.
func TestClustersHoldLightsAroundCamera(t *testing.T) {
	proj := gfx.PerspectiveReverseZ(1, 16.0/9, 0.1)
	view := mgl32.Ident4()
	entries := func(exact bool) (int, int) {
		rng := rand.New(rand.NewPCG(3, 4))
		var lb lightBuffers
		lb.reset()
		if exact {
			lb.setView(view, proj)
		}
		for range MaxLights {
			p := mgl32.Vec3{rng.Float32()*6 - 3, rng.Float32()*3 - 1.5, rng.Float32()*-6 + 0.5}
			l := gfx.Light{Intensity: 1, Range: 0.6, Position: p}
			if rng.IntN(6) == 0 {
				l.Type, l.Range, l.Direction, l.Outer = gfx.LightSpot, 6, mgl32.Vec3{0, -1, 0}, 0.5
			}
			if s := lightSpan(&l, view, proj, 0.1); !s.empty() {
				lb.add(&l, -1, s)
			}
		}
		lost := lb.fill()
		return len(lb.indexData) / 4, lost
	}
	if _, lost := entries(false); lost == 0 {
		t.Fatal("the lights' boxes fit: the test proves nothing")
	}
	n, lost := entries(true)
	if lost != 0 {
		t.Fatalf("%d entries lost, %d kept", lost, n)
	}
	t.Logf("%d of %d entries", n, maxClusterIndices)
}

// Binning a frame allocates nothing once the arrays have grown.
func TestClusterBinningAllocs(t *testing.T) {
	view := mgl32.LookAtV(mgl32.Vec3{0, 3, 6}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	proj := gfx.PerspectiveReverseZ(1, 16.0/9, 0.1)
	lights := make([]gfx.Light, 64)
	order := make([]int32, len(lights))
	for i := range lights {
		lights[i] = gfx.Light{Position: mgl32.Vec3{float32(i%8) - 4, 1, -float32(i / 8)}, Range: 3, Intensity: 1}
		order[i] = int32(i)
	}
	var lb lightBuffers
	frame := func() {
		lb.reset()
		lb.setView(view, proj)
		for _, i := range order {
			lb.add(&lights[i], -1, lightSpan(&lights[i], view, proj, 0.1))
		}
		lb.fill()
	}
	frame()
	if n := testing.AllocsPerRun(10, frame); n != 0 {
		t.Fatalf("%v allocations per frame", n)
	}
}

func TestClusterLogRange(t *testing.T) {
	if want := math.Log(clusterFar / clusterNear); math.Abs(clusterLogRange-want) > 1e-12 {
		t.Errorf("clusterLogRange is %v, want ln(%v/%v) = %v", clusterLogRange, float64(clusterFar), clusterNear, want)
	}
}

func BenchmarkClusterBinning(b *testing.B) {
	view := mgl32.LookAtV(mgl32.Vec3{0, 3, 6}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	proj := gfx.PerspectiveReverseZ(1, 16.0/9, 0.1)
	lights := make([]gfx.Light, MaxLights)
	for i := range lights {
		lights[i] = gfx.Light{Type: gfx.LightType(i % 2), Position: mgl32.Vec3{float32(i%16) - 8, 2, -float32(i / 16)}, Range: 5, Intensity: 1}
	}
	var lb lightBuffers
	for b.Loop() {
		lb.reset()
		lb.setView(view, proj)
		for i := range lights {
			lb.add(&lights[i], -1, lightSpan(&lights[i], view, proj, 0.1))
		}
		lb.fill()
	}
}
