//go:build !js

package wgpu

import (
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/internal/builtinshader"
)

func TestCompileSPIRV(t *testing.T) {
	const src = `@compute @workgroup_size(4, 2, 1) fn main() {}`
	a, err := builtinshader.Compile(gfx.BackendVulkan, false, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) <= 5 || a[0] != 0x07230203 || a[1] != 0x00010000 {
		t.Fatalf("expected SPIR-V 1.0, got %x", a)
	}
	b, err := builtinshader.Compile(gfx.BackendVulkan, false, src)
	if err != nil || !slices.Equal(a, b) {
		t.Fatalf("recompiling changed output: %v", err)
	}
}

func TestBuiltinSPIRVError(t *testing.T) {
	// No driver needed: a bad built-in must fail before device access.
	for _, backend := range []gfx.Backend{gfx.BackendVulkan, gfx.BackendDX12, gfx.BackendMetal} {
		d := &Device{caps: gfx.Caps{Backend: backend}, crossSPIRV: backend != gfx.BackendVulkan}
		id, err := d.CreateBuiltinShader(&gfx.ShaderDesc{Label: "broken", WGSL: "fn main( {"})
		if id != 0 || err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "wgsl:1:") {
			t.Fatalf("%s missing label or source location: %v", backend, err)
		}
	}
}

func TestNativeBuiltinSelection(t *testing.T) {
	const compute = "@compute @workgroup_size(1) fn main() {}"
	const morph = "@compute @workgroup_size(1) fn main() { let bits = countOneBits(3u); }"
	for _, backend := range []gfx.Backend{gfx.BackendDX12, gfx.BackendMetal, gfx.BackendVulkan, gfx.BackendSoftware, gfx.BackendGLES} {
		t.Run(string(backend), func(t *testing.T) {
			check := func(src string, want bool) {
				t.Helper()
				code, err := builtinshader.Compile(backend, crossSPIRVEnabled(backend), src)
				if err != nil || (len(code) > 0) != want {
					t.Fatalf("SPIR-V expected=%t, words=%d, error=%v", want, len(code), err)
				}
			}
			t.Setenv("TROGON_CROSS_SPIRV", "")
			t.Setenv("GOGPU_DX12_DXIL", "")
			check(compute, backend == gfx.BackendVulkan)
			check(morph, backend == gfx.BackendVulkan)
			t.Setenv("TROGON_CROSS_SPIRV", "1")
			check(compute, backend == gfx.BackendVulkan || backend == gfx.BackendDX12 || backend == gfx.BackendMetal)
			check(morph, backend == gfx.BackendVulkan || backend == gfx.BackendDX12 || backend == gfx.BackendMetal)
			t.Setenv("GOGPU_DX12_DXIL", "1")
			check(compute, backend == gfx.BackendVulkan || backend == gfx.BackendMetal)
		})
	}
}
