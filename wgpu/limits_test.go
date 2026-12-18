package wgpu

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func requireLimit(t *testing.T, err error, name string) {
	t.Helper()
	if !errors.Is(err, gfx.ErrUnsupported) || !strings.Contains(err.Error(), name) {
		t.Fatalf("expected unsupported %s, got %v", name, err)
	}
}

func TestPassResourceLimits(t *testing.T) {
	d := openTest(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	l := &d.caps.Limits
	_, err := d.CreateBuffer(&gfx.BufferDesc{Label: "positions", Size: l.MaxBufferSize + 4, Usage: gfx.BufferVertex})
	requireLimit(t, err, "MaxBufferSize")
	for _, tc := range []struct {
		w, layers, mips uint32
		name            string
	}{
		{uint32(l.MaxTextureDimension2D) + 1, 1, 1, "MaxTextureDimension2D"},
		{1, uint32(l.MaxTextureArrayLayers) + 1, 1, "MaxTextureArrayLayers"},
		{1, 1, math.MaxUint32, "mip"},
	} {
		_, err = d.CreateTexture(&gfx.TextureDesc{Label: "atlas", Width: tc.w, Height: 1, Layers: tc.layers, MipLevels: tc.mips})
		requireLimit(t, err, tc.name)
	}
	_, err = d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Entries: []gfx.BindingLayout{{Binding: math.MaxUint32}}})
	requireLimit(t, err, "MaxBindingsPerBindGroup")
	_, err = d.CreatePipeline(&gfx.PipelineDesc{VertexBuffers: []gfx.VertexBufferLayout{{Attributes: []gfx.VertexAttribute{{Location: math.MaxUint32}}}}})
	requireLimit(t, err, "MaxVertexAttributes")
	_, err = d.CreatePipeline(&gfx.PipelineDesc{VertexBuffers: []gfx.VertexBufferLayout{{Stride: uint32(l.MaxVertexBufferArrayStride) + 4}}})
	requireLimit(t, err, "MaxVertexBufferArrayStride")
	_, err = d.CreateComputePipeline(&gfx.ComputePipelineDesc{BindGroupLayouts: make([]gfx.BindGroupLayoutID, l.MaxBindGroups+1)})
	requireLimit(t, err, "MaxBindGroups")
	var cmd gfx.CommandList
	cmd.BeginCompute()
	cmd.Dispatch(1, 1, uint32(l.MaxComputeWorkgroupsPerDimension)+1)
	cmd.EndPass()
	_, err = d.Submit(&cmd)
	requireLimit(t, err, "MaxComputeWorkgroupsPerDimension")
}

func TestPassBindingLimitsAcrossGroups(t *testing.T) {
	d := openTest(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	sh, err := d.CreateShader(&gfx.ShaderDesc{Label: "constant", WGSL: "@compute @workgroup_size(1) fn main() {}"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(sh.Resource())
	entries := []gfx.BindingLayout{{Binding: 0, Type: gfx.BindingReadOnlyStorageBuffer, Visibility: gfx.StageCompute}}
	l, err := d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "view", Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(l.Resource())
	// The descriptor belongs to the caller. Reusing it must not change
	// validation of a previously created layout.
	entries[0].Type = gfx.BindingSampler
	d.caps.Limits.MaxStorageBuffersPerShaderStage = 1
	_, err = d.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "cull", Entry: "main", Shader: sh, BindGroupLayouts: []gfx.BindGroupLayoutID{l, l}})
	requireLimit(t, err, "MaxStorageBuffersPerShaderStage")
	if !strings.Contains(err.Error(), "cull compute") {
		t.Fatal(err)
	}
	p, err := d.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "cull", Entry: "main", Shader: sh, BindGroupLayouts: []gfx.BindGroupLayoutID{l}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(p.Resource())

	b, err := d.CreateBuffer(&gfx.BufferDesc{Label: "lights", Size: 512, Usage: gfx.BufferStorage})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(b.Resource())
	d.caps.Limits.MaxStorageBufferBindingSize = 256
	g := gfx.BindGroupDesc{Label: "lit", Layout: l, Entries: []gfx.BindGroupEntry{{Buffer: b}}}
	_, err = d.CreateBindGroup(&g)
	requireLimit(t, err, "MaxStorageBufferBindingSize")
	g.Entries[0].Offset = math.MaxUint64
	_, err = d.CreateBindGroup(&g)
	requireLimit(t, err, "exceeds buffer")
	g.Entries[0].Offset = 256
	group, err := d.CreateBindGroup(&g)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(group.Resource())
}

func TestPassStageVisibility(t *testing.T) {
	l := gfx.BaselineLimits()
	l.MaxStorageBuffersPerShaderStage = 1
	l.MaxNonSamplerBindings = 0 // Metal reports no extension.
	var u layoutUsage
	u.add([]gfx.BindingLayout{{Type: gfx.BindingStorageBuffer, Visibility: gfx.StageCompute}, {Type: gfx.BindingReadOnlyStorageBuffer, Visibility: gfx.StageFragment}})
	if err := u.check("lit", &l); err != nil {
		t.Fatal(err)
	}
	u.add([]gfx.BindingLayout{{Type: gfx.BindingReadOnlyStorageBuffer, Visibility: gfx.StageVertex}})
	requireLimit(t, u.check("lit", &l), "lit vertex")
}
