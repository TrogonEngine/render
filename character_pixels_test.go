package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestCharacterMaterialValidation(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	for _, desc := range []gfx.MaterialDesc{
		{Features: []string{"UNLIT"}, Params: gfx.MaterialParams{Optics: gfx.MaterialOptics{Strand: true}}},
		{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{GlassIOR: 1.376, Optics: gfx.MaterialOptics{IrisDepth: .18}}},
		{Params: gfx.MaterialParams{Optics: gfx.MaterialOptics{IrisDepth: .18, Strand: true}}},
	} {
		if _, err := r.CreateMaterial(&desc); err == nil {
			t.Fatalf("accepted incompatible character optics %+v", desc)
		}
	}
}

func characterStage(t *testing.T) *stage {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if testing.Short() || !backend.DesktopCompute() {
		t.Skip("requires a desktop GPU")
	}
	s := newStage(t, 128, 128, Config{DisableRayTracing: true, NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	caps := s.r.dev.Caps()
	if caps.Backend != backend {
		t.Fatalf("requested %s but opened %s", backend, caps.String())
	}
	t.Log(caps.String())
	return s
}

func TestSkinDiffusion(t *testing.T) {
	s := characterStage(t)
	white := mgl32.Vec4{1, 1, 1, 1}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: white.Vec3().Mul(.6)}
	p := gfx.MaterialParams{BaseColor: white, Optics: gfx.MaterialOptics{UseDielectricF0: true}, Thickness: .2, Subsurface: mgl32.Vec3{.004, 0, 0}, Roughness: .5}
	quad := s.mesh(testscene.QuadMesh())
	panel := func(x, z float32, color mgl32.Vec4, mat gfx.MaterialID) gfx.Instance {
		return gfx.Instance{Mesh: quad, Material: mat, Color: color, Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)).Mul4(mgl32.Scale3D(.2, 1, .2))}
	}
	red := s.surface(p)
	s.p.Instances = []gfx.Instance{panel(-.2, -.2, white, red), panel(.2, -.2, mgl32.Vec4{.015, .015, .015, 1}, red)}
	clear := s.draw().NRGBAAt(65, 64)
	s.p.Views[0].Lens.SkinDiffusion = true
	warm := s.draw().NRGBAAt(65, 64)
	p.Subsurface = mgl32.Vec3{0, 0, .004}
	blue := s.surface(p)
	s.p.Instances[1].Material = blue
	boundary := s.draw().NRGBAAt(65, 64)
	s.p.Instances[0].Material = blue
	cool := s.draw().NRGBAAt(65, 64)
	s.p.Instances[0] = panel(-.2, -.4, white, blue)
	far := s.draw().NRGBAAt(65, 64)
	p.BaseColor = mgl32.Vec4{0, 0, 0, 1}
	p.Emissive = white.Vec3()
	s.p.Instances[0] = panel(-.2, -.2, white, s.surface(p))
	emitted := s.draw().NRGBAAt(65, 64)
	t.Log("local, red, different profiles, blue, depth edge, emitter", clear, warm, boundary, cool, far, emitted)
	if int(warm.R)-int(clear.R) < 12 || int(cool.B)-int(clear.B) < 12 || warm.B != clear.B || cool.R != clear.R || warm.G != clear.G {
		t.Fatal("scattering distances did not independently control the channels")
	}
	if boundary != clear || far != clear || emitted != clear {
		t.Fatal("diffusion crossed another profile, a depth edge or an emissive highlight")
	}
}

func TestCharacterOptics(t *testing.T) {
	s := characterStage(t)
	quad := gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}}
	for _, v := range [][2]float32{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
		quad.Vertices = append(quad.Vertices, v[0], v[1], 0, 0, 0, 1, (v[0]+1)/2, (1-v[1])/2, 1, 0, 0, -1)
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	transform := mgl32.Translate3D(0, 0, -2)
	original := s.mesh(&quad)
	s.p.Instances = []gfx.Instance{{Mesh: original, Transform: transform, Color: white}}
	mat := gfx.MaterialParams{BaseColor: mgl32.Vec4{.24, .08, .02, 1}, Roughness: .35}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, 1}, Color: white.Vec3().Mul(.4)}
	s.p.Instances[0].Material = s.surface(mat)
	plain := s.draw().NRGBAAt(64, 64)
	mat.Optics.Strand = true
	s.p.Instances[0].Material = s.surface(mat)
	back := s.draw().NRGBAAt(64, 64)
	s.p.Sun.Direction = mgl32.Vec3{.8, 0, .6}
	along := s.draw().NRGBAAt(64, 64)
	s.p.Instances[0].Transform = transform.Mul4(mgl32.HomogRotate3DZ(math.Pi / 2))
	across := s.draw().NRGBAAt(64, 64)
	// Mimic independent joint translations bending the guide. Retain
	// the original tangent in the vertices so only the deformed UV
	// derivative can recover the new strand axis.
	for i := 0; i < len(quad.Vertices); i += gfx.MeshFullVertexFloats {
		quad.Vertices[i], quad.Vertices[i+1] = -quad.Vertices[i+1], quad.Vertices[i]
	}
	s.p.Instances[0].Mesh = s.mesh(&quad)
	s.p.Instances[0].Transform = transform
	bent := s.draw().NRGBAAt(64, 64)
	s.p.Instances[0].Mesh = original
	s.p.Sun.Color = mgl32.Vec3{}
	s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{0, 0, -2.5}, Color: white.Vec3(), Intensity: .1, Range: 4}}
	point := s.draw().NRGBAAt(64, 64)
	t.Log("ordinary, through fibre, along, across, bent, local point", plain, back, along, across, bent, point)
	if int(back.R)-int(plain.R) < 55 || int(across.R)-int(along.R) < 30 || math.Abs(float64(across.R)-float64(bent.R)) > 3 || point.R < 60 || back.R <= back.B {
		t.Fatal("strand response ignored pigment, tangent or backlighting")
	}
	s.p.Lights = nil
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: white.Vec3()}
	s.p.Instances[0].Transform = transform.Mul4(mgl32.HomogRotate3DY(.65))
	texture := make([]byte, 32*4)
	for j := range 32 {
		texture[j*4+3] = 255
		if j >= 16 {
			texture[j*4+2] = 255
		}
	}
	id, err := s.r.UploadTexture(&gfx.TextureData{Width: 32, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{texture}})
	if err != nil {
		t.Fatal(err)
	}
	iris := func(depth float32) uint8 {
		d := gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Roughness: .5, Optics: gfx.MaterialOptics{IrisDepth: depth, UseDielectricF0: true}}, Textures: gfx.MaterialTextures{BaseColor: id}}
		m, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances[0].Material = m
		return s.draw().NRGBAAt(60, 64).B
	}
	flat, recessed := iris(0), iris(.18)
	s.p.Instances[0].Transform = transform
	headOn := iris(.18)
	t.Log("flat, recessed, head on", flat, recessed, headOn)
	if int(recessed)-int(max(flat, headOn)) < 80 {
		t.Fatal("iris failed to shift with view angle")
	}
}
