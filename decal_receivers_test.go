package render

import (
	"bytes"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestDecalReceivers(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	white := mgl32.Vec4{1, 1, 1, 1}
	floor, red := mgl32.Vec3{.5, .5, .5}, mgl32.Vec3{.9, 0, 0}
	box, mat := s.mesh(solid()), s.unlit(floor.Vec4(1))
	// A step occludes part of the floor. Both share one mesh and material.
	s.p.Instances = []gfx.Instance{
		{Mesh: box, Material: mat, Color: white, Transform: mgl32.Translate3D(-2, -1, -2).Mul4(mgl32.Scale3D(4, 1, 4))},
		{Mesh: box, Material: mat, Color: white, MotionID: 1, Transform: mgl32.Translate3D(.5, 0, -.5)},
	}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 10, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.45, 1, .1)
	s.p.Decals = []gfx.Decal{{Transform: mgl32.HomogRotate3DX(-math.Pi / 2).Mul4(mgl32.Scale3D(4, 4, 4)), Material: s.unlit(red.Vec4(1)), Color: white}}
	before := s.draw()
	wantPixel(t, "unrestricted step", before, 48, 32, red)
	if s.r.views[0].receivers.depth != 0 {
		t.Fatal("default projection allocated receiver depth")
	}

	filter := DecalFilter{
		Receiver:  func(view int, i gfx.Instance) bool { return view == 0 && i.MotionID != 1 },
		Projector: func(d gfx.Decal) bool { return d.Order == 0 },
	}
	if err := s.r.SetDecalFilter(filter); err != nil {
		t.Fatal(err)
	}
	img := s.draw()
	wantPixel(t, "floor", img, 16, 32, red)
	wantPixel(t, "excluded step occludes floor", img, 48, 32, floor)
	s.p.Decals[0].Order = 1
	wantPixel(t, "unfiltered projector", s.draw(), 48, 32, red)
	s.p.Decals[0].Order = 0

	// Rebuild the view, reverse the selection within the batch and filter
	// every projector. A missing receiver must not inherit stale depth.
	filter.Projector = nil
	filter.Receiver = func(_ int, i gfx.Instance) bool { return i.MotionID == 1 }
	if err := s.r.SetDecalFilter(filter); err != nil {
		t.Fatal(err)
	}
	s.w, s.h = 128, 128
	s.p.Views[0].Width, s.p.Views[0].Height = 128, 128
	img = s.draw()
	wantPixel(t, "excluded floor", img, 32, 64, floor)
	wantPixel(t, "selected step", img, 96, 64, red)
	s.w, s.h = 64, 64
	s.p.Views[0].Width, s.p.Views[0].Height = 64, 64
	if err := s.r.SetDecalFilter(DecalFilter{}); err != nil {
		t.Fatal(err)
	}
	if s.r.views[0].receivers != (receiverTargets{}) || !bytes.Equal(before.Pix, s.draw().Pix) {
		t.Fatal("clearing the filter must retire its targets and restore the image")
	}
}

// Two projectors share one material and one draw. Only one uses its RGB.
func TestDecalChannels(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	white := mgl32.Vec4{1, 1, 1, 1}
	red := mgl32.Vec3{.9, 0, 0}
	s.p.Instances = []gfx.Instance{
		{Mesh: s.mesh(solid()), Material: s.unlit(white), Color: white, Transform: mgl32.Translate3D(-2, -1, -2).Mul4(mgl32.Scale3D(4, 1, 4))},
	}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 10, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.45, 1, .1)
	id := s.unlit(red.Vec4(1))
	for _, x := range []float32{-1, 1} {
		tr := mgl32.Translate3D(x, 0, 0).Mul4(mgl32.HomogRotate3DX(-math.Pi / 2)).Mul4(mgl32.Scale3D(2, 4, 1))
		s.p.Decals = append(s.p.Decals, gfx.Decal{Transform: tr, Material: id, Color: white})
	}
	before := s.draw()
	if err := s.r.SetDecalChannels(func(d gfx.Decal) DecalChannels {
		if d.Transform[12] > 0 {
			return DecalAll &^ (DecalBaseColor | DecalEmissive)
		}
		return DecalAll
	}); err != nil {
		t.Fatal(err)
	}
	after := s.draw()
	wantPixel(t, "color on", after, 16, 32, red)
	wantPixel(t, "color off", after, 48, 32, white.Vec3())
	if err := s.r.SetDecalChannels(nil); err != nil || !bytes.Equal(before.Pix, s.draw().Pix) {
		t.Fatal("reset", err)
	}
	glow, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Emissive: red, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Decals[0].Material = glow
	on := s.draw()
	if err := s.r.SetDecalChannels(func(gfx.Decal) DecalChannels { return DecalAll &^ DecalEmissive }); err != nil {
		t.Fatal(err)
	}
	off := s.draw()
	if on.NRGBAAt(16, 32).R <= off.NRGBAAt(16, 32).R {
		t.Fatal("emission mask had no effect")
	}
}
