package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func layeredStage(t *testing.T) *stage {
	t.Helper()
	s := newStage(t, 64, 64, Config{AntiAliasing: AATemporal, DisableRayTracing: true, NoBackgroundPrewarm: true})
	d := defaultMaterialDesc()
	d.Features = []string{"UNLIT"}
	d.Alpha = gfx.AlphaBlend
	d.Params.BaseColor = mgl32.Vec4{1, 1, 1, .5}
	pane, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	panel := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(panel, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := s.mesh(standardOf(panel))
	// Front first in packet order, rear first in sorted draw order. The
	// two panes deliberately share a single instanced motion batch.
	s.p.Instances = []gfx.Instance{
		{Mesh: mesh, Material: pane, MotionID: 11, Color: mgl32.Vec4{1, 0, 0, 1}, Transform: mgl32.Translate3D(0, 0, -2)},
		{Mesh: mesh, Material: pane, MotionID: 22, Color: mgl32.Vec4{0, 1, 0, 1}, Transform: mgl32.Translate3D(0, 0, -4)},
		{Mesh: mesh, Material: s.unlit(mgl32.Vec4{0, 0, 1, 1}), MotionID: 33, Color: white, Transform: mgl32.Translate3D(0, 0, -8).Mul4(mgl32.Scale3D(8, 8, 1))},
	}
	return s
}

func layerCenter(t *testing.T, s *stage, id gfx.TextureID) mgl32.Vec4 {
	t.Helper()
	raw := make([]byte, s.w*s.h*8)
	if id == 0 {
		t.Fatal("missing layer target")
	}
	if err := s.r.dev.ReadTextureRegion(id, uint32(s.w), uint32(s.h), raw); err != nil {
		t.Fatal(err)
	}
	p := raw[(s.h/2*s.w+s.w/2)*8:]
	return mgl32.Vec4{halfValue(p), halfValue(p[2:]), halfValue(p[4:]), halfValue(p[6:])}
}

func TestTemporalTransparentLayers(t *testing.T) {
	s := layeredStage(t)
	for range 3 {
		s.p.Frame++
		s.draw()
	}
	// The front moves right, the rear left, and the opaque surface upward.
	p := s.p
	p.Instances[0].Transform[12] = .25 / p.Views[0].Proj[0]
	p.Instances[1].Transform[12] = -.5 / p.Views[0].Proj[0]
	p.Instances[2].Transform[13] = .8 / p.Views[0].Proj[5]
	p.Frame++
	img := s.draw()
	h := &s.r.views[0].taa
	l := &h.layers
	i := 1 - h.write
	if l.last != 2 {
		t.Fatalf("got %d transparent layers", l.last)
	}
	for _, tc := range []struct {
		name            string
		motion, history gfx.TextureID
		dx, dy, depth   float32
		channel         int
	}{
		{"front", l.panes[1].motion, l.panes[1].color[i], -.125, 0, .05, 0},
		{"rear", l.panes[0].motion, l.panes[0].color[i], .125, 0, .025, 1},
		{"solid", l.solid, l.opaque[i], 0, -.1, .0125, 2},
	} {
		v := layerCenter(t, s, tc.motion)
		c := layerCenter(t, s, tc.history)
		t.Log(tc.name, v, c)
		if mgl32.Abs(v[0]-tc.dx) > .001 || mgl32.Abs(v[1]-tc.dy) > .001 || mgl32.Abs(v[2]-tc.depth) > .0001 {
			t.Errorf("%s motion and expected depth %v", tc.name, v)
		}
		if mgl32.Abs(c[3]*c[3]-tc.depth) > .0001 || c[tc.channel] < .4 {
			t.Errorf("%s isolated colour and depth %v", tc.name, c)
		}
	}
	wantPixel(t, "recomposed panes", img, 32, 32, mgl32.Vec3{.5, .25, .25})
}

func TestTemporalTransparentTransitions(t *testing.T) {
	sideBySide(t)
	s := layeredStage(t)
	p := s.p
	front, rear, wall := p.Instances[0], p.Instances[1], p.Instances[2]
	draw := func(count int, color mgl32.Vec3, objects ...gfx.Instance) {
		t.Helper()
		p.Instances = objects
		p.Frame++
		img := s.draw()
		h := &s.r.views[0].taa
		if h.layers.last != count {
			t.Fatalf("frame %d: %d layers, want %d", p.Frame, h.layers.last, count)
		}
		wantPixel(t, "layer change", img, 32, 32, color)
	}
	blue := mgl32.Vec3{0, 0, 1}
	draw(0, blue, wall)
	h := &s.r.views[0].taa
	if h.layers.solid != 0 {
		t.Fatal("opaque-only view allocated extra history")
	}
	draw(2, mgl32.Vec3{.5, .25, .25}, front, rear, wall)
	draw(1, mgl32.Vec3{0, .5, .5}, rear, wall)
	draw(0, blue, wall)
	if h.frames[1-h.write].sources.TaaPrevious != h.layers.opaque[h.write] {
		t.Fatal("removed pane left composite history on opaque surface")
	}
	p.Views[0].Lens.Cut = true
	draw(2, mgl32.Vec3{.5, .25, .25}, rear, front, wall)
	p.Views[0].Lens.Cut = false
	wall.Transform[14] = -1
	draw(2, blue, rear, front, wall)
	for _, id := range []gfx.TextureID{h.layers.panes[1].color[1-h.write], h.layers.panes[0].color[1-h.write]} {
		if pixel := layerCenter(t, s, id); pixel[3] != 0 {
			t.Fatal("covered pane retained depth", pixel)
		}
	}
}

func TestTemporalTransparentMixed(t *testing.T) {
	sideBySide(t)
	s := layeredStage(t)
	if s.r.dev.Caps().Backend != gfx.BackendSoftware {
		if err := s.r.SetAntiAliasing(AATemporal4x); err != nil {
			t.Fatal(err)
		}
	}
	// Two particles share a motion run, but only one is behind the front
	// pane. Packet order deliberately differs from sorted draw order.
	s.p.Billboards = []gfx.Billboard{
		{MotionID: 1, Position: mgl32.Vec3{0, 0, -1}, HalfSize: mgl32.Vec2{.15, .15}, Color: mgl32.Vec4{1, 0, 1, .5}},
		{MotionID: 2, Position: mgl32.Vec3{0, 0, -3}, HalfSize: mgl32.Vec2{.45, .45}, Color: mgl32.Vec4{0, 1, 1, .5}},
	}
	for _, scale := range []float32{1, .5} {
		if err := s.r.SetResolutionScale(scale); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			s.p.Frame++
			s.draw()
		}
		h := &s.r.views[0].taa
		if h.layers.last != 2 {
			t.Fatalf("lost pane separation at scale %v", scale)
		}
		for id, z := range map[gfx.TextureID]float32{
			h.layers.panes[1].color[1-h.write]: .1,
			h.layers.panes[0].color[1-h.write]: .1 / 3,
			h.layers.opaque[1-h.write]:         .0125,
		} {
			pixel := layerCenter(t, s, id)
			if mgl32.Abs(pixel[3]*pixel[3]-z) > .0002 {
				t.Fatalf("scale %v, depth tag %v, expected depth %v", scale, pixel, z)
			}
		}
	}
}

// Keep one material, mesh and instance batch. The packet starts with
// the closest pane so neither drawing nor motion can rely on packet order.
func paneStack(s *stage) ([]gfx.Instance, gfx.Instance) {
	colors := []mgl32.Vec4{
		{1, 0, 0, 1}, {0, 1, 0, 1}, {0, 0, 1, 1}, {1, 1, 0, 1}, {0, 1, 1, 1}, {1, 0, 1, 1},
	}
	panes := make([]gfx.Instance, len(colors))
	for i, c := range colors {
		panes[i] = s.p.Instances[0]
		panes[i].MotionID = uint64(i + 1)
		panes[i].Transform = mgl32.Translate3D(0, 0, -float32(i+2))
		panes[i].Color = c
	}
	return panes, s.p.Instances[2]
}

func TestTemporalTransparentFourLayers(t *testing.T) {
	sideBySide(t)
	s := layeredStage(t)
	p := s.p
	panes, wall := paneStack(s)
	p.Instances = append(panes[:4:4], wall)
	for range 3 {
		p.Frame++
		s.draw()
	}
	// Independent displacement vectors and an interleaved packet shuffle.
	offsets := [4]mgl32.Vec2{{.125, 0}, {-.0625, 0}, {0, .0625}, {0, -.125}}
	for i, v := range offsets {
		z := float32(i + 2)
		p.Instances[i].Transform[12] = v[0] * z / p.Views[0].Proj[0]
		p.Instances[i].Transform[13] = v[1] * z / p.Views[0].Proj[5]
	}
	p.Instances[0], p.Instances[2] = p.Instances[2], p.Instances[0]
	p.Frame++
	img := s.draw()
	h := &s.r.views[0].taa
	l := &h.layers
	if l.last != 4 {
		t.Fatalf("got %d transparent histories", l.last)
	}
	// Uniform unlit panes give an analytical reference for every signed
	// contribution in display space, including the nonlinear tone curve.
	tone := func(x float32) float32 { return x * (2.51*x + .03) / (x*(2.43*x+.59) + .14) }
	scene := mgl32.Vec3{0, 0, 1}
	for layer := range 4 {
		i := 3 - layer
		z := .1 / float32(i+2)
		surface := l.panes[layer]
		v := layerCenter(t, s, surface.motion)
		c := layerCenter(t, s, surface.color[1-h.write])
		t.Logf("layer %d motion %v contribution %v", i, v, c)
		if surface.previous != panes[i].MotionID || mgl32.Abs(v[0]+offsets[i][0]) > .001 || mgl32.Abs(v[1]+offsets[i][1]) > .001 || mgl32.Abs(v[2]-z) > .0001 || mgl32.Abs(c[3]*c[3]-z) > .0001 {
			t.Errorf("layer %d incorrect motion or depth", i)
		}
		above := scene.Add(panes[i].Color.Vec3()).Mul(.5)
		for channel := range 3 {
			want := tone(above[channel]) - .5*tone(scene[channel])
			if mgl32.Abs(c[channel]-want) > .003 {
				t.Errorf("layer %d channel %d got %f want %f", i, channel, c[channel], want)
			}
		}
		scene = above
	}
	wantPixel(t, "recomposed four panes", img, 32, 32, scene)
	velocity := layerCenter(t, s, h.velocity)
	if mgl32.Abs(velocity[0]+.015625) > .001 || mgl32.Abs(velocity[1]-.015625) > .001 || mgl32.Abs(velocity[2]-.05) > .0001 || mgl32.Abs(velocity[3]*velocity[3]-.05) > .0001 {
		t.Fatal("combined shutter vector or foremost depth", velocity)
	}

	// The wall hides only the two far panes. Their previous colour and
	// depth must disappear without discarding either layer in front.
	p.Instances[4].Transform[14] = -3.5
	p.Frame++
	img = s.draw()
	wantPixel(t, "partially occluded stack", img, 32, 32, mgl32.Vec3{.5, .25, .25})
	for i := range 4 {
		tag := layerCenter(t, s, l.panes[i].color[1-h.write])[3]
		if (tag > 0) != (i >= 2) {
			t.Fatalf("layer %d occluded depth tag %f", i, tag)
		}
	}

	// The mutable transmission snapshot is refreshed between refracting
	// panes. Temporal captures must stay immutable across those refreshes.
	white := mgl32.Vec4{1, 1, 1, 1}
	glass := s.surface(gfx.MaterialParams{BaseColor: white, GlassIOR: 1.5, Thickness: .5, Absorption: mgl32.Vec3{1, 0, 0}})
	wall.Material = s.unlit(white)
	for i := range panes {
		panes[i].Material, panes[i].Color = glass, white
	}
	var previous uint8
	for _, n := range []int{1, 3, 4} {
		p.Instances = append(panes[:n:n], wall)
		p.Views[0].Lens.Cut = n == 1
		p.Frame++
		pixel := s.draw().NRGBAAt(32, 32)
		if pixel.G < 180 || (n > 1 && int(previous)-int(pixel.R) < 10) {
			t.Fatalf("%d refracting panes lost cumulative absorption: %v after red %d", n, pixel, previous)
		}
		previous = pixel.R
		for i := range n {
			tag := layerCenter(t, s, h.layers.panes[i].color[1-h.write])[3]
			if mgl32.Abs(tag*tag-.1/float32(n+1-i)) > .0001 {
				t.Errorf("%d refracting panes, incorrect tag %v on layer %d", n, tag, i)
			}
		}
	}
}

func TestTemporalTransparentLayerLimit(t *testing.T) {
	s := layeredStage(t)
	panes, wall := paneStack(s)
	p := s.p
	peak := 0
	for _, n := range []int{1, 2, 3, 4, 5, 6, 3, 1, 4, 0, 3} {
		p.Instances = append(panes[:n:n], wall)
		p.Frame++
		img := s.draw()
		h := &s.r.views[0].taa
		l := &h.layers
		want := min(n, 4)
		if l.last != want {
			t.Fatalf("%d panes got %d layers", n, l.last)
		}
		peak = max(peak, want)
		for i, surface := range l.panes {
			allocated := i < peak
			for _, id := range []gfx.TextureID{surface.motion, surface.weights, surface.below.hdr, surface.color[0], surface.color[1]} {
				if (id != 0) != allocated {
					t.Fatalf("%d panes, allocation mismatch in layer %d", n, i)
				}
			}
			if i >= want {
				continue
			}
			// Even with six contributors only the backmost group is
			// shared. It retains the nearest of those rear depth tags.
			c := layerCenter(t, s, surface.color[1-h.write])
			z := .1 / float32(want+1-i)
			if mgl32.Abs(c[3]*c[3]-z) > .0001 {
				t.Fatalf("%d panes layer %d tag %v, want Z %v", n, i, c[3], z)
			}
		}
		seen := map[string]int{}
		for _, pass := range s.r.cmds.Passes {
			seen[pass.Label]++
		}
		for _, label := range []string{"taa.snapshot", "taa.grade", "taa.pane"} {
			if seen[label] != want {
				t.Fatalf("%d panes: %d %s passes", n, seen[label], label)
			}
		}
		for _, label := range []string{"motion.merge", "taa.compose"} {
			if seen[label] != min(1, want) {
				t.Fatalf("%d panes: %d %s passes", n, seen[label], label)
			}
		}
		scene := mgl32.Vec3{0, 0, 1}
		for i := n - 1; i >= 0; i-- {
			scene = scene.Add(panes[i].Color.Vec3()).Mul(.5)
		}
		wantPixel(t, "bounded stack", img, 32, 32, scene)
	}
}

func TestTemporalTransparentMixedOverflow(t *testing.T) {
	sideBySide(t)
	s := layeredStage(t)
	panes, wall := paneStack(s)
	p := s.p
	p.Instances = append(panes, wall)
	// All four particles share one motion run. The rearmost particle
	// starts between panes in the overflow group and moves ahead of them.
	for i, z := range []float32{1, 2.75, 3.75, 5.5} {
		p.Billboards = append(p.Billboards, gfx.Billboard{MotionID: uint64(i + 1), Position: mgl32.Vec3{0, 0, -z}, HalfSize: mgl32.Vec2{.6, .6}, Color: mgl32.Vec4{1, 0, 1, .5}})
	}
	for _, z := range []float32{5.5, 4.5} {
		p.Billboards[3].Position[2] = -z
		p.Frame++
		s.draw()
		h := &s.r.views[0].taa
		if h.layers.last != 4 {
			t.Fatalf("mixed layer count %d", h.layers.last)
		}
		for i, near := range []float32{min(5, z), 3.75, 2.75, 1} {
			pixel := layerCenter(t, s, h.layers.panes[i].color[1-h.write])
			if mgl32.Abs(pixel[3]*pixel[3]-.1/near) > .0001 {
				t.Errorf("particle at %v, layer %d tag %v, want Z %v", z, i, pixel[3], .1/near)
			}
		}
	}
}
