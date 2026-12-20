package render

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestShadowReceiverTiles(t *testing.T) {
	reach := mgl32.Vec4{0, 0, 0, 10}
	vp, _, _, _ := perspectiveShadow(&gfx.Light{Range: reach[3]}, mgl32.Vec3{0, 0, -1}, math.Pi/2)
	var receivers shadowReceivers
	if receivers.tiles(vp, reach) != 0 {
		t.Fatal("empty view requested pages")
	}
	for _, tc := range []struct {
		sphere mgl32.Vec4
		want   uint8
	}{
		{mgl32.Vec4{-1, 1, -4, .1}, 1},
		{mgl32.Vec4{1, 1, -4, .1}, 2},
		{mgl32.Vec4{-1, -1, -4, .1}, 4},
		{mgl32.Vec4{1, -1, -4, .1}, 8},
		{mgl32.Vec4{.1, 1, -4, .01}, 3}, // normal bias can cross x=0
		{mgl32.Vec4{1, -.1, -4, .01}, 10},
		{mgl32.Vec4{0, 0, -4, .01}, 15},
		{mgl32.Vec4{0, 0, 4, .1}, 0},
		{mgl32.Vec4{0, 0, -11, .1}, 0},
		{mgl32.Vec4{7, 1, -4, .1}, 0},
	} {
		receivers.bounds = []mgl32.Vec4{tc.sphere}
		if got := receivers.tiles(vp, reach); got != tc.want {
			t.Errorf("sphere %v: got %04b want %04b", tc.sphere, got, tc.want)
		}
	}
}

// Compare with individually projected surface points, including samples
// which have moved across a page boundary due to the normal bias.
func TestShadowReceiverCoverage(t *testing.T) {
	rng := rand.New(rand.NewPCG(19, 7))
	direction := func() mgl32.Vec3 {
		return mgl32.Vec3{rng.Float32() - .5, rng.Float32() - .5, rng.Float32() - .5}.Normalize()
	}
	light := gfx.Light{Position: mgl32.Vec3{-12, 8, 10}, Range: 30}
	reach := light.Position.Vec4(light.Range)
	hits := 0
	for _, dir := range cubeDirs() {
		vp, _, _, _ := perspectiveShadow(&light, dir, mgl32.DegToRad(96))
		for range 1000 {
			sphere := light.Position.Add(direction().Mul(rng.Float32() * 32)).Vec4(rng.Float32() * 2)
			receivers := shadowReceivers{bounds: []mgl32.Vec4{sphere}}
			mask := receivers.tiles(vp, reach)
			for range 8 {
				world := sphere.Vec3().Add(direction().Mul(sphere[3]))
				d := world.Sub(light.Position).Len()
				if d >= light.Range {
					continue
				}
				sample := world.Add(direction().Mul(normalOffset * .02 * d))
				clip := vp.Mul4x1(sample.Vec4(1))
				if clip[2] <= 0 || clip[2] > clip[3] || abs32(clip[0]) > clip[3] || abs32(clip[1]) > clip[3] {
					continue
				}
				tile := 0
				if clip[0] >= 0 {
					tile++
				}
				if clip[1] <= 0 {
					tile += 2
				}
				if mask&(1<<tile) == 0 {
					t.Fatalf("face %v tile %d missing from %04b, sphere %v", dir, tile, mask, sphere)
				}
				hits++
			}
		}
	}
	if hits < 7000 {
		t.Fatalf("only tested %d projected samples", hits)
	}
}

func TestShadowReceiverDemand(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, ShadowSize: 128})
	defer closeAll(t, r, d)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{NoCastShadows: true})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 2)
	p.Instances[0].Material = mat
	p.Instances[0].Transform = mgl32.Translate3D(-2, 1, -6)
	p.Instances[1].Transform = mgl32.Translate3D(2, 1, 6)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	vp, _, _, _ := perspectiveShadow(&gfx.Light{Range: 10}, mgl32.Vec3{0, 0, -1}, math.Pi/2)
	reach := mgl32.Vec4{0, 0, 0, 10}
	var receivers shadowReceivers
	collect := func() uint8 {
		receivers.collect(r, p, &r.views[0])
		return receivers.tiles(vp, reach)
	}
	if got := collect(); got != 1 || len(receivers.bounds) != 1 {
		t.Fatalf("visible receiver missing or off-camera receiver retained: %04b, %v", got, receivers.bounds)
	}
	if n := testing.AllocsPerRun(50, func() { collect() }); n != 0 {
		t.Fatalf("receiver allocations %v", n)
	}
	p.Billboards = []gfx.Billboard{{Look: 1}}
	p.Looks = []gfx.ParticleLook{{Light: 1}}
	if got := collect(); got != 15 {
		t.Fatalf("lit particles need conservative coverage, got %04b", got)
	}
	p.Looks[0].Light = 0
	if got := collect(); got != 1 {
		t.Fatalf("stale particle coverage: %04b", got)
	}
	r.batches[0].morphed = true
	if got := collect(); got != 15 {
		t.Fatalf("morphs need conservative coverage, got %04b", got)
	}
	p = packet([]gfx.MeshID{mesh}, maxShadowReceivers+1)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(-2, 1, -6)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if got := collect(); got != 15 || len(receivers.bounds) > maxShadowReceivers {
		t.Fatalf("large view %04b, %d bounds", got, len(receivers.bounds))
	}
}
