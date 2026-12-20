package dynamicgi

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestSpecularSheetPaths(t *testing.T) {
	p, src := sheetScene()
	s := sceneForTest(t, 2)
	mat := src.Materials[1]
	mat.Params.Metallic = 1
	mat.Params.BaseColor[0] = .5
	src.Materials[2].Params.Emissive = vec{1, 0, 0}
	src.Materials[3] = &gfx.MaterialDesc{Params: gfx.MaterialParams{Emissive: vec{0, 0, 1}}}
	p.Instances = append(p.Instances, probeSheet(2, 1), probeSheet(3, -1))
	p.Instances[2].Transform[12] = -.75
	check := func(origin, dir, want vec) {
		t.Helper()
		if err := s.prepare(&p, src, 3); err != nil {
			t.Fatal(err)
		}
		got := s.trace(origin, dir, 0)
		if !got.ApproxEqualThreshold(want, 1e-5) {
			t.Fatalf("from %v along %v got %v, want %v", origin, dir, got, want)
		}
	}
	origin, dir := vec{.25, .25, .25}, vec{.6, 0, -.8}
	check(origin, dir, vec{}) // no diffuse energy from a pure metal
	src.Specular = true
	check(origin, dir, vec{.5, 0, 0}) // tinted mirror sees red above
	mat.Params.Metallic = 0
	mat.Alpha = gfx.AlphaBlend
	mat.Params.GlassIOR = 1
	// The straight path misses the blue emitter at x=1.1875. A ray bent
	// toward the normal at the glass surface lands on it at x=0.874.
	check(origin, dir, vec{})
	mat.Params.GlassIOR = 1.5
	check(origin, dir, vec{0, 0, 1})
	// From inside glass, sin(theta)=.8 exceeds the critical 1/1.5.
	// Total internal reflection must return to the lower (blue) sheet.
	p.Instances[2].Transform[12] = 0
	mat.Params.BaseColor[2] = .1
	check(vec{.1, .2, -.15}, vec{.8, 0, .6}, vec{0, 0, 1})
}

func TestSpecularMaterialParameters(t *testing.T) {
	p, src := sheetScene()
	src.Specular = true
	s := sceneForTest(t, 2)
	mat := src.Materials[1]
	mat.Params.Metallic = .8
	mat.Params.Roughness = .5
	mat.Params.Clearcoat = .4
	mat.Textures.MetallicRoughness = 1
	src.Textures[1] = sheetMap(1, 1, 0, 51, 102, 255)
	if err := s.prepare(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	h := s.world.closest(vec{.4, .4, 1}, vec{0, 0, -1}, 0, 2, -1, false)
	if math.Abs(float64(h.rough-.1)) > 1e-6 || math.Abs(float64(h.metal-.32)) > 1e-6 || h.coat != .4 {
		t.Fatalf("material factors %+v", h)
	}
	share, _ := h.scatter(vec{0, 0, -1}, vec{0, 0, 1}, false, 0)
	if math.Abs(float64(share-(1-.4*.04)*(1-.32)*.96)) > 1e-6 {
		t.Fatal("diffuse energy share", share)
	}
	for _, bad := range []gfx.MaterialParams{{GlassIOR: 1.5}, {Roughness: -.1}, {Clearcoat: 2}, {Metallic: float32(math.NaN())}} {
		mat.Params = bad
		if err := s.prepare(&p, src, 3); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestVulkanSpecularTransport(t *testing.T) {
	p, src := sheetScene()
	mat := src.Materials[1]
	mat.Params.Metallic = 1
	src.Materials[2].Params.Emissive = vec{1, 0, 0}
	src.Materials[3] = &gfx.MaterialDesc{Params: gfx.MaterialParams{Emissive: vec{0, 0, 1}}}
	p.Instances = append(p.Instances, probeSheet(2, .84), probeSheet(3, -.85))
	for i, z := range []float32{-.24, .84, -.85} {
		p.Instances[i].Transform = mgl32.Translate3D(-1.5, -1.5, z).Mul4(mgl32.Scale3D(2.25, 2.25, 1))
	}
	cpu, gpu := sceneForTest(t, 2), sceneForTest(t, 2)
	dev, out := probeTreeTarget(t, gpu)
	check := func(stage string, changed bool) vec {
		t.Helper()
		if left, err := cpu.Update(&p, src, 3); err != nil || left != 0 {
			t.Fatal(stage, left, err)
		}
		if left, idx, err := gpu.Compute(dev, out, &p, src, 3, false); err != nil || left != 0 || (idx != 0) != changed {
			t.Fatal(stage, left, idx, err)
		}
		checkProbeTreeSH(t, stage, dev, out, cpu.Volume().SH)
		return cpu.Volume().SH[0][0]
	}
	before := check("diffuse only", true)
	src.Specular = true
	mirror := check("mirror", true)
	mat.Params.Roughness = .88
	mat.Params.Clearcoat = .25
	mat.Textures.MetallicRoughness = 1
	src.Textures[1] = sheetMap(1, 1, 0, 200, 146, 255)
	check("coated textured metal", true)
	mat.Alpha = gfx.AlphaBlend
	mat.Params = gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, GlassIOR: 1.5}
	glass := check("glass", true)
	check("converged", false)
	src.Specular = false
	check("disable", true)
	if mirror[0] <= before[0]+.3 || glass[2] <= mirror[2]+.3 {
		t.Fatal("expected reflected red and refracted blue", before, mirror, glass)
	}
}
