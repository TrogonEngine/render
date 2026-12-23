package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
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

// Decode the same two levels of masks as the lighting shaders, checking
// that the exact offset and every occupied word fit the uploaded prefix.
func clusterList(t *testing.T, lb *lightBuffers, cell int) []uint32 {
	t.Helper()
	header := lb.clusterData[cell*8:]
	start := binary.LittleEndian.Uint32(header)
	mask := binary.LittleEndian.Uint32(header[4:])
	if int(start) != cell*lb.words || mask>>lb.words != 0 {
		t.Fatalf("cell %d: invalid header %d %#x", cell, start, mask)
	}
	var ids []uint32
	for ; mask != 0; mask &= mask - 1 {
		off := (int(start) + bits.TrailingZeros32(mask)) * 4
		if off+4 > len(lb.indexData) {
			t.Fatalf("cell %d: word at %d outside %d uploaded bytes", cell, off, len(lb.indexData))
		}
		word := binary.LittleEndian.Uint32(lb.indexData[off:])
		if word == 0 {
			t.Fatalf("cell %d: empty word marked occupied", cell)
		}
		for ; word != 0; word &= word - 1 {
			ids = append(ids, uint32(bits.TrailingZeros32(mask)*32+bits.TrailingZeros32(word)))
		}
	}
	return ids
}

func countClusterEntries(t *testing.T, lb *lightBuffers) int {
	total := 0
	for c := range clusterCount {
		total += len(clusterList(t, lb, c))
	}
	return total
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
	const spots = 100
	for range DefaultLocalLights - spots - 1 {
		lights = append(lights, gfx.Light{Type: gfx.LightPoint, Intensity: 1,
			Position: mgl32.Vec3{rng.Float32()*30 - 15, rng.Float32()*6 - 1, rng.Float32()*40 - 35},
			Range:    0.2 + rng.Float32()*rng.Float32()*8})
	}
	for range spots {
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
	lb.fill()
	var listed [clusterCount][]uint32
	for c := range listed {
		listed[c] = clusterList(t, &lb, c)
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
			_, outer := photometry.SpotCone(&l)
			if l.Type == gfx.LightSpot && to.Normalize().Dot(l.Direction.Normalize()) <= float32(math.Cos(float64(outer))) {
				continue // beside its cone
			}
			if to.Len() < effectiveRange(&l)*0.999 {
				checked++
				if !slices.Contains(listed[c], uint32(i)) {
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
	total := countClusterEntries(t, &lb)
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
	entries := func(exact bool) int {
		rng := rand.New(rand.NewPCG(3, 4))
		var lb lightBuffers
		lb.reset()
		if exact {
			lb.setView(view, proj)
		}
		for range DefaultLocalLights {
			p := mgl32.Vec3{rng.Float32()*6 - 3, rng.Float32()*3 - 1.5, rng.Float32()*-6 + 0.5}
			l := gfx.Light{Intensity: 1, Range: 0.6, Position: p}
			if rng.IntN(6) == 0 {
				l.Type, l.Range, l.Direction, l.Outer = gfx.LightSpot, 6, mgl32.Vec3{0, -1, 0}, 0.5
			}
			if s := lightSpan(&l, view, proj, 0.1); !s.empty() {
				lb.add(&l, -1, s)
			}
		}
		lb.fill()
		return countClusterEntries(t, &lb)
	}
	loose, exact := entries(false), entries(true)
	if loose <= 64<<10 {
		t.Fatal("the lights' boxes fit the old list budget: the test proves nothing")
	}
	if exact >= 64<<10 {
		t.Fatalf("too many intersections: %d", exact)
	}
	t.Logf("%d intersections, %d in the lights' boxes", exact, loose)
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

func BenchmarkClusterBinning(b *testing.B) { benchmarkClusters(b, false) }

func BenchmarkClusterMovingView(b *testing.B) { benchmarkClusters(b, true) }

func benchmarkClusters(b *testing.B, move bool) {
	view := mgl32.LookAtV(mgl32.Vec3{0, 3, 6}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	proj := gfx.PerspectiveReverseZ(1, 16.0/9, 0.1)
	lights := make([]gfx.Light, DefaultLocalLights)
	for i := range lights {
		lights[i] = gfx.Light{Type: gfx.LightType(i % 2), Position: mgl32.Vec3{float32(i%16) - 8, 2, -float32(i / 16)}, Range: 5, Intensity: 1}
	}
	var lb lightBuffers
	frame := func() {
		if move {
			// Toggle the camera so every light needs a new intersection test.
			view[12] = .03125 - view[12]
		}
		lb.reset()
		lb.setView(view, proj)
		for i := range lights {
			lb.add(&lights[i], -1, lightSpan(&lights[i], view, proj, 0.1))
		}
		lb.fill()
	}
	// Warm the scratch storage for both positions.
	frame()
	frame()
	b.ReportAllocs()
	for b.Loop() {
		frame()
	}
}

func scalarClusterHit(v volume, b *clusterBounds) bool {
	var d2 float32
	for j := range 3 {
		if d := max(b.lo[j]-v.pos[j], v.pos[j]-b.hi[j]); d > 0 {
			d2 += d * d
		}
	}
	return d2 <= v.reach*v.reach && (!v.spot || b.unbounded || v.coneTouches(b))
}

// Compare with a scalar per-cluster scan, including the exact order and
// all entries beyond the old list capacity. Reuse the same view across frames.
func TestClusterBinEquivalence(t *testing.T) {
	rng := rand.New(rand.NewPCG(15, 6))
	lights := make([]gfx.Light, DefaultLocalLights)
	for i := range lights {
		lights[i] = gfx.Light{
			Type:     gfx.LightType(i % 2),
			Position: mgl32.Vec3{rng.Float32()*24 - 12, rng.Float32()*12 - 6, 2 - rng.Float32()*20},
			Range:    rng.Float32() * 7, Direction: mgl32.Vec3{0, -1, -1},
			Intensity: 1, Color: mgl32.Vec3{1, 1, 1},
		}
	}
	// Exercise the unbounded slice and the near plane.
	lights[0].Position = mgl32.Vec3{0, 0, -600}
	lights[1].Position = mgl32.Vec3{}
	view, proj := mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 16.0/9, .1)
	var lb lightBuffers
	check := func(stage string, n int, capture bool) int {
		t.Helper()
		lb.reset()
		if !capture {
			lb.setView(view, proj)
		}
		var lists [clusterCount][]uint32
		for i := range n {
			l := &lights[i]
			s := lightSpan(l, view, proj, projNear(proj))
			if capture {
				s = clusterSpan{}
			}
			lb.add(l, -1, s)
			v := lightVolume(l, view)
			for z := s.z0; z <= s.z1; z++ {
				for y := s.y0; y <= s.y1; y++ {
					for x := s.x0; x <= s.x1; x++ {
						c := (z*clusterTilesY+y)*clusterTilesX + x
						if lb.bounded && !scalarClusterHit(v, &lb.bounds[c]) {
							continue
						}
						lists[c] = append(lists[c], uint32(i))
					}
				}
			}
		}
		lb.fill()
		total := 0
		for c, list := range lists {
			if got := clusterList(t, &lb, c); !slices.Equal(got, list) {
				t.Fatalf("%s cluster %d: got %v want %v", stage, c, got, list)
			}
			total += len(list)
		}
		if n == 0 && len(lb.indexData) != 0 || capture && len(lb.indexData) > lb.words*4 {
			t.Fatalf("%s: unexpected %d uploaded bytes", stage, len(lb.indexData))
		}
		return total
	}
	check("empty", 0, false)
	if cap(lb.indexData) != 0 {
		t.Fatal("allocated masks for empty view")
	}
	check("initial", DefaultLocalLights, false)
	check("static", DefaultLocalLights, false)
	lights[4].Position[2] -= 1
	lights[7].Outer = .25
	check("move and narrow", DefaultLocalLights, false)
	lights[4], lights[7] = lights[7], lights[4]
	check("reorder", DefaultLocalLights, false)
	view[12] = 1
	check("view", DefaultLocalLights, false)
	proj[8], proj[9] = .1, -.1
	check("off-centre", 5, false)
	check("restore slots", DefaultLocalLights, false)
	check("no lights", 0, false)
	check("capture", DefaultLocalLights, true)
	proj = mgl32.Ident4()
	check("orthographic", 16, false)
	proj = gfx.PerspectiveReverseZ(1, 16.0/9, .1)
	for i := range lights {
		lights[i] = gfx.Light{Range: 1000}
	}
	for _, stage := range []string{"dense", "repeat dense"} {
		if got := check(stage, DefaultLocalLights, false); got != clusterCount*DefaultLocalLights {
			t.Fatalf("%s: %d references, want every light in every cluster", stage, got)
		}
	}
	check("shrink to one word", 1, true)
	check("grow after capture", DefaultLocalLights, false)
}

type clusterRecorder struct {
	gfx.Device
	written []gfx.BufferID
	fail    gfx.BufferID
}

func (d *clusterRecorder) WriteBuffer(id gfx.BufferID, _ uint64, _ []byte) error {
	d.written = append(d.written, id)
	if id == d.fail {
		return gfx.ErrDeviceLost
	}
	return nil
}

func TestClusterUploadReuse(t *testing.T) {
	lb := lightBuffers{lights: 1, indices: 2, clusters: 3}
	dev := new(clusterRecorder)
	l := gfx.Light{Position: mgl32.Vec3{0, 0, -4}, Range: 2, Intensity: 1, Color: mgl32.Vec3{1, 1, 1}}
	view, proj := mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 16.0/9, .1)
	frame := func(fail gfx.BufferID, want ...gfx.BufferID) {
		t.Helper()
		dev.written, dev.fail = nil, fail
		lb.reset()
		lb.setView(view, proj)
		lb.add(&l, -1, lightSpan(&l, view, proj, .1))
		lb.fill()
		err := lb.upload(dev)
		// A changed buffer may now receive multiple disjoint ranges.
		if len(dev.written) > instanceWriteLimit*len(want) {
			t.Fatalf("exceeded upload budget: %v", dev.written)
		}
		if (err != nil) != (fail != 0) || !slices.Equal(slices.Compact(dev.written), want) {
			t.Fatalf("wrote %v with error %v, expected %v (fail %d)", dev.written, err, want, fail)
		}
	}
	frame(0, 1, 2, 3)
	before := bytes.Clone(lb.lightData)
	l.Intensity = 2
	frame(0, 1)
	if bytes.Equal(before, lb.lightData) {
		t.Fatal("reusing intersections lost a light edit")
	}
	l.Range = 0 // effective range now depends on the intensity
	frame(2, 1, 2)
	// Successful writes stay resident across a later buffer failure.
	frame(3, 2, 3)
	frame(0, 3)
	frame(0)
	l.Intensity = 3
	frame(0, 1, 2, 3)
}

func (bin *lightBin) hitCount() int {
	count := 0
	for words := bin.occupied; words != 0; words &= words - 1 {
		count += bits.OnesCount64(bin.hits[bits.TrailingZeros64(words)])
	}
	return count
}

func TestMovingLightStorage(t *testing.T) {
	var b lightBin
	small := clusterSpan{}
	full := clusterSpan{x1: clusterTilesX - 1, y1: clusterTilesY - 1, z1: clusterSlices - 1}
	if n := testing.AllocsPerRun(50, func() {
		b.span = small
		b.intersect(nil)
		if b.hitCount() != 1 {
			t.Fatal("stale coverage")
		}
		b.span = full
		b.intersect(nil)
		if b.hitCount() != clusterCount {
			t.Fatal("incomplete coverage")
		}
	}); n != 0 {
		t.Fatalf("moving light allocated %.1f times", n)
	}
}
