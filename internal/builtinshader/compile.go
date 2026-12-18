//go:build !js

// Package builtinshader selects the GPU module format for embedded programs.
package builtinshader

import (
	"encoding/binary"
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
	naga "github.com/trogonengine/shader"
	"github.com/trogonengine/shader/spirv"
)

// Compile returns SPIR-V words, or nil for the regular WGSL path. Only
// Vulkan consumes SPIR-V directly. DX12 and Metal lower the words back to
// IR, then assign native bindings once the pipeline layout is known.
func Compile(backend gfx.Backend, cross bool, source string) ([]uint32, error) {
	switch backend {
	case gfx.BackendVulkan:
	case gfx.BackendDX12, gfx.BackendMetal:
		if !cross {
			return nil, nil
		}
	default:
		return nil, nil
	}
	// Only the Vulkan path needs the point-size output here. The cross
	// backends decide that per topology. All three keep viewport Y intact.
	code, err := naga.CompileWithOptions(source, naga.CompileOptions{
		SPIRV: spirv.Options{
			ForcePointSize:      backend == gfx.BackendVulkan,
			AllowedCapabilities: spirv.CapabilitySet{},
		},
	})
	if err != nil {
		return nil, err
	}
	if len(code)%4 != 0 || len(code) < 20 || binary.LittleEndian.Uint32(code) != 0x07230203 {
		return nil, fmt.Errorf("invalid SPIR-V output (%d bytes)", len(code))
	}
	words := make([]uint32, len(code)/4)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(code[4*i:])
	}
	if backend != gfx.BackendVulkan {
		return lowerBitCount(words)
	}
	return words, nil
}
