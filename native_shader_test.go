//go:build !js

package render

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

type shaderProbe struct {
	*null.Device
	embedded, authored int
}

func (p *shaderProbe) CreateBuiltinShader(desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	p.embedded++
	return p.Device.CreateShader(desc)
}

func (p *shaderProbe) CreateShader(desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	p.authored++
	return p.Device.CreateShader(desc)
}

func TestBuiltinShaderOrigin(t *testing.T) {
	dev := &shaderProbe{Device: null.New(null.Config{})}
	c := newPipelineCache(dev, quietLogger(), 0, func(string) (string, error) { return "fn custom() {}", nil })
	defer func() {
		if err := errors.Join(c.close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	// An embedded shader must not acquire code from a project include.
	p := gfx.ShaderProgram{Name: "god3.test", WGSL: "#include \"project.wgsl\""}
	if err := c.registerBuiltin(&p); err == nil || !strings.Contains(err.Error(), "project.wgsl") {
		t.Fatal("accepted an external include", err)
	}
	if err := c.register(&p); err != nil {
		t.Fatal(err)
	}
	key := gfx.PipelineKey{Shader: p.Name, ColorFormat: gfx.FormatRGBA8Unorm}
	if _, err := c.Get(key); err != nil {
		t.Fatal(err)
	}
	p.Name, p.WGSL, p.Features = LitShader, customShader, []string{"EXTRA"}
	if err := c.registerBuiltin(&p); err != nil {
		t.Fatal(err)
	}
	key.Shader = p.Name
	if _, err := c.Get(key); err != nil {
		t.Fatal(err)
	}
	if dev.embedded != 1 || dev.authored != 1 {
		t.Fatalf("initial modules: embedded %d, authored %d", dev.embedded, dev.authored)
	}
	if err := c.reload(p.Name, customShader, func(res gfx.Resource) {
		if err := dev.Release(res); err != nil {
			t.Error(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	// Both the rebuilt module and a new variant must use the WGSL path.
	key.Features = 1
	if _, err := c.Get(key); err != nil {
		t.Fatal(err)
	}
	if dev.embedded != 1 || dev.authored != 3 {
		t.Fatalf("after reload: embedded %d, authored %d", dev.embedded, dev.authored)
	}
}

func TestVulkanBuiltinParity(t *testing.T) { checkBuiltinParity(t, gfx.BackendVulkan) }
func TestDX12BuiltinParity(t *testing.T)   { checkBuiltinParity(t, gfx.BackendDX12) }
func TestMetalBuiltinParity(t *testing.T)  { checkBuiltinParity(t, gfx.BackendMetal) }

// Draw the same meshlet twice on one adapter, with and without the native
// module extension. Both culling and graphics must run and agree per pixel.
func checkBuiltinParity(t *testing.T, backend gfx.Backend) {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("set GOD3_GFX_BACKEND=%s to compare shader paths", backend)
	}
	t.Setenv("TROGON_CROSS_SPIRV", "1")
	t.Setenv("GOGPU_DX12_DXIL", "")
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	caps := dev.Caps()
	if caps.Backend != backend || !dev.BuiltinSPIRV() {
		t.Fatalf("expected %s SPIR-V path, got %s", backend, caps.String())
	}
	t.Log(caps.String())
	draw := func(d gfx.Device) []byte {
		t.Helper()
		r, err := New(d, Config{NoBackgroundPrewarm: true, ShadowSize: 64, ProbeSize: 16})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		}()
		id, err := r.CreateMesh(lodMesh(true))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		p := packet([]gfx.MeshID{id}, 1)
		p.Sun.Ambient = 1
		p.Environment.NoBloom = true
		p.Instances[0].Transform = mgl32.Translate3D(-0.5, -0.5, -2)
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if !r.cull.active || r.cull.nJobs != 1 {
			t.Fatal("meshlet compute pass did not run")
		}
		pixels := make([]byte, p.Views[0].Width*p.Views[0].Height*4)
		if err := r.ReadView(0, pixels); err != nil {
			t.Fatal(err)
		}
		if int(pixels[4*(20*64+28)])-int(pixels[0]) < 150 {
			t.Fatal("expected a bright triangle on a dark background")
		}
		return pixels
	}
	reference := draw(struct{ gfx.Device }{dev}) // only the regular WGSL entry point
	native := draw(dev)
	if dir := os.Getenv("TROGON_PARITY_DIR"); dir != "" {
		for name, pixels := range map[string][]byte{"wgsl.png": reference, "spirv.png": native} {
			f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			img := &image.NRGBA{Pix: pixels, Stride: 64 * 4, Rect: image.Rect(0, 0, 64, 32)}
			if err := errors.Join(png.Encode(f, img), f.Close()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !bytes.Equal(reference, native) {
		for i := range native {
			if native[i] != reference[i] {
				t.Fatalf("pixel %d, channel %d: SPIR-V %d, WGSL %d", i/4, i%4, native[i], reference[i])
			}
		}
	}
}
