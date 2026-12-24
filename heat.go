package render

import (
	"cmp"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Hot air bends the light through it (gfx.HeatVolume, gfx.ParticleLook.Heat).
// Volumes and particles draw how far into one texture of half the picture's
// size, and the camera look's tone mapper reads the scene there. So it needs no
// copy of the scene and no pass of its own over the full picture.

const (
	heatShader         = "trogon.heat_haze"
	heatParticleShader = "trogon.heat_particle"
)

// heatFile derives the particles' program from the ordinary one, whose
// vertex shader knows cards, streaks, ribbons and flipbooks.
func heatFile(name string) (string, bool) {
	if name != "heat_particles.wgsl" {
		return "", false
	}
	text, ok := builtinFile("particle_3d.wgsl")
	vertex, _, cut := strings.Cut(text, "\n@fragment\n")
	const size = "(*out).frame_size = vec4<f32>(size, more.y);"
	ok = ok && cut && strings.Contains(vertex, size)
	return strings.Replace(vertex, size, size+"\n    (*out).params = vec4<f32>(more.z, 0.0, 0.0, 0.0);", 1) + "\n#include \"heat_particle.wgsl\"\n", ok
}

func heatPrograms() []builtinProgram {
	return []builtinProgram{{heatShader, "heat_haze.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.postPass, l.heatPass}
	}, false, nil}}
}

func (r *Renderer) heatParticleProgram() (*gfx.ShaderProgram, bool) {
	text, ok := heatFile("heat_particles.wgsl")
	return &gfx.ShaderProgram{Name: heatParticleShader, WGSL: text, VertexEntry: "vs_main", FragmentEntry: "fs_main",
		BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.litPass, r.lay.particleLook, r.lay.particleScene},
		VertexLayouts:    [][]gfx.VertexBufferLayout{quadLayout()}}, ok
}

func heatParticleKey() gfx.PipelineKey {
	return gfx.PipelineKey{Shader: heatParticleShader, Topology: gfx.TriangleList, Cull: gfx.CullNone, Blend: gfx.BlendAdditive, ColorFormat: hdrFormat}
}

type heatRun struct {
	texture gfx.BindGroupID
	first   uint32
	count   uint32
}

// heatTargets is the hot air of one view.
type heatTargets struct {
	shift     lookTexture
	u         gfx.BufferID
	group     gfx.BindGroupID
	instances gfx.BufferID
	capacity  int

	volumes  int
	emitters []int // of the packet
	runs     []heatRun
	order    []fogRank
	table    [gpuHeatVolumesSize]byte
	data     []byte
}

func (h *heatTargets) free(r *Renderer) {
	r.Defer(h.group.Resource())
	r.Defer(h.u.Resource())
	r.Defer(h.instances.Resource())
	r.Defer(h.shift.id.Resource())
	*h = heatTargets{}
}

func hasHeat(l *gfx.ParticleLook) bool { return l.Heat > 0 && finite(l.Heat) }

// prepareHeat collects the hot air that view i sees.
func (r *Renderer) prepareHeat(g *gpuCameraLook, p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	h := &t.look.heat
	h.volumes, h.runs, h.emitters, h.data = 0, h.runs[:0], h.emitters[:0], h.data[:0]
	particles := slices.ContainsFunc(p.Looks, func(l gfx.ParticleLook) bool { return hasHeat(&l) })
	if len(p.HeatVolumes) == 0 && !particles {
		return nil
	}
	eye, frustum := v.View.Inv().Col(3).Vec3(), cameraFrustum(v.Proj.Mul4(v.View), false)
	h.order = h.order[:0]
	for k := range p.HeatVolumes {
		if w := &p.HeatVolumes[k]; w.Strength > 0 && w.Valid() {
			radius, centre := fogRadius(&gfx.FogVolume{Transform: w.Transform}), w.Transform.Col(3).Vec3()
			if frustum.contains(centre.Vec4(radius)) {
				h.order = append(h.order, fogRank{k, max(0, centre.Sub(eye).Len()-radius)})
			}
		}
	}
	slices.SortFunc(h.order, func(a, b fogRank) int {
		return cmp.Or(cmp.Compare(a.distance, b.distance), cmp.Compare(a.index, b.index))
	})
	h.volumes = min(len(h.order), gfx.MaxHeatVolumes)
	if particles {
		r.packHeat(h, p, v, &frustum)
	}
	if h.volumes == 0 && len(h.runs) == 0 && len(h.emitters) == 0 {
		return nil
	}
	if err := h.shift.make(r, "camera.heat", (t.w+1)/2, (t.h+1)/2, (t.bw+1)/2, (t.bh+1)/2); err != nil {
		return err
	}
	g.Heat, g.HeatSize = mgl32.Vec4{1}, h.shift.inverse()
	if (len(h.runs) > 0 || len(h.emitters) > 0) && i < len(r.looks.soft) {
		r.looks.soft[i] = true // they need the distance of the scene
	}
	if err := h.upload(r); err != nil {
		return err
	}
	if h.volumes == 0 {
		return nil
	}
	if h.group == 0 {
		var err error
		if h.u, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.heat_volumes", Size: gpuHeatVolumesSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
		b := heatPassBindings{Hot: h.u}
		if h.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.heat", Layout: r.lay.heatPass, Entries: b.entries()}); err != nil {
			return err
		}
	}
	out := gpuHeatVolumes{Count: [4]uint32{uint32(h.volumes)}}
	for n, o := range h.order[:h.volumes] {
		w := &p.HeatVolumes[o.index]
		// The same cube, shapes and edges as fog.
		out.Volumes[n] = packFogVolume(&gfx.FogVolume{Shape: w.Shape, Transform: w.Transform, Density: w.Strength, Edge: w.Edge, Falloff: w.Falloff,
			Noise: 1, NoiseSize: cmp.Or(w.Size, .15), Offset: w.Offset})
	}
	out.Encode(h.table[:])
	return r.dev.WriteBuffer(h.u, 0, h.table[:])
}

// packHeat makes instances of the billboards that are hot. Their order does
// not matter, as they add up.
func (r *Renderer) packHeat(h *heatTargets, p *gfx.FramePacket, v *gfx.View, frustum *instanceCamera) {
	for k := range p.GPUEmitters {
		e := &p.GPUEmitters[k]
		if look := lookOf(p, &gfx.Billboard{Look: e.Look}); e.Mesh == 0 && hasHeat(&look) {
			h.emitters = append(h.emitters, k)
		}
	}
	for k := range p.Billboards {
		q := &p.Billboards[k]
		look := lookOf(p, q)
		if !hasHeat(&look) || q.GaussianDepth > 0 || !frustum.contains(q.Position.Vec4(quadRadius(q, &v.View))) {
			continue
		}
		slot := r.looks.slot(q.Look)
		if slot == 0 {
			continue
		}
		texture := r.looks.texture(r, &look)
		if n := len(h.runs); n == 0 || h.runs[n-1].texture != texture {
			h.runs = append(h.runs, heatRun{texture: texture, first: uint32(len(h.data) / instanceStride)})
		}
		h.runs[len(h.runs)-1].count++
		at := len(h.data)
		h.data = slices.Grow(h.data, instanceStride)[:at+instanceStride]
		putBillboard(h.data[at:], q, look.Params, slot, 0)
	}
}

func (h *heatTargets) upload(r *Renderer) error {
	if len(h.data) == 0 {
		return nil
	}
	if len(h.data) > h.capacity {
		size := max(2*h.capacity, len(h.data), 64*instanceStride)
		b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.heat_particles", Size: uint64(size), Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		r.Defer(h.instances.Resource())
		h.instances, h.capacity = b, size
	}
	return r.dev.WriteBuffer(h.instances, 0, h.data)
}

// drawHeat fills the shifts. It reports false while a pipeline is built.
func (r *Renderer) drawHeat(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	h := &t.look.heat
	particles := len(h.runs) > 0 || len(h.emitters) > 0
	if h.volumes == 0 && !particles {
		return true, nil
	}
	var volumes, quads gfx.PipelineID
	ready := true
	for _, want := range []struct {
		use  bool
		key  gfx.PipelineKey
		pipe *gfx.PipelineID
	}{{h.volumes > 0, fullscreenKey(heatShader, 0, hdrFormat), &volumes}, {particles, heatParticleKey(), &quads}} {
		if !want.use {
			continue
		}
		id, ok, failed := r.optional(want.key)
		if failed {
			return false, errBuiltinFailed
		}
		*want.pipe, ready = id, ready && ok
	}
	if !ready {
		return false, nil
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "camera.heat", Color: gfx.ColorAttachment{Target: h.shift.id, Load: gfx.LoadClear}, Width: h.shift.w, Height: h.shift.h})
	defer c.EndPass()
	c.SetBindGroup(0, ctx.FrameGroup)
	if h.volumes > 0 {
		c.SetPipeline(volumes)
		c.SetBindGroup(1, t.postGroup)
		c.SetBindGroup(2, h.group)
		c.Draw(3, 1, 0, 0)
	}
	if !particles {
		return true, nil
	}
	c.SetPipeline(quads)
	c.SetBindGroup(1, t.litGroup)
	c.SetBindGroup(3, r.looks.sceneGroup(t))
	for _, run := range h.runs {
		c.SetBindGroup(2, run.texture)
		c.SetVertexBuffer(0, h.instances, uint64(run.first)*instanceStride)
		c.Draw(6, run.count, 0, 0)
	}
	for _, i := range h.emitters {
		look := lookOf(ctx.Packet, &gfx.Billboard{Look: ctx.Packet.GPUEmitters[i].Look})
		c.SetBindGroup(2, r.looks.texture(r, &look))
		c.SetVertexBuffer(0, t.effects.output, uint64(i)*effectBlock)
		c.DrawIndirect(t.effects.args, uint64(i)*32)
	}
	return true, nil
}
