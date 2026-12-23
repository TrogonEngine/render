package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
)

type neuralPipelines struct {
	layout       gfx.BindGroupLayoutID
	pipes        [2]gfx.PipelineID
	sampleLayout gfx.BindGroupLayoutID
	resident     map[gfx.TextureID]residentNeural
}

func (n *neuralPipelines) free(r *Renderer) {
	for _, texture := range n.resident {
		texture.free(r)
	}
	r.Defer(n.sampleLayout.Resource())
	for _, pipe := range n.pipes {
		r.Defer(pipe.Resource())
	}
	r.Defer(n.layout.Resource())
	*n = neuralPipelines{}
}

// The header is rewritten only when top mips were omitted. In that case
// the block slice points directly into the original compressed payload.
func (r *Renderer) neuralBuffer(label string, payload, prefix, blocks []byte) (gfx.BufferID, error) {
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".compressed", Size: uint64(len(prefix) + len(blocks)), Usage: gfx.BufferCopyDst | gfx.BufferStorage, Tag: gfx.MemTexture})
	if err != nil {
		return 0, err
	}
	if len(payload) == len(prefix)+len(blocks) {
		err = r.dev.WriteBuffer(buf, 0, payload)
	} else if err = r.dev.WriteBuffer(buf, 0, prefix); err == nil {
		err = r.dev.WriteBuffer(buf, uint64(len(prefix)), blocks)
	}
	if err != nil {
		r.Defer(buf.Resource())
		return 0, err
	}
	return buf, nil
}

func (r *Renderer) neuralPipeline(format gfx.TextureFormat) (gfx.PipelineID, error) {
	n := &r.neural
	i := 0
	if format.IsSRGB() {
		i = 1
	}
	if id := n.pipes[i]; id != 0 {
		return id, nil
	}
	const name = "neural_decode.wgsl"
	src, _ := builtinFile(name)
	expanded, err := expand(name, src, nil)
	if err != nil {
		return 0, err
	}
	sh, err := r.dev.CreateShader(&gfx.ShaderDesc{Label: name, WGSL: expanded.text})
	if err != nil {
		return 0, expanded.locate(err)
	}
	defer r.Defer(sh.Resource())
	if n.layout == 0 {
		layout := layoutNeuralDecode()
		n.layout, err = r.dev.CreateBindGroupLayout(&layout)
		if err != nil {
			return 0, err
		}
	}
	id, err := r.dev.CreatePipeline(&gfx.PipelineDesc{Label: name, Shader: sh, VertexEntry: "vs_decode", FragmentEntry: "fs_decode",
		BindGroupLayouts: []gfx.BindGroupLayoutID{n.layout}, Topology: gfx.TriangleList, Cull: gfx.CullNone, ColorFormat: format, Blend: gfx.BlendOpaque})
	if err == nil {
		n.pipes[i] = id
	}
	return id, err
}

// UploadNeuralTextureGPU sends the compressed bytes to a desktop GPU and
// reconstructs each resident mip directly into the material texture. Call
// between frames. Only ray coverage and lighting proxies require CPU data.
func (r *Renderer) UploadNeuralTextureGPU(label string, payload []byte) (gfx.TextureID, error) {
	if err := r.optionAllowed("GPU texture decoding"); err != nil {
		return 0, err
	}
	d, err := neuraltexture.Open(payload)
	if err != nil {
		return 0, err
	}
	if !r.dev.Caps().Backend.DesktopCompute() || r.limits.MaxStorageBuffersPerShaderStage < 1 {
		return 0, fmt.Errorf("render: GPU texture decoding needs desktop storage buffers: %w", gfx.ErrUnsupported)
	}
	w, h := d.Size()
	desc := gfx.TextureDesc{Label: label, Format: d.Format(), Usage: gfx.TextureSampled | gfx.TextureRenderTarget | gfx.TextureCopySrc, Tag: gfx.MemTexture}
	available := r.StreamingHeadroom()
	var first int
	var prefix, blocks []byte
	var staging uint64
	for {
		desc.Width, desc.Height = gfx.MipSize(w, h, uint32(first))
		desc.MipLevels = uint32(d.Levels() - first)
		fits := uint64(max(desc.Width, desc.Height)) <= r.limits.MaxTextureDimension2D
		if fits {
			prefix, blocks, err = d.PackedTail(first)
			if err != nil {
				return 0, err
			}
			staging = uint64(len(prefix) + len(blocks))
		}
		if fits && staging <= r.cullLimit() && desc.Bytes()+staging <= available {
			break
		}
		if desc.MipLevels == 1 {
			return 0, fmt.Errorf("render: no mip of %q fits device and staging limits: %w", label, gfx.ErrUnsupported)
		}
		first++
	}
	pipe, err := r.neuralPipeline(desc.Format)
	if err != nil {
		return 0, err
	}
	// Preserve the CPU data needed by alpha-tested rays and automatic GI.
	var alpha, proxy []byte
	if !r.cfg.DisableRayTracing {
		alpha, err = d.AlphaPlane(first)
		if err != nil {
			return 0, err
		}
	}
	gw, gh := desc.Width, desc.Height
	if r.autoGI.src.Textures != nil {
		i := first
		for i+1 < d.Levels() && max(gw, gh) > 256 {
			i++
			gw, gh = gfx.MipSize(w, h, uint32(i))
		}
		proxy, err = d.DecodeLevel(i)
		if err != nil {
			return 0, err
		}
	}
	buf, err := r.neuralBuffer(label, payload, prefix, blocks)
	if err != nil {
		return 0, err
	}
	defer r.Defer(buf.Resource())
	bindings := neuralDecodeBindings{Encoded: buf}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.neural.layout, Entries: bindings.entries()})
	if err != nil {
		return 0, err
	}
	defer r.Defer(group.Resource())
	tex, err := r.dev.CreateTexture(&desc)
	if err != nil {
		return 0, err
	}
	var cmds gfx.CommandList
	for mip := range desc.MipLevels {
		mw, mh := gfx.MipSize(desc.Width, desc.Height, mip)
		cmds.BeginPass(gfx.RenderPassDesc{Label: "neural.decode", Width: mw, Height: mh, Color: gfx.ColorAttachment{Target: tex, Mip: mip, Load: gfx.LoadClear}})
		cmds.SetPipeline(pipe)
		cmds.SetBindGroup(groupNeuralDecode, group)
		cmds.Draw(3, 1, 0, mip)
		cmds.EndPass()
	}
	idx, err := r.dev.Submit(&cmds)
	if err != nil {
		r.Defer(tex.Resource())
		return 0, err
	}
	r.last = idx
	r.textures[tex] = desc.Format
	r.stats.Memory.DroppedMips += uint64(first) + uint64(d.OmittedMips())
	r.setRayAlpha(tex, desc.Width, desc.Height, alpha)
	if proxy != nil {
		r.autoGI.texture(tex, desc.Format, gw, gh, [][]byte{proxy})
	}
	return tex, nil
}
