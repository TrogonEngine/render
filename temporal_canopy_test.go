package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A pixel can alternate between two different fronds and the bright sky.
// Keep their projected speeds below .07 pixels per frame, so a large
// change in coverage cannot be explained by the movement of either leaf.
func TestTemporalCanopy(t *testing.T) {
	sideBySide(t)
	const w, h = 96, 16
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p := s.p
	p.Views[0].Clear = gfx.Color{R: .7, G: .7, B: .7, A: 1}
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := s.mesh(standardOf(quad))
	leaf := s.unlit(mgl32.Vec4{.006, .012, .006, 1})
	var prior [h][w]float64
	var sum, squares, change float64
	var jumps, samples int
	for frame := range 32 {
		p.Frame++
		p.Instances = p.Instances[:0]
		for layer, slope := range []float32{.37, -.54} {
			z := float32(2 + layer)
			unit := 2 * z / (w * p.Views[0].Proj[0])
			sway := .65 * math.Sin(.1*float64(frame)+float64(layer))
			for i := range 26 {
				x := float32(6 + 3.29*float64(i) + sway)
				width := float32(.48 + .16*float64(i%4))
				tr := mgl32.Scale3D(width*unit*.5, 7*unit, 1)
				tr[4] = -slope * tr[5]
				tr[12], tr[14] = (x-w/2)*unit, -z
				p.Instances = append(p.Instances, gfx.Instance{Color: white, Mesh: mesh, Material: leaf,
					MotionID: uint64(1 + len(p.Instances)), Transform: tr})
			}
		}
		img := s.draw()
		sky := temporalLinear(img.NRGBAAt(0, 0).R)
		if sky < .5 {
			t.Fatal("expected backlit leaves")
		}
		for y := 3; y < h-3; y++ {
			for x := 10; x < w-10; x++ {
				coverage := 1 - temporalLinear(img.NRGBAAt(x, y).R)/sky
				if frame >= 9 {
					delta := math.Abs(coverage - prior[y][x])
					change += delta
					sum += coverage
					squares += coverage * coverage
					if delta > .4 {
						jumps++
					}
					samples++
				}
				prior[y][x] = coverage
			}
		}
	}
	n := float64(samples)
	mean := sum / n
	contrast := math.Sqrt(squares/n - mean*mean)
	t.Logf("coverage %.3f contrast %.3f change %.4f large jumps %d/%d", mean, contrast, change/n, jumps, samples)
	// Each layer covers about .72/3.29 of the sky. Check projected area
	// and local contrast so that erasing or blurring the blades fails too.
	if math.Abs(mean-.39) > .04 || contrast < .20 || change/n > .025 || jumps > samples/200 {
		t.Error("unstable or blurred overlapping silhouettes")
	}
}
