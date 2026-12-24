package render

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const effectBlock = 256 * instanceStride

type effectPipeline struct {
	layout gfx.BindGroupLayoutID
	pipe   gfx.PipelineID
}

func (s *effectPipeline) free(r *Renderer) {
	r.Defer(s.pipe.Resource())
	r.Defer(s.layout.Resource())
	*s = effectPipeline{}
}

type effectBuffers struct {
	group                 gfx.BindGroupID
	sources, output, args gfx.BufferID
	capacity, count       int
	staging, submitted    []byte
}

func (b *effectBuffers) free(r *Renderer) {
	r.Defer(b.group.Resource())
	for _, id := range []gfx.BufferID{b.sources, b.output, b.args} {
		r.Defer(id.Resource())
	}
	*b = effectBuffers{}
}

func (b *effectBuffers) ensure(r *Renderer, n int) error {
	if n <= b.capacity {
		return nil
	}
	if err := r.checkWorkgroup("particle simulation", 256, 1); err != nil {
		return err
	}
	// One 256-lane group per emitter. The shader shares sort keys, two
	// vec4 arrays and two atomic counters. Indirect firstInstance is zero.
	if !r.dev.Caps().Backend.DesktopCompute() || r.limits.MaxStorageBuffersPerShaderStage < 3 ||
		r.limits.MaxComputeWorkgroupStorageSize < 10248 || uint64(n) > r.limits.MaxComputeWorkgroupsPerDimension ||
		uint64(n) > r.cullLimit()/effectBlock {
		return fmt.Errorf("render: GPU effects need compute and storage for %d emitter blocks: %w", n, gfx.ErrUnsupported)
	}
	s := &r.effects
	var err error
	if s.layout == 0 {
		desc := layoutEffectCompute()
		if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
			return err
		}
		if err = r.computePipelines("effect_compute.wgsl", "effects.simulation", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{"cs_effects": &s.pipe}); err != nil {
			s.free(r)
			return err
		}
	}
	b.free(r)
	for _, alloc := range []struct {
		dst    *gfx.BufferID
		name   string
		stride uint64
		usage  gfx.BufferUsage
	}{
		{&b.sources, "sources", gpuEmitterDataSize, gfx.BufferCopyDst},
		{&b.output, "vertices", effectBlock, gfx.BufferVertex | gfx.BufferCopySrc},
		{&b.args, "draws", 32, gfx.BufferIndirect | gfx.BufferCopySrc},
	} {
		*alloc.dst, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "effects." + alloc.name, Size: uint64(n) * alloc.stride, Usage: gfx.BufferStorage | alloc.usage, Tag: gfx.MemInstance})
		if err != nil {
			b.free(r)
			return err
		}
	}
	bindings := effectComputeBindings{FxFrame: r.cur.uniform, FxDepth: r.cur.depth, FxSources: b.sources, FxVertices: b.output, FxArgs: b.args}
	if b.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "effects", Layout: s.layout, Entries: bindings.entries()}); err != nil {
		b.free(r)
		return err
	}
	b.capacity = n
	b.staging = make([]byte, n*gpuEmitterDataSize)
	return nil
}

func (r *Renderer) emitter(p *gfx.FramePacket, e *gfx.GPUEmitter) (gpuEmitterData, error) {
	var out gpuEmitterData
	if e.Count == 0 || e.Count > 256 || e.Lifetime == 0 || e.Lifetime > 1<<24 || uint64(e.Look) > uint64(len(p.Looks)) ||
		!finite(e.Start[:]...) || !finite(e.End[:]...) || !finite(e.Color[:]...) || !finite(e.Velocity[:]...) || !finite(e.Origin[:]...) || !finite(e.Jitter[:]...) || !finite(e.Spread[:]...) || !finite(e.Acceleration[:]...) ||
		!finite(e.Significance, e.Distance, e.FieldSize, e.TrailSeconds, e.Restitution, p.Alpha) || min(e.Start[0], e.Start[1], e.End[0], e.End[1], e.TrailSeconds, e.Significance, e.Distance, e.FieldSize, e.Restitution) < 0 || max(e.Significance, e.Restitution) > 1 {
		return out, fmt.Errorf("render: invalid emitter %d", e.Seed)
	}
	age := float32(-1)
	if p.Tick >= e.StartTick {
		delta := p.Tick - e.StartTick
		if !e.Burst {
			delta %= uint64(e.Lifetime)
		}
		age = (float32(delta) + p.Alpha) / 60
	}
	out.Source = e.Origin.Vec4(age)
	out.Spread = e.Spread.Vec4(float32(e.Lifetime) / 60)
	out.Velocity = e.Velocity.Vec4(e.Restitution)
	out.Jitter = e.Jitter.Vec4(e.TrailSeconds)
	out.Gravity = e.Acceleration.Vec4(e.FieldSize)
	out.Tint = e.Color
	out.Size = mgl32.Vec4{e.Start[0], e.Start[1], e.End[0], e.End[1]}
	out.Budget = mgl32.Vec4{e.Distance, orOne(e.Significance)}
	out.Control = [4]uint32{e.Seed, e.Count}
	if e.Burst {
		out.Control[2] |= 1
	}
	if e.DepthCollision {
		out.Control[2] |= 2
	}
	if e.Ribbon {
		out.Control[2] |= 4
	}
	for i, v := range e.Field {
		if !finite(v[:]...) {
			return out, fmt.Errorf("render: invalid field %d", i)
		}
		out.Field[i] = v.Vec4(0)
	}
	if e.Mesh != 0 {
		m, ok := r.meshes.Get(meshHandle(e.Mesh))
		mat, valid := r.material(e.Material)
		if !ok || m.joints != 0 || m.extra || !valid || !mat.builtinPBR() || !mat.blend || mat.glass != nil || e.Ribbon || e.TrailSeconds > 0 {
			return out, fmt.Errorf("render: mesh particle needs a standard rigid mesh and alpha blend material")
		}
		out.Control[3] = m.submeshes[0].Count
		out.Shading[2] = m.submeshes[0].First
	} else {
		look := lookOf(p, &gfx.Billboard{Look: e.Look})
		out.Look = look.Params
		out.Shading[0] = unorm8(look.Light) | unorm8(look.Scatter)<<8 | unorm8(look.Round)<<16 | probeFor(p, e.Origin)<<24
		if look.Blend == gfx.ParticleAdditive {
			out.Shading[0] |= 1 << 31
		}
		if look.Blend == gfx.ParticlePremultiplied {
			out.Shading[0] |= 1 << 30
		}
		if e.Ribbon {
			out.Shading[0] |= 1 << 29
		}
		out.Shading[1] = r.looks.slot(e.Look)
	}
	return out, nil
}

type effectPass struct{ r *Renderer }

func (effectPass) Name() string     { return "particle simulation" }
func (effectPass) OwnTargets() bool { return true }
func (a effectPass) Encode(ctx *gfx.PassContext) error {
	r, p, c := a.r, ctx.Packet, ctx.Cmds
	b := &r.cur.effects
	b.count = 0
	n := len(p.GPUEmitters)
	if n == 0 {
		return nil
	}
	if err := b.ensure(r, n); err != nil {
		return err
	}
	for i := range p.GPUEmitters {
		data, err := r.emitter(p, &p.GPUEmitters[i])
		if err != nil {
			return err
		}
		data.Encode(b.staging[i*gpuEmitterDataSize:])
	}
	packed := b.staging[:n*gpuEmitterDataSize]
	if !bytes.Equal(packed, b.submitted) {
		if err := r.dev.WriteBuffer(b.sources, 0, packed); err != nil {
			return err
		}
		b.submitted = append(b.submitted[:0], packed...)
	}
	b.count = n
	c.BeginCompute()
	c.SetPipeline(r.effects.pipe)
	c.SetBindGroup(0, b.group)
	c.Dispatch(uint32(n), 1, 1)
	c.EndPass()
	return nil
}

type effectDrawPass struct{ r *Renderer }

func (effectDrawPass) Name() string     { return "particle draws" }
func (effectDrawPass) OwnTargets() bool { return true }
func (a effectDrawPass) Encode(ctx *gfx.PassContext) error {
	if len(ctx.Packet.GPUEmitters) == 0 {
		return nil
	}
	return a.r.drawEffects(ctx, false)
}

func (r *Renderer) drawEffects(ctx *gfx.PassContext, accumulating bool) error {
	t, c := r.cur, ctx.Cmds
	b := &t.effects
	started := false
	for i, e := range ctx.Packet.GPUEmitters {
		look := lookOf(ctx.Packet, &gfx.Billboard{Look: e.Look})
		if e.Mesh == 0 && look.Blend == gfx.ParticleUnseen {
			continue // heat.go draws it
		}
		additive := e.Mesh == 0 && look.Blend == gfx.ParticleAdditive
		if accumulating != (r.frame.OpticalBlend != 0 && !additive) {
			continue
		}
		k := r.lookKey(&look)
		if e.Mesh != 0 {
			mat, _ := r.material(e.Material)
			k = r.sceneKey(mat.lit, false)
		}
		if accumulating {
			k.Blend, k.SampleCount = gfx.BlendAdditive, 0
		}
		pipe, ok, failed := r.ready(k)
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			r.stats.SkippedDraws++
			continue
		}
		if !started {
			if !accumulating {
				c.BeginPass(r.viewPass(ctx))
				defer c.EndPass()
				ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
			}
			started = true
			c.SetBindGroup(0, ctx.FrameGroup)
		}
		group := r.blendedGroup(t, t.litGroup)
		if e.Mesh != 0 {
			if mat, ok := r.material(e.Material); ok && !mat.blend {
				group = t.litGroup // it uses the ambient occlusion
			}
		}
		c.SetBindGroup(1, group)
		c.SetPipeline(pipe)
		if e.Mesh != 0 {
			m, _ := r.meshes.Get(meshHandle(e.Mesh))
			mat, _ := r.material(e.Material)
			c.SetBindGroup(2, mat.colorGroup(false))
			c.SetVertexBuffer(0, m.vbuf, 0)
			c.SetVertexBuffer(1, b.output, uint64(i)*effectBlock)
			c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
			c.DrawIndexedIndirect(b.args, uint64(i)*32)
		} else {
			c.SetBindGroup(2, r.looks.texture(r, &look))
			c.SetBindGroup(3, r.looks.sceneGroup(t))
			c.SetVertexBuffer(0, b.output, uint64(i)*effectBlock)
			c.DrawIndirect(b.args, uint64(i)*32)
		}
	}
	return nil
}

// EffectStats describes the last submitted particle dispatch. PixelArea
// estimates projected quad coverage before occlusion, clipping and masking.
type EffectStats struct{ Visible, PixelArea, Contacts, Admitted uint32 }

// ReadEffectStats synchronizes for explicit diagnostics only.
func (r *Renderer) ReadEffectStats(view int) ([]EffectStats, error) {
	d, ok := r.dev.(gfx.BufferReader)
	if !ok || view < 0 || view >= len(r.views) {
		return nil, gfx.ErrUnsupported
	}
	b := &r.views[view].effects
	if b.count == 0 {
		return nil, nil
	}
	raw := make([]byte, b.count*32)
	if err := d.ReadBuffer(b.args, 0, raw); err != nil {
		return nil, err
	}
	out := make([]EffectStats, b.count)
	for i := range out {
		data := raw[i*32:]
		get := binary.LittleEndian.Uint32
		out[i] = EffectStats{get(data[4:]), get(data[20:]), get(data[24:]), get(data[28:])}
	}
	return out, nil
}
