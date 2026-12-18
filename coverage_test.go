package render

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestCoverageVariants(t *testing.T) {
	dev := null.New(null.Config{})
	defer dev.Close()
	c := newPipelineCache(dev, quietLogger(), 2, nil)
	defer c.close()
	c.sampleCoverage = true
	const plain = "@vertex fn main() {}"
	const switched = "#ifdef TROGON_SAMPLE_COVERAGE\nconst four = true;\n#endif\n" + plain
	if c.register(&gfx.ShaderProgram{Name: "reserved", Features: []string{coverageSwitch}, WGSL: plain}) == nil {
		t.Fatal("accepted a sample-count override")
	}
	prog := gfx.ShaderProgram{Name: "coverage", WGSL: plain}
	for i := range 32 {
		prog.Features = append(prog.Features, fmt.Sprintf("F%d", i))
	}
	if err := c.register(&prog); err != nil {
		t.Fatal(err)
	}
	one := gfx.PipelineKey{Shader: prog.Name, Features: 1 << 31, ColorFormat: gfx.FormatRGBA8Unorm}
	four := one
	four.SampleCount = 4
	// The switch must leave the default renderer on the shared module.
	conditional := gfx.ShaderProgram{WGSL: switched}
	if got := (&pipelineCache{}).shaderModule(&conditional, four); got != 1<<31 {
		t.Fatalf("sample coverage enabled by default: %#x", got)
	}
	if err := c.Prewarm(one, four); err != nil {
		t.Fatal(err)
	}
	p := c.programs[prog.Name]
	if len(p.variants) != 1 {
		t.Fatal("unconditional shader duplicated")
	}
	retire := func(res gfx.Resource) {
		if err := dev.Release(res); err != nil {
			t.Error(err)
		}
	}
	if err := c.reload(prog.Name, switched, retire); err != nil {
		t.Fatal(err)
	}
	a, b := p.variants[1<<31], p.variants[1<<31|msaaModule]
	if a == 0 || b == 0 || a == b || len(p.variants) != 2 {
		t.Fatal("missing sample-specific modules", p.variants)
	}
	if err := c.reload(prog.Name, plain, retire); err != nil {
		t.Fatal(err)
	}
	if len(p.variants) != 1 {
		t.Fatal("stale sample variant")
	}
	one.Features = 0
	if err := c.Prewarm(one); err != nil {
		t.Fatal(err)
	}
	before := p.gen
	if err := c.reload(prog.Name, switched, retire); !errors.Is(err, gfx.ErrTooManyVariants) || p.gen != before {
		t.Fatal("reload should preserve old program at cap", err)
	}

	// A shader used only in an MSAA pass must not acquire an unused
	// single-sample variant when the coverage include is added on reload.
	prog.Name = "four-only"
	if err := c.register(&prog); err != nil {
		t.Fatal(err)
	}
	four.Shader = prog.Name
	if err := c.Prewarm(four); err != nil {
		t.Fatal(err)
	}
	if err := c.reload(prog.Name, switched, retire); err != nil {
		t.Fatal(err)
	}
	if variants := c.programs[prog.Name].variants; len(variants) != 1 || variants[1<<31|msaaModule] == 0 {
		t.Fatal("unexpected modules after reload", variants)
	}
}

// Use raw MSAA, without a spatial filter that could hide binary coverage.
func TestCoverageImage(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(gfx.BackendVulkan) {
		t.Skip("requires Vulkan MSAA")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{AntiAliasing: AAMSAA4x, SampleCoverage: true, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Instances[0].Transform = mgl32.Translate3D(-.5, -.5, -2)
	p.Sun.Ambient = 1
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	draw := func(fade float32, both bool) []byte {
		t.Helper()
		p.Instances = p.Instances[:1]
		p.Instances[0].Fade = fade
		if both {
			p.Instances = append(p.Instances, p.Instances[0])
			p.Instances[1].Fade = -fade
		}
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
	warm := func(mode AntiAliasing) {
		t.Helper()
		if err := r.SetAntiAliasing(mode); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmMaterials(); err != nil {
			t.Fatal(err)
		}
	}
	warm(AAMSAA4x)
	full := draw(0, false)
	check := func() {
		t.Helper()
		last := full
		for _, f := range []float32{.25, .5, .75, 1} {
			now := draw(f, false)
			for y := 17; y <= 20; y++ {
				for x := 26; x <= 30; x++ {
					i := (y*64 + x) * 4
					if now[i] >= last[i] {
						t.Fatalf("coverage at (%d,%d) fade %g: %d after %d", x, y, f, now[i], last[i])
					}
				}
			}
			last = now
		}
		for _, f := range []float32{.04, -.31, .5, .95} {
			if !bytes.Equal(full, draw(f, true)) {
				t.Fatalf("coverage gap at %g", f)
			}
		}
	}
	check()
	warm(AAOff)
	single, half := draw(0, false), draw(.5, false)
	if bytes.Equal(single, half) || !bytes.Equal(single, draw(.5, true)) {
		t.Fatal("invalid single-sample fallback")
	}
	warm(AAMSAA4x)
	check()

	// Put the centre of an alpha ramp through column 31. The three
	// adjacent interior pixels should be empty, half covered and solid.
	tri := cube()
	tri.Format = gfx.MeshPosNormalUVTangent
	tri.Vertices = []float32{
		0, 0, 0, 0, 0, 1, 0, .5, 1, 0, 0, 1,
		1, 0, 0, 0, 0, 1, 1, .5, 1, 0, 0, 1,
		0, 1, 0, 0, 0, 1, 0, .5, 1, 0, 0, 1,
	}
	p.Instances[0].Mesh, err = r.CreateMesh(tri)
	if err != nil {
		t.Fatal(err)
	}
	tex, err := r.UploadTexture(&gfx.TextureData{
		Width: 2, Height: 1, Format: gfx.FormatRGBA8UnormSRGB,
		Mips: [][]byte{{255, 255, 255, 0, 255, 255, 255, 255}},
	})
	if err != nil {
		t.Fatal(err)
	}
	desc := defaultMaterialDesc()
	desc.Alpha, desc.Params.AlphaCutoff, desc.Textures.BaseColor = gfx.AlphaMask, .5, tex
	p.Instances[0].Material, err = r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	p.Views[0].Proj[8] = 1.0 / 64
	warm(AAMSAA4x)
	ramp := draw(0, false)
	i := (19*64 + 31) * 4
	if !(ramp[i-4] < ramp[i] && ramp[i] < ramp[i+4]) {
		t.Fatal("missing partial leaf coverage", ramp[i-4], ramp[i], ramp[i+4])
	}
	if !bytes.Equal(ramp, draw(.4, true)) {
		t.Fatal("fade changed masked silhouette")
	}
}
