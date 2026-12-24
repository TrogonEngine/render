package render

import (
	"image"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestRayCoveragePixels(t *testing.T) {
	sideBySide(t)
	rayCoveragePixels(t, newStage(t, 64, 64, Config{AntiAliasing: AAOff}), false)
}

func rayCoveragePixels(t *testing.T, s *stage, hardware bool) {
	t.Helper()
	p := s.p
	p.Environment.RayTracing = true
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Sun = gfx.DirectionalLight{Color: white.Vec3(), Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true}
	wall := s.mesh(testscene.CubeMesh())
	// A single sheet casts exactly one shadow per ray. The two triangles
	// share a continuous UV map with the left half cut out.
	sheet := s.mesh(&gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Vertices: []float32{
		-1, -1, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1,
		1, -1, 0, 0, 0, 1, 1, 0, 1, 0, 0, 1,
		1, 1, 0, 0, 0, 1, 1, 1, 1, 0, 0, 1,
		-1, 1, 0, 0, 0, 1, 0, 1, 1, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
	pixels := make([]byte, 8*4*4)
	for i := 0; i < len(pixels)/4; i++ {
		if i%8 >= 4 {
			pixels[i*4+3] = 255
		}
	}
	tex, err := s.r.UploadTexture(&gfx.TextureData{Width: 8, Height: 4, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{pixels}})
	if err != nil {
		t.Fatal(err)
	}
	clear(pixels)
	material := func(desc gfx.MaterialDesc) gfx.MaterialID {
		t.Helper()
		id, err := s.r.CreateMaterial(&desc)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	cut := material(gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, AlphaCutoff: .75}, Alpha: gfx.AlphaMask, Textures: gfx.MaterialTextures{BaseColor: tex}})
	glass := material(gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}}, Alpha: gfx.AlphaBlend})
	draw := func() *image.NRGBA {
		t.Helper()
		p.Frame++
		out := s.draw()
		if !s.r.views[0].rtOn || s.r.HardwareRayQueriesActive() != hardware {
			t.Fatalf("expected ray tracing with hardware=%v", hardware)
		}
		return out
	}
	p.Instances = []gfx.Instance{
		{Mesh: wall, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, .1)), Color: white},
		{Mesh: sheet, Material: cut, Transform: mgl32.Translate3D(-2.9, 0, -3), Color: white},
	}
	mask := draw()
	lit, dark := int(mask.NRGBAAt(27, 32).R), int(mask.NRGBAAt(36, 32).R)
	// A rejected hit must continue toward the light to find the opaque backing.
	p.Instances = append(p.Instances, gfx.Instance{Mesh: sheet, Transform: mgl32.Translate3D(-3.4, 0, -2.5), Color: white})
	if blocked := int(draw().NRGBAAt(27, 32).R); lit-blocked < 100 {
		t.Fatalf("cutout hid the opaque blocker: lit %d, blocked %d", lit, blocked)
	}
	p.Instances = p.Instances[:2]
	p.Instances[1].Color[3] = .6
	faded := int(draw().NRGBAAt(36, 32).R)
	p.Instances[1].Color = white
	p.Instances[1].Material = glass
	one := int(draw().NRGBAAt(36, 32).R)
	p.Instances = append(p.Instances, gfx.Instance{Mesh: sheet, Material: glass, Transform: mgl32.Translate3D(-2.4, 0, -3.5), Color: white})
	two := int(draw().NRGBAAt(36, 32).R)
	t.Logf("cutout %d solid %d faded %d one layer %d two layers %d", lit, dark, faded, one, two)
	if lit-dark < 100 || faded-dark < 100 || faded-one < 8 || one-two < 8 || two-dark < 8 {
		t.Fatal("expected the cutout to pass sunlight and each glass layer to attenuate it")
	}

	// Place a tinted sheet and opaque backing behind the camera. Only the
	// reflection in the mirror can show both, including the opacity edit.
	p.Sun = gfx.DirectionalLight{}
	w := white.Vec3()
	p.Environment.Sky = gfx.Sky{Horizon: w, Zenith: w, Ground: w}
	mirror := material(gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Metallic: 1, Roughness: .04}})
	p.Instances = []gfx.Instance{
		{Mesh: wall, Material: mirror, Transform: mgl32.Translate3D(0, 0, -4).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
		{Mesh: sheet, Material: glass, Transform: mgl32.Translate3D(0, 0, 1), Color: mgl32.Vec4{1, 0, 0, 1}},
		{Mesh: wall, Transform: mgl32.Translate3D(0, 0, 3), Color: mgl32.Vec4{0, 0, 1, 1}},
	}
	mix := draw().NRGBAAt(32, 32)
	p.Instances[1].Color[3] = .2
	blue := draw().NRGBAAt(32, 32)
	t.Logf("reflected glass %v faded %v", mix, blue)
	if int(min(mix.R, mix.B))-int(mix.G) < 40 || int(mix.R)-int(blue.R) < 30 || blue.B <= mix.B {
		t.Fatal("expected a red and blue reflection shifting towards blue as glass fades")
	}
}
