//go:build !js

package wgpu

import (
	"crypto/sha256"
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
	if !d.BuiltinSPIRV() {
		return d.CreateShader(desc)
	}
	var key [32]byte
	cache := &d.shadersDisk
	if cache.dir != "" {
		key = sha256.Sum256([]byte(desc.WGSL))
		if words := cache.load(key); words != nil {
			if id, err := d.createModule(&gw.ShaderModuleDescriptor{Label: desc.Label, SPIRV: words}); err == nil {
				cache.hits.Add(1)
				return id, nil
			}
		}
		cache.misses.Add(1)
	}
	words, err := builtinshader.Compile(d.caps.Backend, d.crossSPIRV, desc.WGSL)
	if err != nil {
		return 0, fmt.Errorf("wgpu: shader %q: SPIR-V: %w", desc.Label, err)
	}
	if words == nil {
		return d.CreateShader(desc)
	}
	id, err := d.createModule(&gw.ShaderModuleDescriptor{Label: desc.Label, SPIRV: words})
	if err == nil {
		cache.save(key, words)
	}
	return id, err
}
