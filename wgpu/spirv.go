//go:build !js

package wgpu

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
	"github.com/trogonengine/render/internal/builtinshader"
)

// BuiltinSPIRV reports whether the device accepts SPIR-V for eligible
// embedded programs. DX12 and Metal require TROGON_CROSS_SPIRV=1 before
// opening or adopting the device. Project programs always use WGSL.
func (d *Device) BuiltinSPIRV() bool {
	return d.caps.Backend == gfx.BackendVulkan || d.crossSPIRV
}

// CreateBuiltinShader compiles an embedded program with known entry points
// and layouts. Applications should use CreateShader so the backend can
// check their WGSL interface against the pipeline and bind groups.
func (d *Device) CreateBuiltinShader(desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	words, err := builtinshader.Compile(d.caps.Backend, d.crossSPIRV, desc.WGSL)
	if err != nil {
		return 0, fmt.Errorf("wgpu: shader %q: SPIR-V: %w", desc.Label, err)
	}
	if words == nil {
		return d.CreateShader(desc)
	}
	return d.createModule(&gw.ShaderModuleDescriptor{Label: desc.Label, SPIRV: words})
}
