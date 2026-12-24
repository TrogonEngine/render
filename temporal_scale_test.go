package render

import (
	"bytes"
	"image"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestTemporalReconstruction(t *testing.T) {
	sideBySide(t)
	const w, h = 128, 80
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	mesh := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(mesh, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	panel := s.mesh(standardOf(mesh))
	paint := s.unlit(mgl32.Vec4{.5, .5, .5, 1})
	unit := float32(4) / (w * p.Views[0].Proj[0])
	// Three-pixel bars exercise both phases of the half-resolution grid.
	for left := 12; left < 113; left += 7 {
		x := unit * (float32(left) + 1.5 - w*.5)
		p.Instances = append(p.Instances, gfx.Instance{Mesh: panel, Material: paint, MotionID: uint64(left), Transform: mgl32.Translate3D(x, 0, -2).Mul4(mgl32.Scale3D(1.5*unit, .7, 1)), Color: white})
	}
	draw := func() *image.NRGBA { p.Frame++; return s.draw() }
	ref := draw()
	mae := func(img *image.NRGBA) float64 {
		var sum float64
		for y := 24; y < 56; y++ {
			for x := 8; x < 120; x++ {
				i := img.PixOffset(x, y)
				sum += math.Abs(float64(img.Pix[i]) - float64(ref.Pix[i]))
			}
		}
		return sum / (32 * 112)
	}
	for _, scale := range []float32{.5, .75, 1} {
		if err := r.SetResolutionScale(scale); err != nil {
			t.Fatal(err)
		}
		cold := draw()
		if r.frame.TemporalWeight != 0 {
			t.Fatal("stale history after scale change", scale)
		}
		if scale == 1 {
			if !bytes.Equal(ref.Pix, cold.Pix) {
				t.Fatal("native capture failed to recover")
			}
			break
		}
		if r.frame.TemporalUpscale == 0 || r.Stats().InternalWidth != uint32(w*scale) {
			t.Fatal("not reconstructing at requested scale")
		}
		var warm *image.NRGBA
		for range 16 {
			warm = draw()
		}
		a, b := mae(cold), mae(warm)
		t.Logf("scale %.2f mean absolute error against native %.2f -> %.2f", scale, a, b)
		if b >= a || a < 1 {
			t.Errorf("reconstruction lost detail at scale %.2f", scale)
		}
		p.Views[0].Lens.Cut = true
		if cut := draw(); !bytes.Equal(cut.Pix, cold.Pix) {
			t.Fatal("cut retained scaled history")
		}
		p.Views[0].Lens.Cut = false
		draw()
		p.Views[0].View = mgl32.Translate3D(16, 0, 0)
		gone := draw()
		if r.frame.TemporalWeight != 0 {
			t.Fatal("teleport retained temporal history")
		}
		for i := 0; i < len(gone.Pix); i += 4 {
			if gone.Pix[i] > 2 {
				t.Fatal("trail after teleport", i)
			}
		}
		p.Views[0].View = mgl32.Ident4()
	}
}
