package render

import (
	"errors"
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	// MaxSurfaceDecals is the number of boxes that can share the pre-lighting pass.
	MaxSurfaceDecals         = len(gpuSurfaceDecals{}.Boxes)
	surfaceShader            = LitShader + ".surface"
	surfaceEnabled           = 1 << 3 // immediately after litFeatures
	surfaceExcludeRestricted = 1 << 4
)

type surfaceState struct {
	selectBox         func(gfx.Decal) bool
	layout            gfx.BindGroupLayoutID
	buffer            gfx.BufferID
	group             gfx.BindGroupID
	material          gfx.MaterialID
	count, restricted int
	data              [gpuSurfaceDecalsSize]byte
	resident          []byte
}

// SetSurfaceDecals routes selected packet decals to the rigid PBR shader.
// Each selected channel blends into the receiving material before lighting.
// Projectors share one material and are applied in stable decal order, before
// all conventional decals. Select up to MaxSurfaceDecals per packet. A nil
// selector restores the conventional pass. Call between frames.
//
// Both SetDecalChannels and SetDecalFilter apply. Skinned, actively morphed,
// unlit and custom shaders do not receive these projections.
func (r *Renderer) SetSurfaceDecals(selectBox func(gfx.Decal) bool) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return errors.New("render: SetSurfaceDecals inside a frame")
	}
	s := &r.decals.surface
	if selectBox == nil {
		s.release(r)
	} else if s.layout == 0 {
		if !r.builtins {
			return fmt.Errorf("render: %w: surface decals require the opaque pass", gfx.ErrUnsupported)
		}
		desc := layoutSurfaceDecals()
		layout, err := r.dev.CreateBindGroupLayout(&desc)
		if err != nil {
			return err
		}
		src, _ := builtinFile("lit.wgsl")
		prog := r.MaterialProgram(surfaceShader, src, append(litFeatures(), "SURFACE_DECALS", "EXCLUDE_RESTRICTED")...)
		prog.BindGroupLayouts = append(prog.BindGroupLayouts, layout)
		if err := r.cache.registerBuiltin(prog); err != nil {
			r.Defer(layout.Resource())
			return err
		}
		s.layout = layout
	}
	r.invalidateResident()
	s.selectBox = selectBox
	return nil
}

func (s *surfaceState) release(r *Renderer) {
	if s.group != 0 {
		r.Defer(s.group.Resource())
	}
	if s.buffer != 0 {
		r.Defer(s.buffer.Resource())
	}
	s.group, s.buffer, s.count, s.restricted = 0, 0, 0, 0
}

// Partition the sorted indices in place. Every selected box sees the
// same material maps, so this uses at most five texture slots.
func (s *surfaceState) prepare(r *Renderer, p *gfx.FramePacket) error {
	d := &r.decals
	var u gpuSurfaceDecals
	var id gfx.MaterialID
	s.count, s.restricted = 0, 0
	keep := d.order[:0]
	for _, i := range d.order {
		g := p.Decals[i]
		if !s.selectBox(g) {
			keep = append(keep, i)
			continue
		}
		bits := d.channelBits(g)
		if bits == 0 {
			continue
		}
		if int(u.Count) >= MaxSurfaceDecals {
			return fmt.Errorf("at most %d surface decals per packet", MaxSurfaceDecals)
		}
		if u.Count > 0 && id != g.Material {
			return errors.New("surface decals must share one material")
		}
		id = g.Material
		inv := g.Transform.Inv()
		if !finite(inv[:]...) {
			return errors.New("surface decal has no finite inverse")
		}
		least, scale := decalFade(g.MaxAngle)
		box := gpuSurfaceBox{Inv0: inv.Row(0), Inv1: inv.Row(1), Inv2: inv.Row(2), Tint: g.Color, Params: mgl32.Vec4{least, scale, 0, float32(bits)}}
		if d.filter.Receiver != nil && (d.filter.Projector == nil || d.filter.Projector(g)) {
			box.Params[2] = 1
			s.restricted++
		}
		u.Boxes[u.Count] = box
		u.Count++
	}
	d.order = keep
	if u.Count == 0 {
		return nil
	}
	if s.buffer == 0 {
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "decals.surface", Size: gpuSurfaceDecalsSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return err
		}
		s.buffer = buf
		s.resident = s.resident[:0]
	}
	if s.group == 0 || id != s.material {
		m, _ := r.material(id)
		b := surfaceDecalsBindings{
			Projections: s.buffer, Coating: m.uniform,
			CoatingBase: m.maps.BaseColorTex, CoatingMr: m.maps.MetalRoughTex,
			CoatingNormal: m.maps.NormalTex, CoatingAo: m.maps.OcclusionTex, CoatingGlow: m.maps.EmissiveTex,
		}
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "decals.surface", Layout: s.layout, Entries: b.entries()})
		if err != nil {
			return err
		}
		if s.group != 0 {
			r.Defer(s.group.Resource())
		}
		s.group, s.material = group, id
	}
	u.Encode(s.data[:])
	s.count = int(u.Count)
	// The uniform consists of vec4 rows plus a final row for the count.
	return writeResidentRecords(r.dev, s.buffer, &s.resident, s.data[:], 16)
}

// Split only batches containing a boundary between eligible and excluded
// receivers. Shift both the instance and the indirect cull-job ranges.
func (r *Renderer) drawSurface(ctx *gfx.PassContext, b batch, m *material, msh *mesh) error {
	s := &r.decals.surface
	receives := func(i uint32) bool {
		return s.restricted == 0 || r.decals.filter.Receiver(ctx.ViewIndex, ctx.Packet.Instances[r.order[i]])
	}
	for b.count > 0 {
		selected := receives(b.first)
		run := b
		if s.restricted != 0 {
			// Compacted draws cannot be sliced. Per-instance LOD
			// commands can advance alongside the receiver runs.
			if run.cameraSlot&cameraLODFlag == 0 {
				run.cameraSlot = 0
			}
			run.count = 1
			for run.count < b.count && receives(b.first+run.count) == selected {
				run.count++
			}
		}
		k := r.sceneKey(msh.layout(m.lit), true)
		project := selected || s.restricted < s.count
		if project {
			k.Shader = surfaceShader
			k.Features |= surfaceEnabled
			if !selected {
				k.Features |= surfaceExcludeRestricted
			}
		}
		if b.mirrored {
			k = mirrorKey(k)
		}
		pipe, ok, failed := r.optional(k)
		if failed {
			return errBuiltinFailed
		}
		if ok {
			ctx.Cmds.SetPipeline(pipe)
			ctx.Cmds.SetBindGroup(2, m.group)
			if project {
				ctx.Cmds.SetBindGroup(groupSurfaceDecals, s.group)
			}
			r.drawBatch(run, msh, drawCulled)
		} else {
			r.stats.SkippedDraws++
		}
		b.first += run.count
		b.count -= run.count
		if b.cameraSlot&cameraLODFlag != 0 {
			b.cameraSlot += run.count
		}
		if b.job >= 0 {
			b.job += int32(run.count)
		}
	}
	return nil
}
