package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func temporalLinear(c byte) float64 {
	v := float64(c) / 255
	if v <= .04045 {
		return v / 12.92
	}
	return math.Pow((v+.055)/1.055, 2.4)
}

// Each row moves at a different speed. Integrate the intersection of the
// projected blades with each pixel and compare against linear output.
// A blur that erases the blades or fattens them cannot pass on stability alone.
func TestTemporalMovingSilhouettes(t *testing.T) {
	sideBySide(t)
	const w, h, count = 128, 48, 9
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p := s.p
	unit := float32(4) / (w * p.Views[0].Proj[0])
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := s.mesh(standardOf(quad))
	lit := s.unlit(mgl32.Vec4{.5, .5, .5, 1})
	speeds := [...]float64{0, .23, .48, .84, 1.5}
	for i := range count * len(speeds) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: lit, Color: white, MotionID: uint64(i + 1)})
	}
	var results [len(speeds)]struct{ err, energy, ideal, trail float64 }
	for i := range 32 {
		p.Frame++
		// Reverse direction halfway through the run. Stagger the phases so
		// neighbouring blades sample different fractions of the pixel.
		span := func(row, k int) (left, width float64) {
			left = float64(12+12*k) + .085*float64(k) + speeds[row]*(float64(min(i, 31-i))-7)
			return left, 1.1 + .3*float64(k%3)
		}
		for row := range speeds {
			for k := range count {
				left, width := span(row, k)
				x := float32(left+width/2-w/2) * unit
				y := float32(h/2-6-9*row) * unit
				p.Instances[row*count+k].Transform = mgl32.Translate3D(x, y, -2).Mul4(mgl32.Scale3D(float32(width/2)*unit, 3*unit, 1))
			}
		}
		img := s.draw()
		if i < 8 {
			continue
		}
		dark := temporalLinear(img.NRGBAAt(0, h/2).R)
		full := temporalLinear(shown(.5)) - dark
		for row := range speeds {
			r := &results[row]
			for k := range count {
				left, width := span(row, k)
				for x := int(left) - 2; x <= int(left)+4; x++ {
					expected := max(0, min(float64(x+1), left+width)-max(float64(x), left))
					got := (temporalLinear(img.NRGBAAt(x, 6+9*row).R) - dark) / full
					r.err += math.Abs(got - expected)
					r.energy += got
					r.ideal += expected
					if float64(x+1) < left-.95 || float64(x) > left+width+.95 {
						r.trail = max(r.trail, math.Abs(got))
					}
				}
			}
		}
	}
	for i, r := range results {
		t.Logf("speed %.2f px/frame, coverage error %.4f, energy %.3f, trail %.4f", speeds[i], r.err/r.ideal, r.energy/r.ideal, r.trail)
		if r.err/r.ideal > .36 || math.Abs(r.energy/r.ideal-1) > .09 || r.trail > .03 {
			t.Errorf("coverage drift at %.2f pixels/frame", speeds[i])
		}
	}
	// Removing tracked objects must clear all history in one frame.
	p.Frame++
	p.Instances = nil
	img := s.draw()
	for x := range w {
		for y := range h {
			if img.NRGBAAt(x, y) != img.NRGBAAt(0, 0) {
				t.Fatalf("trail after removal at (%d, %d)", x, y)
			}
		}
	}
}
