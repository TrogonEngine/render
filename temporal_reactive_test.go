package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// An emissive boundary moves across a stationary, coplanar surface.
// At the boundary both colours are still inside the local RGB range.
func TestTemporalReactiveEdge(t *testing.T) {
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p := s.p
	mesh := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(mesh, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	panel := s.mesh(standardOf(mesh))
	paint := defaultMaterialDesc()
	paint.Params.BaseColor = mgl32.Vec4{0, 0, 0, 1}
	dark, err := s.r.CreateMaterial(&paint)
	if err != nil {
		t.Fatal(err)
	}
	paint.Params.Emissive = mgl32.Vec3{4, .8, .05}
	lit, err := s.r.CreateMaterial(&paint)
	if err != nil {
		t.Fatal(err)
	}
	unit := float32(4) / (w * p.Views[0].Proj[0])
	for i := 0; i < 4; i++ {
		x := float32(8*i-12) * unit
		p.Instances = append(p.Instances, gfx.Instance{Mesh: panel, Color: white, Material: lit, MotionID: uint64(i + 1), Transform: mgl32.Translate3D(x, 0, -2).Mul4(mgl32.Scale3D(4*unit, .6, 1))})
	}
	draw := func() { p.Frame++; s.draw() }
	for range 10 {
		draw()
	}
	for i := range 2 {
		p.Instances[i].Material = dark
	}
	p.Frame++
	img := s.draw()
	if s.r.frame.TemporalWeight < .8 {
		t.Fatal("history disabled")
	}
	a, b := img.NRGBAAt(47, 32), img.NRGBAAt(48, 32)
	t.Log("emissive falling edge", a, b)
	if a.R > 5 || b.R < 235 {
		t.Error("emission trail", a, b)
	}
	for i := range 2 {
		p.Instances[i].Material = lit
	}
	for i := 2; i < 4; i++ {
		p.Instances[i].Material = dark
	}
	p.Frame++
	img = s.draw()
	a, b = img.NRGBAAt(47, 32), img.NRGBAAt(48, 32)
	t.Log("emissive inverted edge", a, b)
	if a.R < 235 || b.R > 5 {
		t.Error("emission trail", a, b)
	}
}
