//go:build !js

package render

import (
	"testing"

	"github.com/trogonengine/shader/backend"
	"github.com/trogonengine/shader/dxil"
	"github.com/trogonengine/shader/wgsl"
)

// The optional direct DXIL path bypasses the HLSL writer. Check the
// actual vertex, fragment and compute entry points without a Windows host.
func TestDXILTargets(t *testing.T) {
	count := 0
	for text, name := range builtinTargetSources(t) {
		t.Run(name, func(t *testing.T) {
			m, _, err := wgsl.Parse(text, wgsl.ParseOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, ep := range m.EntryPoints {
				opts := dxil.DefaultOptions()
				opts.ShaderModel = backend.ShaderModel{Major: 6, Minor: 6}
				opts.EntryPoint = &backend.EntryPointSelector{Name: ep.Name, Stage: ep.Stage}
				blob, _, err := dxil.Compile(m, opts)
				if err != nil {
					t.Fatalf("%s: %v", ep.Name, err)
				}
				if err := dxil.Validate(blob, dxil.ValidateBitcode); err != nil {
					t.Fatalf("%s: invalid DXIL container: %v", ep.Name, err)
				}
				count++
			}
		})
	}
	t.Logf("%d DXIL entry points", count)
}
