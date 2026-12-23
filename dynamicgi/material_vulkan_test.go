package dynamicgi

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestVulkanTexturedPanel(t *testing.T) { checkTexturedPanel(t, gfx.BackendVulkan) }
func TestDX12TexturedPanel(t *testing.T)   { checkTexturedPanel(t, gfx.BackendDX12) }
func TestMetalTexturedPanel(t *testing.T)  { checkTexturedPanel(t, gfx.BackendMetal) }

// A blue panel covers part of a white emissive room. At a single bounce,
// seeing the room behind the panel requires transmission, not a second hit
// charged against the diffuse bounce budget.
func checkTexturedPanel(t *testing.T, backend gfx.Backend) {
	dev := openProbeDevice(t, backend)

	p, src := room()
	src.Meshes[2] = &gfx.MeshData{
		Format: gfx.MeshPosNormalUVTangent,
		Vertices: []float32{
			-.64, -.61, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1,
			.64, -.61, 0, 0, 0, 1, 1, 0, 1, 0, 0, 1,
			.64, .61, 0, 0, 0, 1, 1, 1, 1, 0, 0, 1,
			-.64, .61, 0, 0, 0, 1, 0, 1, 1, 0, 0, 1,
		},
		Indices: []uint32{0, 1, 2, 0, 2, 3},
	}
	src.Materials[3] = &gfx.MaterialDesc{
		Alpha: gfx.AlphaMask,
		Params: gfx.MaterialParams{
			BaseColor: mgl32.Vec4{1, 1, 1, 1}, AlphaCutoff: .43,
			Emissive: vec{1, 1, 2}, Metallic: .8,
		},
		Textures: gfx.MaterialTextures{BaseColor: 1, Emissive: 2, MetallicRoughness: 3},
	}
	base := func(a, b byte) *gfx.TextureData {
		return &gfx.TextureData{Width: 2, Height: 1, Format: gfx.FormatRGBA8UnormSRGB,
			Mips: [][]byte{{0, 92, 216, a, 0, 201, 65, b}}}
	}
	src.Textures = map[gfx.TextureID]*gfx.TextureData{
		1: base(0, 0),
		2: {Width: 1, Height: 2, Format: gfx.FormatBGRA8UnormSRGB, Mips: [][]byte{{192, 0, 0, 255, 248, 0, 0, 255}}},
		3: {Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{0, 0, 128, 255}}},
	}
	p.Instances = append(p.Instances, gfx.Instance{
		Mesh: 2, Material: 3, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, .31),
	})
	p.Lights = []gfx.Light{{Position: vec{.02, .09, -.15}, Intensity: .4, Range: 2, Color: vec{1, 1, 1}}}
	cpu, gpu := sceneForTest(t, 1), sceneForTest(t, 1)
	data := make([]byte, 48*len(cpu.Volume().SH))
	out, err := dev.CreateBuffer(&gfx.BufferDesc{Size: uint64(len(data)), Usage: gfx.BufferStorage | gfx.BufferCopySrc | gfx.BufferCopyDst})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Release(out.Resource())
	defer func() {
		if err := gpu.Close(); err != nil {
			t.Error(err)
		}
	}()

	check := func(stage string, changed bool) float32 {
		t.Helper()
		if _, err := cpu.Update(&p, src, 3); err != nil {
			t.Fatal(stage, err)
		}
		left, fence, err := gpu.Compute(dev, out, &p, src, 3, false)
		if err != nil || left != 0 || (fence != 0) != changed {
			t.Fatalf("%s: pending=%d fence=%d changed=%t error=%v", stage, left, fence, changed, err)
		}
		if err := dev.ReadBuffer(out, 0, data); err != nil {
			t.Fatal(stage, err)
		}
		for i, sh := range cpu.Volume().SH {
			for k, row := range sh {
				for ch, want := range row {
					got := math.Float32frombits(binary.LittleEndian.Uint32(data[4*(12*i+4*ch+k):]))
					if !finite(got) || math.Abs(float64(got-want)) > .001 {
						t.Fatalf("%s: probe %d channel %d coefficient %d: GPU %g CPU %g", stage, i, ch, k, got, want)
					}
				}
			}
		}
		return cpu.Volume().SH[1][0][0]
	}
	open := check("transparent mask", true)
	check("unchanged", false)
	// Replacing the bytes behind an existing handle leaves the mesh and
	// dimensions unchanged. The GPU still needs the new texels and a sweep.
	src.Textures[1] = base(0, 255)
	cutout := check("cutout", true)
	src.Textures[1] = base(255, 255)
	solid := check("solid mask", true)
	src.Materials[3].Alpha = gfx.AlphaBlend
	p.Instances[1].Color[3] = .65
	blend := check("partly transparent", true)
	p.Instances[1].Color[3] = .25
	faded := check("faded", true)
	p.Instances[1].Transform = mgl32.Translate3D(.21, 0, .69)
	moved := check("refitted", true)
	check("converged", false)
	cpu.bounces, gpu.bounces = 3, 3
	p.Instances[1].Color[3] = .45
	check("three bounces through blend", true)
	src.Textures[3] = sheetMap(1, 1, 0, 0, 255, 255)
	check("three bounces after metallic reload", true)
	check("converged after reload", false)
	// Cross both seams at negative and positive UVs with distinct,
	// non-square dimensions. Compare each GPU coefficient with the CPU.
	panel := *src.Meshes[2]
	panel.Vertices = slices.Clone(panel.Vertices)
	for i := 6; i < len(panel.Vertices); i += 12 {
		panel.Vertices[i] = 3*panel.Vertices[i] - 1.25
		panel.Vertices[i+1] = 2*panel.Vertices[i+1] - .5
	}
	src.Meshes[2] = &panel
	src.Textures[2] = sheetMap(3, 2,
		255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255,
		0, 0, 0, 255, 255, 255, 0, 255, 255, 255, 255, 255)
	check("wrapped emissive texture", true)
	if !(open > cutout+.1 && cutout > solid+.1 && solid+.1 < blend && blend+.1 < faded && faded < open && moved > faded+.03) {
		t.Fatalf("red irradiance: open %g cutout %g solid %g blend %g faded %g moved %g", open, cutout, solid, blend, faded, moved)
	}
}
