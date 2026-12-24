//go:build !js

package render

import (
	"sync/atomic"
	"testing"

	"github.com/trogonengine/render/internal/shadertest"
	"github.com/trogonengine/shader/backend"
	"github.com/trogonengine/shader/dxil"
	"github.com/trogonengine/shader/wgsl"
)

// The optional direct DXIL path bypasses the HLSL writer. Check the
// actual vertex, fragment and compute entry points without a Windows host.
func TestDXILTargets(t *testing.T) {
	var count atomic.Int64
	// The shaders compile side by side. This group ends when all have.
	t.Run("shaders", func(t *testing.T) {
		for text, name := range builtinTargetSources(t) {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				m, _, err := wgsl.Parse(text, wgsl.ParseOptions{})
				if err != nil {
					t.Fatal(err)
				}
				// The DX12 backend uses 6.0 through 6.5. Its handle encoding
				// cannot pass the native validator at 6.6.
				for _, minor := range []uint8{0, 5} {
					for _, ep := range m.EntryPoints {
						opts := dxil.Options{
							SpecialConstantsBinding: &dxil.BindTarget{Register: specialConstantsRegister(m)},
							ShaderModel:             backend.ShaderModel{Major: 6, Minor: minor},
							BoundsCheckPolicies:     backend.BoundsCheckPolicies{BindingArray: backend.BoundsCheckUnchecked},
						}
						opts.EntryPoint = &backend.EntryPointSelector{Name: ep.Name, Stage: ep.Stage}
						blob, _, err := dxil.Compile(m, opts)
						if err != nil {
							t.Fatalf("%s SM 6.%d: %v", ep.Name, minor, err)
						}
						if err := dxil.Validate(blob, dxil.ValidateBitcode); err != nil {
							t.Fatalf("%s SM 6.%d: invalid DXIL container: %v", ep.Name, minor, err)
						}
						shadertest.DXIL(t, ep.Name, minor, blob)
					}
				}
				count.Add(int64(len(m.EntryPoints)))
			})
		}
	})
	t.Logf("%d DXIL entry points per shader model (6.0 and 6.5)", count.Load())
}
