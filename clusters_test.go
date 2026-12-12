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
	// A light just behind the near plane, reaching in front of it.
	lights = append(lights, gfx.Light{Type: gfx.LightPoint, Intensity: 1, Position: mgl32.Vec3{0, 3, 6.05}, Range: 1})
	order := make([]int32, len(lights))
	for i := range order {
		order[i] = int32(i)
	}
	var lb lightBuffers
	lb.reset()
	near := projNear(proj)
	for _, i := range order {
		lb.add(&lights[i], -1, lightSpan(&lights[i], view, proj, near))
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
			if world.Sub(l.Position).Len() < effectiveRange(&l)*0.999 {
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
