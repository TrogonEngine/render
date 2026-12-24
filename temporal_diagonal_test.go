package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Measure moving edges at several angles and speeds. The reference is the
// area of a diagonal strip inside each pixel. Its first difference removes
// real motion from the shimmer measurement, including changes of direction.
func TestTemporalDiagonalCoverage(t *testing.T) {
	sideBySide(t)
	const w, h = 88, 72
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p := s.p
	unit := float32(4) / (w * p.Views[0].Proj[0])
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := s.mesh(standardOf(quad))
	material := s.unlit(mgl32.Vec4{.5, .5, .5, 1})
	const blades = 5
	for i := range blades * 3 {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Color: white, Material: material, MotionID: uint64(i + 1)})
	}
	type metric struct{ error, flicker, energy, ideal float64 }
	var results [3]metric
	var prior [h][w]float64
	for i := range 32 {
		p.Frame++
		var target [h][w]float64
		// Both components of velocity cross half-pixel boundaries.
		tick := float64(i) - 15
		dx := 3.3 * math.Sin(tick*.195)
		dy := 2.75 * math.Sin(tick*.23-.5)
		for row, slope := range []float64{.27, -.62, 1.03} {
			for k := range blades {
				cx, cy := float64(14+15*k)+dx, float64(12+24*row)+dy
				width := .81 + .29*float64(k)
				tr := mgl32.Scale3D(float32(width*.5)*unit, 8*unit, 1)
				tr[4] = -float32(slope) * tr[5]
				tr[12], tr[13], tr[14] = float32(cx-w/2)*unit, float32(h/2-cy)*unit, -2
				p.Instances[row*blades+k].Transform = tr
				// Sample only the interiors of the strips, away from their ends.
				// Integrate sixteen horizontal slices per pixel.
				for y := 24*row + 8; y < 24*row+16; y++ {
					for j := range 16 {
						left := cx + (float64(y)+(float64(j)+.5)/16-cy)*slope - width/2
						for x := int(left); x <= int(left+width); x++ {
							target[y][x] += max(0, min(float64(x+1), left+width)-max(float64(x), left)) / 16
						}
					}
				}
			}
		}
		img := s.draw()
		if i < 7 {
			continue
		}
		black := temporalLinear(img.NRGBAAt(0, 0).R)
		full := temporalLinear(shown(.5)) - black
		for row := range results {
			r := &results[row]
			for y := 24*row + 8; y < 24*row+16; y++ {
				for x := range w {
					c := (temporalLinear(img.NRGBAAt(x, y).R) - black) / full
					diff := c - target[y][x]
					if i >= 8 {
						r.error += math.Abs(diff)
						r.flicker += math.Abs(diff - prior[y][x])
						r.energy += c
						r.ideal += target[y][x]
					}
					prior[y][x] = diff
				}
			}
		}
	}
	var meanChange float64
	for i, r := range results {
		t.Logf("row %d error %.4f flicker %.4f energy %.4f", i, r.error/r.ideal, r.flicker/r.ideal, r.energy/r.ideal)
		meanChange += r.flicker / r.ideal / float64(len(results))
		if r.error/r.ideal > .38 || math.Abs(r.energy/r.ideal-1) > .06 {
			t.Errorf("diagonal coverage drift in row %d", i)
		}
	}
	if meanChange > .29 {
		t.Errorf("unstable diagonal coverage, mean normalized change %.4f", meanChange)
	}
}
