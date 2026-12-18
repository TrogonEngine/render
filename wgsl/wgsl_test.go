package wgsl

import (
	"strings"
	"testing"
)

const sample = `
// A comment with struct Fake { x: f32 } in it.
#ifdef SOMETHING
struct Inner { a: vec3<f32>, b: f32, };
struct Light { pos: vec3<f32>, color: vec4<f32>, };
struct Frame {
    m: mat4x4<f32>,
    v: vec3<f32>,
    s: f32,
    n: mat3x3<f32>,
    c: vec4<u32>,
    lights: array<Light, 4>,
    inner: Inner,
    tail: vec2<f32>,
};
@group(0) @binding(0) var<uniform> frame: Frame;
@group(0) @binding(1) var tex: texture_2d<f32>;
@group(0) @binding(2) var samp: sampler_comparison;
const K: f32 = 1.0;
fn f(x: f32) -> f32 { var a = array<vec2<f32>, 3>(vec2<f32>(0.0), vec2<f32>(1.0), vec2<f32>(2.0)); return a[0].x + x; }
`

func TestLayout(t *testing.T) {
	var m Module
	if err := m.Parse("sample.wgsl", sample); err != nil {
		t.Fatal(err)
	}
	if len(m.Structs) != 3 || len(m.Bindings) != 3 || m.Struct("Fake") != nil {
		t.Fatalf("parsed %d structs, %d bindings", len(m.Structs), len(m.Bindings))
	}
	l, err := m.Layout(m.Struct("Frame"))
	if err != nil {
		t.Fatal(err)
	}
	// m 0..64; v 64..76 (vec3: 12 bytes, align 16); s packs at 76; n
	// (mat3x3: 3 columns of 16) at 80..128; c at 128; lights: Light is 32
	// bytes (vec3 at 0, vec4 at 16), stride 32, at 144..272; inner (16
	// bytes) at 272; tail at 288; size rounded to 16: 304.
	want := map[string]int{"m": 0, "v": 64, "s": 76, "n": 80, "c": 128, "lights": 144, "inner": 272, "tail": 288}
	for _, f := range l.Fields {
		if want[f.Name] != f.Offset {
			t.Errorf("%s at %d, want %d", f.Name, f.Offset, want[f.Name])
		}
	}
	if l.Size != 304 || l.Align != 16 {
		t.Errorf("size %d align %d, want 304 and 16", l.Size, l.Align)
	}
	hs, err := m.HostStructs()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range hs {
		names = append(names, s.Name)
	}
	if strings.Join(names, " ") != "Inner Light Frame" {
		t.Fatalf("host structs %v", names)
	}
	if !l.Equal(l) {
		t.Fatal("a layout differs from itself")
	}
}

func TestUniformRules(t *testing.T) {
	for _, src := range []string{
		"struct S { a: array<f32, 4>, };\n@group(0) @binding(0) var<uniform> u: S;",
		"struct T { a: f32, };\nstruct S { t: T, b: f32, };\n@group(0) @binding(0) var<uniform> u: S;",
	} {
		var m Module
		if err := m.Parse("u.wgsl", src); err != nil {
			t.Fatal(err)
		}
		if _, err := m.HostStructs(); err == nil || !strings.Contains(err.Error(), "uniform rule") {
			t.Errorf("%q: %v", src, err)
		}
	}
	// Storage buffers do not need the uniform rules.
	var m Module
	if err := m.Parse("s.wgsl", "struct S { a: array<f32, 4>, };\n@group(0) @binding(0) var<storage, read> u: S;"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HostStructs(); err != nil {
		t.Fatal(err)
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{
		"struct S { @align(16) a: f32, };",
		"struct S { a: f32, };\nstruct S { b: f32, };",
		"struct S { a f32 };",
	} {
		var m Module
		if err := m.Parse("bad.wgsl", src); err == nil {
			t.Errorf("%q parsed", src)
		} else if !strings.Contains(err.Error(), "bad.wgsl") {
			t.Errorf("%q: error %v does not name the file", src, err)
		}
	}
}

func TestGenerate(t *testing.T) {
	srcs := []Source{
		{"b.wgsl", "#include \"a.wgsl\"\n@group(1) @binding(0) var<uniform> pass_data: Pass;\n@group(1) @binding(1) var shadow: texture_depth_2d_array;\n@group(1) @binding(2) var cmp: sampler_comparison;\n"},
		{"a.wgsl", "struct Pass { view_proj: mat4x4<f32>, counts: vec4<u32>, light: vec3<f32>, range: f32, };\n"},
	}
	code, err := Generate("render", srcs)
	if err != nil {
		t.Fatal(err)
	}
	out := string(code)
	for _, want := range []string{
		"type gpuPass struct", "ViewProj mgl32.Mat4", "Counts   [4]uint32", "const gpuPassSize = 96",
		"func layoutB() gfx.BindGroupLayoutDesc", "Sample: gfx.SampleDepth, View: gfx.TextureDim2DArray",
		"Type: gfx.BindingComparisonSampler", "type bBindings struct", "const groupB = 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("generated code lacks %q:\n%s", want, out)
		}
	}
	again, _ := Generate("render", []Source{srcs[1], srcs[0]})
	if string(again) != out {
		t.Error("output depends on the order of the sources")
	}
	if _, err := Generate("render", []Source{{"x.wgsl", "@group(0) @binding(0) var<uniform> a: A;\n@group(1) @binding(1) var t: texture_2d<f32>;\nstruct A { x: vec4<f32>, };"}}); err == nil {
		t.Error("bindings of two groups in one file accepted")
	}
}

func TestMultisampledBindings(t *testing.T) {
	code, err := Generate("render", []Source{{"samples.wgsl", `
@group(2) @binding(0) var scene_z: texture_depth_multisampled_2d;
@group(2) @binding(1) var scene_rgb: texture_multisampled_2d<f32>;
@group(2) @binding(2) var resolved: texture_2d<f32>;
`}})
	if err != nil {
		t.Fatal(err)
	}
	s := string(code)
	if strings.Count(s, "Multisampled: true") != 2 ||
		!strings.Contains(s, "Sample: gfx.SampleDepth, View: gfx.TextureDim2D, Multisampled: true") ||
		!strings.Contains(s, "Sample: gfx.SampleUnfilterableFloat, View: gfx.TextureDim2D, Multisampled: true") {
		t.Fatalf("incorrect multisample texture bindings:\n%s", s)
	}
	if _, err := Generate("render", []Source{{"int.wgsl", "@group(2) @binding(0) var data: texture_multisampled_2d<u32>;"}}); err == nil {
		t.Fatal("accepted an unsupported sample type")
	}
}
