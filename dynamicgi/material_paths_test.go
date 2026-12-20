package dynamicgi

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A sample at (x,y) hits UV (x-1,y), so every lookup exercises wrapping.
func probeSheet(material gfx.MaterialID, z float32) gfx.Instance {
	return gfx.Instance{Mesh: 2, Material: material, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, z)}
}

func sheetScene() (gfx.FramePacket, Sources) {
	_, src := room()
	src.Meshes[2] = &gfx.MeshData{
		Format: gfx.MeshPosNormalUVTangent,
		Vertices: []float32{
			0, 0, 0, 0, 0, 1, -1, 0, 1, 0, 0, 1,
			2, 0, 0, 0, 0, 1, 1, 0, 1, 0, 0, 1,
			0, 2, 0, 0, 0, 1, -1, 2, 1, 0, 0, 1,
		},
		Indices: []uint32{0, 1, 2},
	}
	src.Materials[1] = &gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}}}
	src.Textures = make(map[gfx.TextureID]*gfx.TextureData)
	return gfx.FramePacket{Instances: []gfx.Instance{probeSheet(1, 0)}}, src
}

func sheetMap(w, h uint32, pixels ...byte) *gfx.TextureData {
	return &gfx.TextureData{Width: w, Height: h, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pixels}}
}

func checkSheet(t *testing.T, s *Scene, x, y, z float32, want vec) {
	t.Helper()
	got := s.trace(vec{x, y, z}, vec{0, 0, -1}, 0)
	if !got.ApproxEqualThreshold(want, 1e-5) {
		t.Fatalf("probe at (%g, %g, %g) got %v, want %v", x, y, z, got, want)
	}
}

func TestSheetTexturedBounce(t *testing.T) {
	p, src := sheetScene()
	// The room emits one unit in every direction. The second hit must
	// contribute exactly the sheet's textured diffuse reflectance.
	p.Instances = append(p.Instances, gfx.Instance{Mesh: 1, Material: 2, Transform: mgl32.Ident4(), Color: mgl32.Vec4{1, 1, 1, 1}})
	mat := src.Materials[1]
	mat.Params.BaseColor[0] = .5
	mat.Params.Metallic = .5
	mat.Textures = gfx.MaterialTextures{BaseColor: 1, MetallicRoughness: 2}
	p.Instances[0].Color[2] = .25
	src.Textures[1] = sheetMap(2, 2, 128, 0, 0, 0, 0, 255, 0, 255, 0, 0, 255, 255, 255, 255, 255, 255)
	src.Textures[1].Format = gfx.FormatRGBA8UnormSRGB
	src.Textures[2] = sheetMap(1, 1, 255, 255, 102, 255)
	s := sceneForTest(t, 2)
	if err := s.prepare(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	const red = .2158605 * .5 * .8 // linearized sRGB(128), material and 1-metallic
	checkSheet(t, s, .25, .25, .5, vec{red, 0, 0})
	checkSheet(t, s, .75, .25, .5, vec{0, .8, 0})
	checkSheet(t, s, .25, .75, .5, vec{0, 0, .2})
	// Decode sRGB before interpolating. The first texel's zero alpha
	// does not reduce the contribution of an opaque surface.
	checkSheet(t, s, .5, .25, .5, vec{red / 2, .4, 0})
}

func TestSheetCutoutAndTextureReload(t *testing.T) {
	p, src := sheetScene()
	p.Instances = append(p.Instances, probeSheet(2, -1))
	mat := src.Materials[1]
	mat.Alpha = gfx.AlphaMask
	mat.Params.Emissive = vec{2, 1, 1}
	mat.Textures = gfx.MaterialTextures{BaseColor: 1, Emissive: 2}
	src.Textures[1] = sheetMap(2, 1, 255, 255, 255, 0, 255, 255, 255, 255)
	src.Textures[2] = sheetMap(1, 1, 255, 0, 0, 255)
	s := sceneForTest(t, 1)
	if left, err := s.Update(&p, src, 3); err != nil || left != 0 {
		t.Fatal(left, err)
	}
	checkSheet(t, s, .25, .25, 1, vec{1, 1, 1})
	checkSheet(t, s, .75, .25, 1, vec{2, 0, 0})
	checkSheet(t, s, .5, .25, 1, vec{2, 0, 0}) // exactly at the default threshold
	before := s.Volume()
	src.Textures[2] = sheetMap(1, 1, 0, 255, 0)
	if _, err := s.Update(&p, src, 1); err == nil || before != s.Volume() {
		t.Fatal("truncated texture changed the live scene", err)
	}
	checkSheet(t, s, .75, .25, 1, vec{2, 0, 0})
	src.Textures[2] = sheetMap(1, 1, 0, 255, 0, 255)
	if left, err := s.Update(&p, src, 1); err != nil || left != 2 {
		t.Fatalf("replacement left %d probes pending, want 2: %v", left, err)
	}
	checkSheet(t, s, .75, .25, 1, vec{0, 1, 0})
	if left, err := s.Update(&p, src, 2); err != nil || left != 0 {
		t.Fatal("unchanged map restarted probe sweep", left, err)
	}
}

func TestSheetTransmission(t *testing.T) {
	p, src := sheetScene()
	src.Materials[1].Alpha = gfx.AlphaBlend
	src.Materials[1].Params.Emissive = vec{1, 0, 0}
	src.Materials[1].Params.BaseColor[3] = .5
	src.Materials[1].Textures.BaseColor = 1
	src.Textures[1] = sheetMap(2, 1, 255, 255, 255, 0, 255, 255, 255, 204)
	src.Materials[2].Params.Emissive = vec{0, 0, 1}
	p.Instances = []gfx.Instance{probeSheet(2, 0), probeSheet(1, 1)}
	p.Instances[1].Color[3] = .5
	s := sceneForTest(t, 1)
	if err := s.prepare(&p, src, 1); err != nil {
		t.Fatal(err)
	}
	// Only one diffuse hit is allowed. Uncovered rays reach the emitter.
	checkSheet(t, s, .25, .25, 3, vec{0, 0, 1})
	checkSheet(t, s, .75, .25, 3, vec{.2, 0, .8})
	p.Instances = append(p.Instances, probeSheet(1, 2))
	if err := s.prepare(&p, src, 1); err != nil {
		t.Fatal(err)
	}
	checkSheet(t, s, .75, .25, 3, vec{.52, 0, .48})
}

func TestSheetShadowTransmission(t *testing.T) {
	p, src := sheetScene()
	// The receiver is at z=0, the probe below both sheets. The lamp is
	// beyond both sheets and the blue sun has the same incident direction.
	p.Sun = gfx.DirectionalLight{Direction: vec{0, 0, -1}, Color: vec{0, 0, math.Pi}}
	p.Lights = []gfx.Light{{Position: vec{.25, .25, 3}, Color: vec{1, 0, 0}, Intensity: 9 * math.Pi, Range: 6}}
	const red = (1. - 1./16) * (1. - 1./16)
	p.Instances = append(p.Instances, probeSheet(3, 1), probeSheet(3, 2))
	mat := &gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}}, Textures: gfx.MaterialTextures{BaseColor: 1}}
	src.Materials[3] = mat
	src.Textures[1] = sheetMap(1, 1, 255, 255, 255, 204)
	s := sceneForTest(t, 1)
	check := func(want vec) {
		t.Helper()
		if err := s.prepare(&p, src, 1); err != nil {
			t.Fatal(err)
		}
		checkSheet(t, s, .25, .25, .5, want)
	}
	check(vec{red * .36, 0, .36})
	// A sheet behind the point lamp still shadows the directional light.
	p.Instances[2] = probeSheet(3, 4)
	check(vec{red * .6, 0, .36})
	mat.Alpha = gfx.AlphaMask
	check(vec{red, 0, 1})
	mat.Params.AlphaCutoff = .3
	check(vec{})
	mat.NoCastShadows = true
	check(vec{red, 0, 1})
}
