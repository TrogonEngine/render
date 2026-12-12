package wgpu

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// A compute pass writes a draw's arguments and its colour; the render pass
// draws indirectly from them: the GPU decides what is drawn.
func TestComputeDrivesIndirectDraw(t *testing.T) {
	d := openTest(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	var free []gfx.Resource
	must := func(r gfx.Resource, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		free = append(free, r)
	}
	defer func() {
		for i := len(free) - 1; i >= 0; i-- {
			if err := d.Release(free[i]); err != nil {
				t.Error(err)
			}
		}
	}()
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "rt", Width: 8, Height: 8, Format: gfx.FormatRGBA8Unorm,
		Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc})
	must(tex.Resource(), err)
	args, err := d.CreateBuffer(&gfx.BufferDesc{Label: "args", Size: 16, Usage: gfx.BufferStorage | gfx.BufferIndirect})
	must(args.Resource(), err)
	color, err := d.CreateBuffer(&gfx.BufferDesc{Label: "color", Size: 16, Usage: gfx.BufferStorage})
	must(color.Resource(), err)

	cl, err := d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "c", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer},
		{Binding: 1, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer},
	}})
	must(cl.Resource(), err)
	rl, err := d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "r", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageFragment, Type: gfx.BindingReadOnlyStorageBuffer},
	}})
	must(rl.Resource(), err)
	cg, err := d.CreateBindGroup(&gfx.BindGroupDesc{Label: "c", Layout: cl, Entries: []gfx.BindGroupEntry{
		{Binding: 0, Buffer: args}, {Binding: 1, Buffer: color}}})
	must(cg.Resource(), err)
	rg, err := d.CreateBindGroup(&gfx.BindGroupDesc{Label: "r", Layout: rl, Entries: []gfx.BindGroupEntry{{Binding: 0, Buffer: color}}})
	must(rg.Resource(), err)

	csh, err := d.CreateShader(&gfx.ShaderDesc{Label: "cs", WGSL: `
@group(0) @binding(0) var<storage, read_write> args: array<u32, 4>;
@group(0) @binding(1) var<storage, read_write> color: vec4<f32>;
@compute @workgroup_size(1) fn main() {
    args[0] = 3u; args[1] = 1u; args[2] = 0u; args[3] = 0u;
    color = vec4<f32>(0.0, 1.0, 0.25, 1.0);
}
`})
	must(csh.Resource(), err)
	cp, err := d.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "cs", Shader: csh, Entry: "main",
		BindGroupLayouts: []gfx.BindGroupLayoutID{cl}})
	must(cp.Resource(), err)
	rsh, err := d.CreateShader(&gfx.ShaderDesc{Label: "rs", WGSL: `
@group(0) @binding(0) var<storage, read> color: vec4<f32>;
@vertex fn vs(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    var p = array<vec2<f32>, 3>(vec2(-1.0, -1.0), vec2(3.0, -1.0), vec2(-1.0, 3.0));
    return vec4<f32>(p[i], 0.0, 1.0);
}
@fragment fn fs() -> @location(0) vec4<f32> { return color; }
`})
	must(rsh.Resource(), err)
	rp, err := d.CreatePipeline(&gfx.PipelineDesc{Label: "rs", Shader: rsh, VertexEntry: "vs", FragmentEntry: "fs",
		ColorFormat: gfx.FormatRGBA8Unorm, BindGroupLayouts: []gfx.BindGroupLayoutID{rl}})
	must(rp.Resource(), err)

	l := &gfx.CommandList{}
	l.BeginCompute()
	l.SetPipeline(cp)
	l.SetBindGroup(0, cg)
	l.Dispatch(1, 1, 1)
	l.EndPass()
	l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: tex, Clear: gfx.Color{R: 1, A: 1}}})
	l.SetPipeline(rp)
	l.SetBindGroup(0, rg)
	l.DrawIndirect(args, 0)
	l.EndPass()
	idx, err := d.Submit(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Wait(idx); err != nil {
		t.Fatal(err)
	}
	px := make([]byte, 8*8*4)
	if err := d.ReadTexture(tex, px); err != nil {
		t.Fatal(err)
	}
	if px[0] != 0 || px[1] != 255 || px[2] < 63 || px[2] > 64 {
		t.Fatalf("pixel %v, want the computed green (0, 255, 64): the indirect draw did not run", px[:4])
	}

	// A draw in a compute pass is refused.
	bad := &gfx.CommandList{}
	bad.BeginCompute()
	bad.Draw(3, 1, 0, 0)
	bad.EndPass()
	if _, err := d.Submit(bad); err == nil {
		t.Fatal("a draw in a compute pass was accepted")
	}
}
