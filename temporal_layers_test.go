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
		{"front", l.front.motion, l.front.color[i], -.125, 0, .05, 0},
		{"rear", l.back.motion, l.back.color[i], .125, 0, .025, 1},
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
	for _, id := range []gfx.TextureID{h.layers.front.color[1-h.write], h.layers.back.color[1-h.write]} {
		if pixel := layerCenter(t, s, id); pixel[3] != 0 {
			t.Fatal("covered pane retained depth", pixel)
		}
	}
}

func TestTemporalTransparentMixed(t *testing.T) {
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
			h.layers.front.color[1-h.write]: .1,
			h.layers.back.color[1-h.write]:  .1 / 3,
			h.layers.opaque[1-h.write]:      .0125,
		} {
			pixel := layerCenter(t, s, id)
			if mgl32.Abs(pixel[3]*pixel[3]-z) > .0002 {
				t.Fatalf("scale %v, depth tag %v, expected depth %v", scale, pixel, z)
			}
		}
	}
}
