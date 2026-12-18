package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestAtmosphereSampleTargets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{SampleAtmosphere: true, AntiAliasing: AAQuality})
	defer closeAll(t, r, dev)
	p := packet(nil, 0)
	p.Environment.Fog = gfx.VolumetricFog{Density: .02}
	for _, tc := range []struct {
		preset string
		aa     AntiAliasing
		want   bool
	}{
		{"Default", AAQuality, true}, {"Low", AAQuality, false}, {"Default", AAQuality, true},
		{"Default", AASpatial, false}, {"Default", AAMSAA4x, true}, {"Default", AAOff, false},
	} {
		if err := r.SetPreset(tc.preset); err != nil {
			t.Fatal(err)
		}
		if err := r.SetAntiAliasing(tc.aa); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		key := r.tonemapKey(gfx.FormatRGBA8Unorm)
		if r.spatial() {
			key = r.edgeInputKey()
		}
		if (key.Shader == tonemapMSShader) != tc.want || (r.views[0].airSamples != 0) != tc.want {
			t.Fatalf("%+v: scene key %v, group %v", tc, key, r.views[0].airSamples)
		}
	}
}

// The foreground is clear red. Opaque blue fog behind it must replace
// only the exposed green background, even where the prepass sees sky.
func TestAtmosphereSampleImage(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(gfx.BackendVulkan) {
		t.Skip("requires Vulkan MSAA")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{AntiAliasing: AAMSAA4x, SampleCoverage: true, SampleAtmosphere: true, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	desc := defaultMaterialDesc()
	desc.Features = []string{"UNLIT"}
	mat, err := r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Views[0].Clear = gfx.Color{G: 1, A: 1}
	p.Instances[0].Transform = mgl32.Translate3D(-.5, -.5, -2)
	p.Instances[0].Color = mgl32.Vec4{1, 0, 0, 1}
	p.Instances[0].Material = mat
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	draw := func(fog gfx.VolumetricFog) []byte {
		t.Helper()
		p.Environment.Fog = fog
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		pix := make([]byte, 64*32*4)
		if err := r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		return pix
	}
	for _, f := range []float32{.25, .5, .75} {
		p.Instances[0].Fade = f
		clear := draw(gfx.VolumetricFog{})
		for _, half := range []bool{false, true} {
			p.Environment.HalfResolutionAtmosphere = half
			fog := draw(gfx.VolumetricFog{Density: 1, Color: mgl32.Vec3{0, 0, 1}, Start: 4, Distance: 50})
			for y := 17; y <= 20; y++ {
				for x := 26; x <= 30; x++ {
					i := 4 * (y*64 + x)
					if clear[i] < 80 || clear[i+1] < 80 || fog[i+1] > 2 || absByte(fog[i], clear[i]) > 2 || absByte(fog[i+2], clear[i+1]) > 2 {
						t.Fatalf("fade %v half %t at (%d,%d): clear %v fog %v", f, half, x, y, clear[i:i+3], fog[i:i+3])
					}
				}
			}
		}
	}
}

func absByte(a, b byte) byte { return max(a, b) - min(a, b) }
