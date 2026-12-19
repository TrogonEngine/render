//go:build !js

package wgpu

import (
	"encoding/binary"
	"math/bits"
	"slices"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/render/internal/builtinshader"
)

// The two counts exercise a whole word and the offset to a sparse morph
// delta. Both occur at runtime, so constant folding cannot hide a failure.
const countShader = `
@group(0) @binding(0) var<storage, read_write> masks: array<u32>;
fn rank(mask:u32, index:u32) -> u32 {
    let bit = 1u << (index & 31u);
    return countOneBits(mask & (bit - 1u));
}
@compute @workgroup_size(64) fn main(@builtin(global_invocation_id) id:vec3<u32>) {
    let mask = masks[id.x];
    masks[id.x] = countOneBits(mask) | (rank(mask, id.x) << 8u);
}`

func TestCrossBitCount(t *testing.T) {
	compile := func(backend gfx.Backend, source string) []uint32 {
		t.Helper()
		words, err := builtinshader.Compile(backend, true, source)
		if err != nil {
			t.Fatal(err)
		}
		return words
	}
	counts := func(words []uint32) int {
		got := 0
		for i := 5; i < len(words); {
			n := int(words[i] >> 16)
			if n == 0 || n > len(words)-i {
				t.Fatal("invalid instruction size", n)
			}
			if uint16(words[i]) == 205 {
				got++
			}
			i += n
		}
		return got
	}
	if counts(compile(gfx.BackendVulkan, countShader)) != 2 {
		t.Fatal("native Vulkan must retain both OpBitCount instructions")
	}
	code := compile(gfx.BackendDX12, countShader)
	if len(code) == 0 || counts(code) != 0 || !slices.Equal(code, compile(gfx.BackendMetal, countShader)) {
		t.Fatal("inconsistent cross backend lowering")
	}
	for _, source := range []string{
		"@compute @workgroup_size(1) fn main(@builtin(global_invocation_id) i:vec3<u32>) {let n=countOneBits(i);}",
		"@compute @workgroup_size(1) fn main(@builtin(global_invocation_id) i:vec3<u32>) {let n=countOneBits(i32(i.x));}",
	} {
		if counts(compile(gfx.BackendVulkan, source)) != 1 || compile(gfx.BackendDX12, source) != nil {
			t.Fatal("unsupported overload must stay on WGSL")
		}
	}
}

func TestVulkanCrossBitCount(t *testing.T) { checkCrossBitCount(t, gfx.BackendVulkan) }
func TestDX12CrossBitCount(t *testing.T)   { checkCrossBitCount(t, gfx.BackendDX12) }
func TestMetalCrossBitCount(t *testing.T)  { checkCrossBitCount(t, gfx.BackendMetal) }

// On Vulkan, run the exact module destined for the cross backends.
// DX12 and Metal also exercise the target writers and native compilers.
func checkCrossBitCount(t *testing.T, backend gfx.Backend) {
	t.Helper()
	if testBackend() != backend {
		t.Skipf("set GOD3_GFX_BACKEND=%s", backend)
	}
	t.Setenv("TROGON_CROSS_SPIRV", "1")
	t.Setenv("GOGPU_DX12_DXIL", "")
	d, err := Open(Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	keep := func(id gfx.Resource, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := d.Release(id); err != nil {
				t.Error(err)
			}
		})
	}
	if d.Caps().Backend != backend || !d.BuiltinSPIRV() {
		t.Fatal("expected SPIR-V device", backend, d.Caps())
	}
	caps := d.Caps()
	t.Log(caps.String())
	target := backend
	if target == gfx.BackendVulkan {
		target = gfx.BackendDX12
	}
	words, err := builtinshader.Compile(target, true, countShader)
	if err != nil || len(words) == 0 {
		t.Fatal("missing cross shader", err)
	}
	shader, err := d.createModule(&gw.ShaderModuleDescriptor{Label: "morph rank", SPIRV: words})
	keep(shader.Resource(), err)
	layout, err := d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Entries: []gfx.BindingLayout{{Binding: 0, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer}}})
	keep(layout.Resource(), err)
	pipe, err := d.CreateComputePipeline(&gfx.ComputePipelineDesc{Shader: shader, Entry: "main", BindGroupLayouts: []gfx.BindGroupLayoutID{layout}})
	keep(pipe.Resource(), err)
	// Sweep all 16-bit suffixes with varied high bits, then exercise
	// each possible single-bit and all-but-one-bit mask.
	const n = 1<<16 + 64
	masks := make([]uint32, n)
	for i := range 1 << 16 {
		masks[i] = uint32(i) | (uint32(i) * 0x9e3779b9 & 0xffff0000)
	}
	for i := range 32 {
		masks[n-64+i] = 1 << i
		masks[n-32+i] = ^uint32(1 << i)
	}
	masks[(1<<16)-1] = ^uint32(0)
	data := make([]byte, 4*n)
	for i, mask := range masks {
		binary.LittleEndian.PutUint32(data[4*i:], mask)
	}
	buf, err := d.CreateBuffer(&gfx.BufferDesc{Size: uint64(len(data)), Usage: gfx.BufferStorage | gfx.BufferCopySrc | gfx.BufferCopyDst})
	keep(buf.Resource(), err)
	if err := d.WriteBuffer(buf, 0, data); err != nil {
		t.Fatal(err)
	}
	group, err := d.CreateBindGroup(&gfx.BindGroupDesc{Layout: layout, Entries: []gfx.BindGroupEntry{{Binding: 0, Buffer: buf}}})
	keep(group.Resource(), err)
	var cmd gfx.CommandList
	cmd.BeginCompute()
	cmd.SetPipeline(pipe)
	cmd.SetBindGroup(0, group)
	cmd.Dispatch(n/64, 1, 1)
	cmd.EndPass()
	idx, err := d.Submit(&cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Wait(idx); err != nil {
		t.Fatal(err)
	}
	if err := d.ReadBuffer(buf, 0, data); err != nil {
		t.Fatal(err)
	}
	for i, mask := range masks {
		rank := bits.OnesCount32(mask & ((1 << (i & 31)) - 1))
		want := uint32(bits.OnesCount32(mask) | rank<<8)
		if got := binary.LittleEndian.Uint32(data[4*i:]); got != want {
			t.Fatalf("mask %08x bit %d: got %x want %x", mask, i&31, got, want)
		}
	}
}
