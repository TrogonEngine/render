package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func poseCones(t *testing.T, r *Renderer, n int) *gfx.FramePacket {
	t.Helper()
	p := posedShadowScene(t, r, n)
	p.Sun.Shadows = false
	for _, x := range []float32{-6, 0, 6} {
		p.Lights = append(p.Lights, gfx.Light{
			Type: gfx.LightSpot, Position: mgl32.Vec3{x, 8, -16}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .3,
			Color: mgl32.Vec3{1, 1, 1}, Intensity: 80, Range: 16, Shadows: true,
		})
	}
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(p.Lights[i%3].Position[0], 0, -16).Mul4(mgl32.Scale3D(.1, .1, .1))
	}
	return p
}

func TestShadowCacheSharedPoses(t *testing.T) {
	for _, paged := range []bool{false, true} {
		r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: paged, ShadowSize: 128})
		p := poseCones(t, r, 3)
		// Nonadjacent characters share their first palette. The middle
		// character uses unrelated joints and its own morph record.
		p.Instances[2].Palette = p.Instances[0].Palette
		draw := func(lights int) {
			t.Helper()
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			perLight := 1
			if paged {
				perLight = 4
			}
			if got := r.ShadowCacheStats(); got.Rendered != lights*perLight || got.Reused != (3-lights)*perLight {
				t.Fatalf("paged %t, changed lights %d: %+v", paged, lights, got)
			}
		}
		draw(3)
		draw(0)
		p.Joints[1][12] = .25
		draw(2)
		p.Joints[5][12] = 1
		draw(0)
		// Coalescing the upload must not dirty the unchanged middle record.
		p.Morphs[0].Weight, p.Morphs[2].Weight = .5, -.5
		draw(2)
		// Palette ranges can also partially overlap.
		p.Palettes[2].First = 1
		p.Instances[2].Palette = 3
		draw(1)
		p.Joints[1][12] = .5
		draw(2)
		p.Instances[0].Transform[12] = 0
		draw(2)
		draw(0)
		closeAll(t, r, d)
	}
}

func TestShadowCachePoseCrowd(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, ShadowSize: 128, GPUShadowCulling: true})
	defer closeAll(t, r, d)
	p := poseCones(t, r, 768)
	check := func(n int) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		got := r.ShadowCacheStats()
		if got.Rendered != n || got.Reused != 12-n || int(r.GPUShadowStats().Layers) != n {
			t.Fatal(n, got, r.GPUShadowStats())
		}
	}
	check(12)
	for i := 0; i < len(p.Instances); i += 3 {
		p.Morphs[i].Weight = .4
	}
	check(4)
	for i := range p.Joints {
		p.Joints[i][12] = .125
	}
	check(12)
	check(0)
	// This caster was processed after the previous atlas ran out of hits.
	// Its old footprint must still be erased when it enters the next cone.
	p.Instances[767].Transform[12] = 0
	check(8)
	check(0)
}
