package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type deformationCompute struct {
	rest, params gfx.BufferID
	layout       gfx.BindGroupLayoutID
	group        gfx.BindGroupID
	pipe         gfx.PipelineID
	cmd          gfx.CommandList
	bound        float32
}

func (c *deformationCompute) free(r *Renderer) {
	r.Defer(c.group.Resource())
	r.Defer(c.pipe.Resource())
	r.Defer(c.layout.Resource())
	r.Defer(c.params.Resource())
	r.Defer(c.rest.Resource())
	*c = deformationCompute{}
}

func (c *deformationCompute) init(r *Renderer, output gfx.BufferID, rest []byte, effect Deformation) error {
	const label = "mesh.deformation"
	l := &r.limits
	// Both storage bindings cover every vertex. The shader indexes 32-bit
	// words and one invocation owns all twelve words of its vertex.
	if uint64(len(rest)) > r.cullLimit() || uint64(len(rest)/4) > math.MaxUint32 {
		return gfx.ErrUnsupported
	}
	groups := (uint64(len(rest)/meshVertexStride) + 63) / 64
	if groups > l.MaxComputeWorkgroupsPerDimension || r.checkWorkgroup(label, 64, 1) != nil {
		return gfx.ErrUnsupported
	}
	// Metal may report zero for the optional non-sampler limit.
	if min(l.MaxBindGroups, l.MaxBindGroupsPlusVertexBuffers, l.MaxUniformBuffersPerShaderStage) == 0 ||
		l.MaxBindingsPerBindGroup < 3 || l.MaxStorageBuffersPerShaderStage < 2 || l.MaxUniformBufferBindingSize < 32 ||
		l.MaxNonSamplerBindings != 0 && l.MaxNonSamplerBindings < 3 {
		return gfx.ErrUnsupported
	}
	sh, err := r.dev.CreateShader(&gfx.ShaderDesc{Label: label, WGSL: deformationShader + effect.WGSL})
	if err != nil {
		return err
	}
	defer r.Defer(sh.Resource())
	c.layout, err = r.dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: label, Entries: []gfx.BindingLayout{
		{Binding: 0, Type: gfx.BindingReadOnlyStorageBuffer, Visibility: gfx.StageCompute},
		{Binding: 1, Type: gfx.BindingStorageBuffer, Visibility: gfx.StageCompute},
		{Binding: 2, Type: gfx.BindingUniformBuffer, MinBindingSize: 32, Visibility: gfx.StageCompute},
	}})
	if err != nil {
		return err
	}
	c.pipe, err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: label, Shader: sh, Entry: "cs_vertex_effect", BindGroupLayouts: []gfx.BindGroupLayoutID{c.layout}})
	if err != nil {
		return err
	}
	c.rest, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".rest", Size: uint64(len(rest)), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		return err
	}
	if err = r.dev.WriteBuffer(c.rest, 0, rest); err != nil {
		return err
	}
	c.params, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".controls", Size: 32, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return err
	}
	c.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: c.layout, Entries: []gfx.BindGroupEntry{
		{Binding: 0, Buffer: c.rest}, {Binding: 1, Buffer: output}, {Binding: 2, Buffer: c.params, Size: 32},
	}})
	if err != nil {
		return err
	}
	c.cmd.BeginCompute()
	c.cmd.SetPipeline(c.pipe)
	c.cmd.SetBindGroup(0, c.group)
	c.cmd.Dispatch(uint32(groups), 1, 1)
	c.cmd.EndPass()
	c.bound = effect.MaxDisplacement * effect.MaxDisplacement
	return nil
}

func (c *deformationCompute) dispatch(r *Renderer, controls mgl32.Vec4) error {
	var data [32]byte
	putFloats(data[:], controls[:])
	putF32(data[16:], c.bound)
	if err := r.dev.WriteBuffer(c.params, 0, data[:]); err != nil {
		return err
	}
	index, err := r.dev.Submit(&c.cmd)
	if err == nil {
		r.last = index
	}
	return err
}

const deformationShader = `
struct DeformedVertex {
    position: vec3<f32>,
    normal: vec3<f32>,
}
struct VertexControls {
    values: vec4<f32>,
    bound: f32,
}
@group(0) @binding(0) var<storage,read> rest_vertices: array<f32>;
@group(0) @binding(1) var<storage,read_write> live_vertices: array<f32>;
@group(0) @binding(2) var<uniform> vertex_controls: VertexControls;

@compute @workgroup_size(64)
fn cs_vertex_effect(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= arrayLength(&rest_vertices) / 12u) {return;}
    let k = id.x * 12u;
    let p = vec3<f32>(rest_vertices[k], rest_vertices[k+1u], rest_vertices[k+2u]);
    let n = vec3<f32>(rest_vertices[k+3u], rest_vertices[k+4u], rest_vertices[k+5u]);
    let deformed = deform_vertex(id.x, p, n, vertex_controls.values);
    let shift = deformed.position - p;
    let valid = dot(shift,shift) <= vertex_controls.bound && dot(deformed.normal,deformed.normal) <= 3.4028234e38;
    let pos = select(p,deformed.position,valid);
    let norm = select(n,deformed.normal,valid);
    live_vertices[k] = pos.x;
    live_vertices[k+1u] = pos.y;
    live_vertices[k+2u] = pos.z;
    live_vertices[k+3u] = norm.x;
    live_vertices[k+4u] = norm.y;
    live_vertices[k+5u] = norm.z;
}
`
