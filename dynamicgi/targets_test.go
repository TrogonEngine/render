//go:build !js

package dynamicgi

import (
	"testing"

	"github.com/trogonengine/render/dynamicgi/photometry"
	"github.com/trogonengine/render/dynamicgi/windfield"
	"github.com/trogonengine/render/internal/shadertest"
	"github.com/trogonengine/shader/backend"
	"github.com/trogonengine/shader/dxil"
	"github.com/trogonengine/shader/hlsl"
	"github.com/trogonengine/shader/msl"
	shaderValid "github.com/trogonengine/shader/valid"
	"github.com/trogonengine/shader/wgsl"
)

// GI uses WGSL directly, including on the optional SPIR-V graphics path.
// Translate every entry point, including skinning and sparse tree refits.
func TestProbeShaderTargets(t *testing.T) {
	for name, source := range map[string]string{
		"probes": geometryShader + photometry.WGSL + probeShader,
		"build":  geometryShader + buildShader,
		"skin":   geometryShader + skinShader + windfield.WGSL,
	} {
		t.Run(name, func(t *testing.T) {
			m, _, err := wgsl.Parse(source, wgsl.ParseOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := shaderValid.Validate(m, shaderValid.Options{}); err != nil {
				t.Fatal(err)
			}
			if len(m.EntryPoints) == 0 {
				t.Fatal("no compute entry points")
			}
			bounds := backend.BoundsCheckPolicies{BindingArray: backend.BoundsCheckUnchecked}
			for _, ep := range m.EntryPoints {
				selector := &backend.EntryPointSelector{Name: ep.Name, Stage: ep.Stage}
				// The DX12 HAL passes num_workgroups via root constants
				// after the tree builder's step uniform.
				h, info, err := hlsl.Compile(m, hlsl.Options{
					EntryPoint:              selector,
					ShaderModel:             backend.ShaderModel{Major: 5, Minor: 1},
					SpecialConstantsBinding: &hlsl.BindTarget{Register: 1},
					BoundsCheckPolicies:     bounds,
				})
				if err != nil || h == "" || info.EntryPointNames[ep.Name] == "" {
					t.Fatalf("HLSL %s: %v", ep.Name, err)
				}
				shadertest.HLSL(t, ep.Stage, info.EntryPointNames[ep.Name], h)
				s, mi, err := msl.Compile(m, msl.Options{
					EntryPoint: selector, LangVersion: msl.Version{Major: 3, Minor: 2},
					BoundsCheckPolicies: bounds,
				})
				if err != nil || s == "" || mi.EntryPointNames[ep.Name] == "" {
					t.Fatalf("MSL %s: %v", ep.Name, err)
				}
				for _, minor := range []uint8{0, 5} {
					blob, _, err := dxil.Compile(m, dxil.Options{
						EntryPoint: selector, ShaderModel: backend.ShaderModel{Major: 6, Minor: minor},
						SpecialConstantsBinding: &dxil.BindTarget{Register: 1},
						BoundsCheckPolicies:     bounds,
					})
					if err != nil {
						t.Fatalf("DXIL %s SM 6.%d: %v", ep.Name, minor, err)
					}
					if err := dxil.Validate(blob, dxil.ValidateBitcode); err != nil {
						t.Fatalf("invalid DXIL %s SM 6.%d: %v", ep.Name, minor, err)
					}
					shadertest.DXIL(t, ep.Name, minor, blob)
				}
				t.Logf("%s translated to HLSL 5.1 and MSL 3.2, DXIL 6.0 and 6.5 checked", ep.Name)
			}
		})
	}
}
