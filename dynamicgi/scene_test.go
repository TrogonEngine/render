package dynamicgi

import (
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

func room() (gfx.FramePacket, Sources) {
	p := gfx.FramePacket{Instances: []gfx.Instance{{Mesh: 1, Material: 2, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4()}}}
	src := Sources{
		Meshes:    map[gfx.MeshID]*gfx.MeshData{1: testscene.CubeMesh()},
		Materials: map[gfx.MaterialID]*gfx.MaterialDesc{2: {Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.5, .25, .1, 1}, Emissive: vec{1, 1, 1}}}},
	}
	return p, src
}

func sceneForTest(t *testing.T, bounces int) *Scene {
	t.Helper()
	v := gfx.IrradianceVolume{Min: vec{-.25, 0, 0}, Max: vec{.25, 0, 0}, Res: [3]int{3, 1, 1}, SH: make([]coefficients, 3)}
	v.SH[1][0][0] = .125
	s, err := NewScene(v, 131, bounces)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSceneBounces(t *testing.T) {
	p, src := room()
	// In a closed emitting room every path carries exactly 1 + a + a²
	// after three hits, including paths crossing a triangle boundary.
	for hits := 1; hits <= 3; hits++ {
		s := sceneForTest(t, hits)
		if left, err := s.Update(&p, src, 2); err != nil || left != 1 {
			t.Fatal(left, err)
		}
		first := s.Volume()
		if first.SH[2] != (coefficients{}) {
			t.Fatal("exceeded budget")
		}
		if left, err := s.Update(&p, src, 2); err != nil || left != 0 {
			t.Fatal(left, err)
		}
		for j, albedo := range []float64{.5, .25, .1} {
			want := (1 - math.Pow(albedo, float64(hits))) / (1 - albedo)
			got := float64(s.Volume().SH[2][0][j]) / math.Sqrt(4*math.Pi)
			if math.Abs(want-got) > 1e-4 {
				t.Fatalf("hits %d channel %d got %g want %g", hits, j, got, want)
			}
		}
		last := s.Volume()
		if left, err := s.Update(&p, src, 1); err != nil || left != 0 || s.Volume() != last || first.SH[2] != (coefficients{}) {
			t.Fatal("republished or mutated a static grid", left, err)
		}
	}
}

func TestScenePacketChanges(t *testing.T) {
	s := sceneForTest(t, 2)
	p, src := room()
	if _, err := s.Update(&p, Sources{}, 2); err == nil {
		t.Fatal("accepted a missing mesh")
	}
	if _, err := s.Update(&p, src, 1); err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Transform = mgl32.Translate3D(20, 0, 0)
	if left, err := s.Update(&p, src, 1); err != nil || left != 2 {
		t.Fatal(left, err)
	}
	if sh := s.Volume().SH; sh[0][0][0] < 4 || sh[1][0][0] > .3 || sh[1][0][0] < .125 {
		t.Fatal("changed geometry lost cursor or baseline", sh)
	}
	src.Materials[2].Alpha = gfx.AlphaMask
	p.Instances[0].Color[3] = .1
	if _, err := s.Update(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	if sh := s.Volume().SH; sh[0] != (coefficients{}) || sh[1][0][0] != .125 {
		t.Fatal("masked geometry emitted light", sh)
	}
}

func TestVulkanMeshProbes(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	p, src := room()
	cpu, gpu := sceneForTest(t, 3), sceneForTest(t, 3)
	data := make([]byte, 48*3)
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
	check := func(budget int, changed bool) {
		t.Helper()
		wantLeft, err := cpu.Update(&p, src, budget)
		if err != nil {
			t.Fatal(err)
		}
		left, fence, err := gpu.Compute(dev, out, &p, src, budget, false)
		if err != nil {
			t.Fatal(err)
		}
		if left != wantLeft || (fence != 0) != changed {
			t.Fatalf("left %d want %d fence %d", left, wantLeft, fence)
		}
		if err := dev.ReadBuffer(out, 0, data); err != nil {
			t.Fatal(err)
		}
		for i, sh := range cpu.Volume().SH {
			for k, row := range sh {
				for ch, want := range row {
					got := math.Float32frombits(binary.LittleEndian.Uint32(data[(12*i+4*ch+k)*4:]))
					if !finite(got) || math.Abs(float64(got-want)) > .001 {
						t.Fatalf("probe %d channel %d coefficient %d: gpu %g cpu %g", i, ch, k, got, want)
					}
				}
			}
		}
	}
	check(3, true)
	check(1, false)
	p.Lights = []gfx.Light{{Position: vec{.25, .1, .3}, Intensity: 4, Color: vec{.8, .9, 1}, Range: 3}}
	check(1, true)
	check(2, true)
	p.Lights[0].Position[0] = -.25
	check(2, true)
	p.Instances[0].Transform = mgl32.Scale3D(2, 1, 1)
	check(3, true)
	// Force an initial build with two meshes, then move just the smaller
	// emitter. Exercise partial uploads and a coincident hit in packet order.
	inner := p.Instances[0]
	inner.Material = 3
	inner.Transform = mgl32.Translate3D(3, 0, 0)
	src.Materials[3] = &gfx.MaterialDesc{Params: gfx.MaterialParams{Emissive: vec{0, 2, 0}}}
	p.Instances = append(p.Instances, inner)
	check(3, true)
	p.Instances[1].Transform = mgl32.Scale3D(.5, .5, .5)
	check(3, true)
	src.Materials[3].Params.Emissive = vec{0, 0, 2}
	check(3, true)
	p.Instances[1].Transform = p.Instances[0].Transform
	check(3, true)
	check(1, false)
	p.Instances = nil
	check(3, true)
}

func TestBakedMeshDeformation(t *testing.T) {
	baked := assets.Mesh{Layout: assets.AttrPosition | assets.AttrNormal, VertexCount: 4, IndexFormat: assets.Index16, Indices: []byte{0, 0, 1, 0, 2, 0, 1, 0, 2, 0, 3, 0}, Submeshes: []assets.Submesh{{IndexCount: 3}, {FirstIndex: 3, IndexCount: 3}}}
	for _, v := range []float32{0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 1, 1, 0, 0, 0, 1} {
		baked.Vertices = binary.LittleEndian.AppendUint32(baked.Vertices, math.Float32bits(v))
	}
	m, err := baked.MeshData()
	if err != nil {
		t.Fatal(err)
	}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{1}, Position: [][3]float32{{0, 0, 2}}}}
	m.Skin = make([]gfx.Influence, 4)
	for j := range m.Skin {
		m.Skin[j].Weights[0] = 1
	}
	material := assets.Material{Shader: assets.ShaderPBR, BaseColor: [4]float32{1, .8, .6, 1}, Metallic: .5}
	d := material.MaterialDesc(nil)
	src := Sources{Meshes: map[gfx.MeshID]*gfx.MeshData{1: &m}, Materials: map[gfx.MaterialID]*gfx.MaterialDesc{2: &d}}
	var p gfx.FramePacket
	palette, joints := p.AddPalette(1)
	joints[0] = mgl32.Translate3D(0, 1, 0)
	p.Instances = []gfx.Instance{{Mesh: 1, Material: 2, Submesh: 1, Transform: mgl32.Scale3D(2, 2, 2), Color: mgl32.Vec4{.5, 1, 1, 1}, Morphs: p.AddMorphs([]float32{.5}), Palette: palette}}
	s := sceneForTest(t, 1)
	if _, err := s.Update(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	if len(s.world.tris) != 1 || s.world.tris[0].a != (vec{2, 2, 2}) || s.world.tris[0].albedo != (vec{.25, .4, .3}) {
		t.Fatal("incorrectly reconstructed submesh", s.world.tris)
	}
	joints[0] = mgl32.Ident4()
	if left, err := s.Update(&p, src, 1); err != nil || left != 2 || s.world.tris[0].a != (vec{2, 0, 2}) {
		t.Fatal("missed joint update", left, err, s.world.tris)
	}
}

func TestScenePaletteOverflow(t *testing.T) {
	p, src := room()
	m := src.Meshes[1]
	m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	p.Joints = make([]mgl32.Mat4, gfx.MaxFrameJoints+1)
	p.Joints[gfx.MaxFrameJoints-1] = mgl32.Ident4()
	p.Joints[gfx.MaxFrameJoints] = mgl32.Ident4()
	p.Palettes = []gfx.Palette{{First: gfx.MaxFrameJoints - 1, Count: 1}}
	p.Instances[0].Palette = 1
	s := sceneForTest(t, 1)
	if _, err := s.Update(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	if len(s.world.tris) == 0 || s.Volume().SH[0][0][0] == 0 {
		t.Fatal("last in-budget joint did not contribute")
	}
	p.Palettes[0].Count = 2
	if _, err := s.Update(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	if len(s.world.tris) != 0 || s.Volume().SH[0] != (coefficients{}) {
		t.Fatal("out-of-budget palette left an invisible emitter")
	}
}

func TestSceneMorphTargetBudget(t *testing.T) {
	for _, empty := range []bool{true, false} {
		p, src := room()
		m := &gfx.MeshData{
			Vertices: []float32{0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1},
			Indices:  []uint32{0, 1, 2},
		}
		src.Meshes[1] = m
		weights := make([]float32, gfx.MaxActiveMorphs+1)
		for i := range gfx.MaxActiveMorphs {
			target := gfx.MorphTarget{Vertices: []uint32{0}, Normal: [][3]float32{{1, 0, 0}}}
			if i == 0 && empty {
				target.Normal[0] = [3]float32{}
			}
			m.Morphs = append(m.Morphs, target)
			weights[i] = 1
		}
		m.Morphs = append(m.Morphs, gfx.MorphTarget{Vertices: []uint32{0}, Position: [][3]float32{{0, 0, 2}}})
		weights[gfx.MaxActiveMorphs] = .5
		p.Instances[0].Morphs = p.AddMorphs(weights)
		s := sceneForTest(t, 1)
		if _, err := s.Update(&p, src, 3); err != nil {
			t.Fatal(err)
		}
		var want float32
		if empty {
			want = 1
		}
		if got := s.world.tris[0].a[2]; got != want {
			t.Fatalf("empty target %v, vertex z %g, want %g", empty, got, want)
		}
	}
}
