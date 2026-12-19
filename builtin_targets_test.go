//go:build !js

package render

import (
	"encoding/binary"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/internal/builtinshader"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/shader/backend"
	"github.com/trogonengine/shader/hlsl"
	"github.com/trogonengine/shader/ir"
	"github.com/trogonengine/shader/msl"
	"github.com/trogonengine/shader/spirv"
	"github.com/trogonengine/shader/valid"
	"github.com/trogonengine/shader/wgsl"
)

// Enumerate the renderer's own registered programs, including lazy morph
// variants, and each compute module. Deduplicate by expanded source as
// the renderer does, keeping reproducible names for failures.
func builtinTargetSources(t *testing.T) map[string]string {
	t.Helper()
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.registerMorphs(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetSurfaceDecals(func(gfx.Decal) bool { return true }); err != nil {
		t.Fatal(err)
	}
	src := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(r.cache.programs)) {
		p := r.cache.programs[name]
		if !p.where.builtin {
			continue
		}
		for mask := uint32(0); mask < 1<<len(p.src.Features); mask++ {
			text, err := preprocess(p.src.WGSL, func(k string) bool {
				i := slices.Index(p.src.Features, k)
				return i >= 0 && mask&(1<<i) != 0
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := src[text]; !ok {
				src[text] = variantLabel(name, mask)
			}
		}
	}
	for _, file := range []string{"cull.wgsl", "hzb.wgsl", "rt.wgsl"} {
		text, _ := builtinFile(file)
		s, err := expand(file, text, nil)
		if err != nil {
			t.Fatal(err)
		}
		text, err = preprocess(s.text, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		src[text] = file
	}
	return src
}

func moduleBindings(m *ir.Module) map[ir.ResourceBinding]ir.AddressSpace {
	bindings := make(map[ir.ResourceBinding]ir.AddressSpace)
	for _, v := range m.GlobalVariables {
		if v.Binding != nil {
			bindings[*v.Binding] = v.Space
		}
	}
	return bindings
}

// Run the public shader reader and target writers used by the Go HALs.
// The native adapter supplies the layout and invokes the OS compiler;
// those steps are exercised separately by the parity tests.
func TestBuiltinShaderTargets(t *testing.T) {
	sources := builtinTargetSources(t)
	var morphs, skinnedMorphs, stages int
	for text, name := range sources {
		t.Run(name, func(t *testing.T) {
			original, _, err := wgsl.Parse(text, wgsl.ParseOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := valid.Validate(original, valid.Options{}); err != nil {
				t.Fatal(err)
			}
			code, err := builtinshader.Compile(gfx.BackendDX12, true, text)
			if err != nil {
				t.Fatal(err)
			}
			metal, err := builtinshader.Compile(gfx.BackendMetal, true, text)
			if err != nil || !slices.Equal(code, metal) {
				t.Fatal("backend inputs differ", err)
			}
			if len(code) == 0 {
				t.Fatal("unexpected WGSL fallback")
			}
			if strings.Contains(name, ".morph") {
				morphs++
				if strings.Contains(name, ".skin.morph") {
					skinnedMorphs++
				}
			}
			data := make([]byte, 4*len(code))
			for i, w := range code {
				binary.LittleEndian.PutUint32(data[i*4:], w)
			}
			m, _, err := spirv.Parse(data, spirv.ParseOptions{KeepCoordinateSpace: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := valid.Validate(m, valid.Options{Capabilities: valid.CapAll}); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(moduleBindings(original), moduleBindings(m)) {
				t.Fatal("resource bindings changed in SPIR-V")
			}
			if len(m.EntryPoints) == 0 || len(m.EntryPoints) != len(original.EntryPoints) {
				t.Fatal("missing entry points")
			}
			for _, ep := range original.EntryPoints {
				if !slices.ContainsFunc(m.EntryPoints, func(got ir.EntryPoint) bool {
					return ep.Stage == got.Stage && ep.Name == got.Name && (ep.Stage != ir.StageCompute || ep.Workgroup == got.Workgroup)
				}) {
					t.Fatal("stage or workgroup changed", ep.Name)
				}
				selector := &backend.EntryPointSelector{Name: ep.Name, Stage: ep.Stage}
				h, hi, err := hlsl.Compile(m, hlsl.Options{EntryPoint: selector})
				if err != nil || hi.EntryPointNames[ep.Name] == "" || !strings.Contains(h, hi.EntryPointNames[ep.Name]) {
					t.Fatalf("HLSL %s: %v", ep.Name, err)
				}
				s, si, err := msl.Compile(m, msl.Options{EntryPoint: selector})
				if err != nil || si.EntryPointNames[ep.Name] == "" || !strings.Contains(s, si.EntryPointNames[ep.Name]) {
					t.Fatalf("MSL %s: %v", ep.Name, err)
				}
				stages++
			}
		})
	}
	if skinnedMorphs == 0 || morphs == skinnedMorphs {
		t.Fatal("missing static or skinned morph coverage")
	}
	t.Logf("%d distinct SPIR-V modules including %d morph variants, %d entry points compiled to each target", len(sources), morphs, stages)
}
