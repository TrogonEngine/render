package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A flat surface with painted stripes. Both colours have the same depth,
// so no silhouette motion vector can help the camera reprojection.
func TestTemporalPan(t *testing.T) {
	sideBySide(t)
	widths := [...]float64{2, 3, 5, 9}
	// One scanline per pattern plus space for temporal and presentation filters.
	const band = 8
	const w, h = 128, band * len(widths)
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p := s.p
	unit := float32(4) / (w * p.Views[0].Proj[0])
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	panel := s.mesh(standardOf(quad))
	dark := s.unlit(mgl32.Vec4{0, 0, 0, 1})
	lit := s.unlit(mgl32.Vec4{.5, .5, .5, 1})
	for row, width := range widths {
		for k := -6; k < 6+int(w/width); k++ {
			x := float32((float64(k)+.5)*width-w*.5) * unit
			y := float32(h/2-band/2-row*band) * unit
			tr := mgl32.Translate3D(x, y, -2).Mul4(mgl32.Scale3D(float32(width*.5)*unit, (band/2)*unit, 1))
			mat := lit
			if k%2 != 0 {
				mat = dark
			}
			p.Instances = append(p.Instances, gfx.Instance{Mesh: panel, Color: white, Material: mat, Transform: tr})
		}
	}
	full := temporalLinear(shown(.5))
	for _, speed := range []float64{.23, .5, 1.45, 2.81} {
		var prior [len(widths)][w]float64
		type metric struct{ err, change, contrast, ideal, count float64 }
		var stats [len(widths)]metric
		for i := range 32 {
			p.Frame++
			// Reverse halfway through. Cut between speeds to isolate each run.
			offset := speed*(float64(min(i, 31-i))-7) + .125
			p.Views[0].Lens.Cut = i == 0
			p.Views[0].View = mgl32.Translate3D(float32(offset)*unit, 0, 0)
			im := s.draw()
			if i < 7 {
				continue
			}
			for row, width := range widths {
				r := &stats[row]
				for x := 24; x < w-24; x++ {
					// A pixel contains at most one boundary. Integrate its
					// lit fraction, including partial coverage at both edges.
					left := float64(x) - offset
					k := math.Floor(left / width)
					target := min((k+1)*width-left, 1)
					if int(k)%2 != 0 {
						target = 1 - target
					}
					c := temporalLinear(im.NRGBAAt(x, band/2+row*band).R) / full
					err := c - target
					if i >= 8 {
						r.err += math.Abs(err)
						r.change += math.Abs(err - prior[row][x])
						r.contrast += math.Abs(c - .5)
						r.ideal += math.Abs(target - .5)
						r.count++
					}
					prior[row][x] = err
				}
			}
		}
		for j, r := range stats {
			errorPerPixel, change, contrast := r.err/r.count, r.change/r.count, r.contrast/r.ideal
			t.Logf("%.2f px/frame, %.0f px stripes, error %.4f change %.4f contrast %.3f", speed, widths[j], errorPerPixel, change, contrast)
			// Compare error per boundary so wide stripes cannot hide blur
			// behind their larger number of flat interior pixels.
			if errorPerPixel*widths[j] > .35 || change*widths[j] > .42 || math.Abs(contrast-1) > .25 {
				t.Errorf("unstable stripe reconstruction at %.2f px/frame, width %.0f", speed, widths[j])
			}
		}
	}
}

// A smoothly varying diagonal texture also exercises both components of
// reprojection. Its contrast should survive without overshooting the input.
func TestTemporalPanTexture(t *testing.T) {
	sideBySide(t)
	const w, h = 104, 68
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p := s.p
	unit := float32(4) / (w * p.Views[0].Proj[0])
	white := mgl32.Vec4{1, 1, 1, 1}
	wave := func(turn float64) float32 { return float32(.24 + .08*math.Cos(turn*2*math.Pi)) }
	pix := make([]byte, 64*4)
	for x := range 64 {
		c := byte(255*wave((float64(x)+.5)/64) + .5)
		pix[4*x], pix[4*x+1], pix[4*x+2], pix[4*x+3] = c, c, c, 255
	}
	tex, err := s.r.UploadTexture(&gfx.TextureData{Width: 64, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pix}})
	if err != nil {
		t.Fatal(err)
	}
	desc := defaultMaterialDesc()
	desc.Features = []string{"UNLIT"}
	desc.Textures.BaseColor = tex
	mat, err := s.r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	m := standardOf(quad)
	// The panel covers twice the viewport in each axis. Each period
	// spans six pixels horizontally and eight vertically.
	for i := range 4 {
		v := m.Vertices[i*gfx.MeshFullVertexFloats:]
		v[6] = v[0]*w/6 - v[1]*h/8
	}
	tr := mgl32.Translate3D(0, 0, -2).Mul4(mgl32.Scale3D(w*unit, h*unit, 1))
	p.Instances = []gfx.Instance{{Mesh: s.mesh(m), Material: mat, Color: white, Transform: tr}}
	var energy, ideal, delta float64
	center := float64(shown(.24))
	for i := range 32 {
		p.Frame++
		dx, dy := .47*float64(i), .36*float64(i)
		p.Views[0].View = mgl32.Translate3D(float32(dx)*unit, -float32(dy)*unit, 0)
		im := s.draw()
		if i < 8 {
			continue
		}
		for y := 10; y < h-10; y++ {
			for x := 10; x < w-10; x++ {
				phase := (float64(x-w/2)+.5-dx)/6 + (float64(y-h/2)+.5-dy)/8
				target := float64(shown(wave(phase)))
				got := float64(im.NRGBAAt(x, y).R)
				energy += (got - center) * (got - center)
				ideal += (target - center) * (target - center)
				delta += (got - target) * (got - target)
			}
		}
	}
	rms, contrast := math.Sqrt(delta/ideal), math.Sqrt(energy/ideal)
	t.Logf("diagonal normalized RMS %.3f, contrast %.3f", rms, contrast)
	if rms > .20 || math.Abs(contrast-1) > .15 {
		t.Error("lost texture detail or introduced ringing during the pan")
	}
}
