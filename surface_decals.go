package render

import (
	"errors"
	"fmt"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	// MaxSurfaceDecals is the number of boxes that can share the pre-lighting pass.
	MaxSurfaceDecals = len(gpuSurfaceDecals{}.Boxes)

	surfaceEnabled           = litFeatureEnd // immediately after litFeatures
	surfaceExcludeRestricted = surfaceEnabled << 1
)

type surfaceState struct {
	selectBox         func(gfx.Decal) bool
	layout            gfx.BindGroupLayoutID
	buffer            gfx.BufferID
	groups            map[gfx.BufferID]gfx.BindGroupID
	graphs            map[string]string
	atlas             surfaceDecalsBindings
	material          gfx.MaterialID
	count, restricted int
	data              [gpuSurfaceDecalsSize]byte
	resident          []byte
}

// SetSurfaceDecals routes selected packet decals to the PBR shader.
// Each selected channel blends into the receiving material before lighting.
// Projectors share texture atlases, have independent PBR factors, and apply in stable decal order, before
// all conventional decals. Select up to MaxSurfaceDecals per packet. A nil
// selector restores the conventional pass. Call between frames.
//
// Both SetDecalChannels and SetDecalFilter apply. Animated PBR and surface
// graphs receive projections. Unlit and third-party shaders are excluded.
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
		for i := range desc.Entries {
			// The vertex stage has no use for them, and needs the place.
			desc.Entries[i].Visibility = gfx.StageFragment
		}
		desc.Entries = append(layoutMaterial().Entries, desc.Entries...)
		layout, err := r.dev.CreateBindGroupLayout(&desc)
		if err != nil {
			return err
		}
		s.layout = layout
	}
	if selectBox != nil {
		src, _ := builtinFile("lit.wgsl")
		if err := s.register(r, LitShader, strings.Replace(src, "#include \"lit_vertex.wgsl\"", "", 1)); err != nil {
			return err
		}
		for name, fragment := range s.graphs {
			if err := s.register(r, name, fragment); err != nil {
				return err
			}
		}
	}
	r.invalidateResident()
	s.selectBox = selectBox
	return nil
}

func (s *surfaceState) release(r *Renderer) {
	s.clearGroups(r)
	if s.buffer != 0 {
		r.Defer(s.buffer.Resource())
	}
	s.atlas = surfaceDecalsBindings{}
	s.material, s.buffer, s.count, s.restricted = 0, 0, 0, 0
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
		m, ok := r.material(g.Material)
		if !ok {
			return gfx.ErrInvalidHandle
		}
		if u.Count > 0 && id != g.Material {
			prior, _ := r.material(id)
			a, b := prior.maps, m.maps
			a.Material, b.Material = 0, 0
			if a != b {
				return errors.New("surface decal materials must use the same texture atlases")
			}
		}
		region := g.Region
		if region == (mgl32.Vec4{}) {
			region = mgl32.Vec4{0, 0, 1, 1}
		}
		if !(region[0] >= 0 && region[1] >= 0 && region[2] > 0 && region[3] > 0 && region[0]+region[2] <= 1 && region[1]+region[3] <= 1) {
			return errors.New("invalid decal atlas region")
		}
		id = g.Material
		inv := g.Transform.Inv()
		if !finite(inv[:]...) {
			return errors.New("surface decal has no finite inverse")
		}
		least, scale := decalFade(g.MaxAngle)
		box := gpuSurfaceBox{Region: region, Factors: m.coatingFactors, Glow: m.coatingGlow, Inv0: inv.Row(0), Inv1: inv.Row(1), Inv2: inv.Row(2), Tint: mgl32.Vec4{g.Color[0] * m.base[0], g.Color[1] * m.base[1], g.Color[2] * m.base[2], g.Color[3] * m.base[3]}, Params: mgl32.Vec4{least, scale, 0, float32(bits)}}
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
	if s.atlas.Projections == 0 || id != s.material {
		m, _ := r.material(id)
		b := surfaceDecalsBindings{
			Projections: s.buffer, Coating: m.uniform,
			CoatingBase: m.maps.BaseColorTex, CoatingMr: m.maps.MetalRoughTex,
			CoatingNormal: m.maps.NormalTex, CoatingAo: m.maps.OcclusionTex, CoatingGlow: m.maps.EmissiveTex,
		}
		s.clearGroups(r)
		s.atlas, s.material = b, id
	}
	u.Encode(s.data[:])
	s.count = int(u.Count)
	// The uniform consists of vec4 rows plus a final row for the count.
	return writeResidentRecords(r.dev, s.buffer, &s.resident, s.data[:], 16)
}

// Split only batches containing a boundary between eligible and excluded
// receivers. Shift both the instance and the indirect cull-job ranges.
func (r *Renderer) drawSurface(ctx *gfx.PassContext, b batch, m *material, msh *mesh, lit gfx.PipelineKey) error {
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
		k := lit
		project := selected || s.restricted < s.count
		if project {
			k.Shader += ".surface"
			k.Features |= surfaceEnabled
			if !selected {
				k.Features |= surfaceExcludeRestricted
			}
		}
		k = r.hair.shaded(r, r.sceneKey(r.materialShape(msh, k, b), true), m, b.mirrored)
		if b.mirrored {
			k = mirrorKey(k)
		}
		get := r.optional
		if k.ShadingRate {
			get = r.rated
		}
		pipe, ok, failed := get(k)
		if failed {
			return errBuiltinFailed
		}
		if ok {
			ctx.Cmds.SetPipeline(pipe)
			group := m.group
			if project {
				var err error
				group, err = s.receiver(r, m)
				if err != nil {
					return err
				}
			}
			ctx.Cmds.SetBindGroup(2, group)
			r.setRate(ctx.Cmds, &run, m)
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

func (s *surfaceState) register(r *Renderer, name, fragment string) error {
	name += ".surface"
	if r.cache.has(name) {
		return nil
	}
	return r.registerShapeProgram(name, fragment, s.layout, append(litFeatures(), "SURFACE_DECALS", "EXCLUDE_RESTRICTED")...)
}

func (s *surfaceState) drop(r *Renderer, id gfx.BufferID) {
	if group := s.groups[id]; group != 0 {
		r.Defer(group.Resource())
		delete(s.groups, id)
	}
}
func (s *surfaceState) clearGroups(r *Renderer) {
	for id := range s.groups {
		s.drop(r, id)
	}
}

// Keep the bind group count at four even for combined skin and morph poses.
func (s *surfaceState) receiver(r *Renderer, m *material) (gfx.BindGroupID, error) {
	if id := s.groups[m.uniform]; id != 0 {
		return id, nil
	}
	entries := append(m.maps.entries(), s.atlas.entries()...)
	id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "decals.receiver", Layout: s.layout, Entries: entries})
	if err != nil {
		return 0, err
	}
	if s.groups == nil {
		s.groups = make(map[gfx.BufferID]gfx.BindGroupID)
	}
	s.groups[m.uniform] = id
	return id, nil
}
