package render

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// The output doubles as the native BLAS build input and the shader's
// object-space triangle stream. Only devices supporting both usages opt in.
type rayVertexDevice interface {
	gfx.IncrementalRayQueryDevice
	CreateRayVertexBuffer(*gfx.BufferDesc) (gfx.BufferID, error)
}

// Cache the exact controls consumed by pose_compute, never the unused
// placeholder matrices in the packet. A frozen actor does not depend on
// elapsed time, even if another track advances the shared clock.
type rayClipPose struct {
	clip    *PoseClip
	track   uint64
	elapsed uint32
	inputs  PoseControls
}

func (a *posePlayback) rayPose(palette uint32) rayClipPose {
	pose := rayClipPose{clip: a.clip, inputs: a.tracks[palette-1].Controls, track: binary.LittleEndian.Uint64(a.controls[16*palette:])}
	if a.playing && a.tracks[palette-1].FramesPerTick != 0 {
		pose.elapsed = binary.LittleEndian.Uint32(a.controls[8:])
	}
	return pose
}

// changedPalette reports whether a tracked palette needs a new deformation
// this frame. Untracked packet palettes must compare their matrices.
func (a *posePlayback) changedPalette(p *gfx.FramePacket, palette uint32) bool {
	if a.clip == nil || palette == 0 || uint64(palette) > uint64(len(a.tracks)) || p == nil || uint64(palette) > uint64(len(p.Palettes)) || a.allChanged {
		return true
	}
	if !a.changed {
		return false
	}
	if a.timeChanged && a.playing && a.tracks[palette-1].FramesPerTick != 0 {
		return true
	}
	_, ok := slices.BinarySearch(a.changedInputs, int(palette-1))
	return ok
}

type rayPoseInput struct {
	wind     *rayWind
	revision uint64
	playback rayClipPose
	joints   []mgl32.Mat4
	active   []byte
}

func (a rayPoseInput) equal(b rayPoseInput) bool {
	return (a.wind == b.wind || a.wind != nil && b.wind != nil && *a.wind == *b.wind) && a.revision == b.revision && a.playback == b.playback && slices.Equal(a.joints, b.joints) && bytes.Equal(a.active, b.active)
}

func (a *rayPoseInput) update(b rayPoseInput) {
	a.wind = b.wind
	a.revision = b.revision
	a.playback = b.playback
	a.joints = append(a.joints[:0], b.joints...)
	a.active = append(a.active[:0], b.active...)
}

type rayTask struct {
	input         rayPoseInput
	part          *rtPart
	triOff, state uint32
}

type rayPartKey struct {
	mesh gfx.MeshID
	part uint32
}

type rayDeformer struct {
	enabled, failed bool
	bytes           uint64
	tasks           map[rtPoseKey]rayTask
	corners         map[rayPartKey]gfx.BufferID
	output, params  gfx.BufferID
	layout          gfx.BindGroupLayoutID
	pipe            gfx.PipelineID
	data            []byte
	cmd             gfx.CommandList
}

func (d *rayDeformer) reset(r *Renderer, native bool) {
	_, supported := r.dev.(rayVertexDevice)
	d.enabled = native && supported && !d.failed
	clear(d.tasks)
	d.bytes = 0
	if d.enabled && d.tasks == nil {
		d.tasks = make(map[rtPoseKey]rayTask)
	}
}

func (d *rayDeformer) removeMesh(r *Renderer, id gfx.MeshID) {
	for key, b := range d.corners {
		if key.mesh == id {
			r.Defer(b.Resource())
			delete(d.corners, key)
		}
	}
}

func (d *rayDeformer) free(r *Renderer) {
	for _, b := range d.corners {
		r.Defer(b.Resource())
	}
	r.Defer(d.pipe.Resource())
	r.Defer(d.layout.Resource())
	r.Defer(d.params.Resource())
	*d = rayDeformer{}
}

func (d *rayDeformer) pipeline(r *Renderer) error {
	const label = "rt.deform"
	text, _ := builtinFile("ray_deform.wgsl")
	src, err := expand("ray_deform.wgsl", text, nil)
	if err != nil {
		return err
	}
	code, err := preprocess(src.text, func(k string) bool { return k == "SKINNED" || k == "MORPHED" })
	if err != nil {
		return err
	}
	// Keep the raster shader's object bindings in the same order in a
	// standalone compute pass with no frame, pass or material groups.
	code = strings.ReplaceAll(code, "@group(3)", "@group(0)")
	sh, err := r.dev.CreateShader(&gfx.ShaderDesc{Label: label, WGSL: code})
	if err != nil {
		return err
	}
	defer r.Defer(sh.Resource())
	layout := layoutRayDeform()
	layout.Entries = slices.Concat(layoutSkin().Entries, layoutMorph().Entries, layout.Entries)
	for i := range layout.Entries {
		layout.Entries[i].Visibility = gfx.StageCompute
	}
	d.layout, err = r.dev.CreateBindGroupLayout(&layout)
	if err != nil {
		return err
	}
	d.pipe, err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: label, Shader: sh, Entry: "cs_deform", BindGroupLayouts: []gfx.BindGroupLayoutID{d.layout}})
	return err
}

func (d *rayDeformer) indices(r *Renderer, key rayPartKey, part *rtPart) (gfx.BufferID, error) {
	if b := d.corners[key]; b != 0 {
		return b, nil
	}
	b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "rt.corners", Size: uint64(len(part.corners)) * 4, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		return 0, err
	}
	indices := part.corners
	if part.source != nil {
		indices = part.source
	}
	if err = r.dev.WriteBuffer(b, 0, uint32Bytes(indices)); err != nil {
		r.Defer(b.Resource())
		return 0, err
	}
	if d.corners == nil {
		d.corners = make(map[rayPartKey]gfx.BufferID)
	}
	d.corners[key] = b
	return b, nil
}

func (d *rayDeformer) dispatch(r *Renderer, p *gfx.FramePacket) (err error) {
	if len(d.tasks) == 0 {
		return nil
	}
	if d.pipe == 0 {
		if err := d.pipeline(r); err != nil {
			return err
		}
	}
	s := &r.rt
	old := s.blasTris
	if err := r.rtEnsure(1, &s.blasTris, "rt.blas_tris", s.staticTris+d.bytes); err != nil {
		return err
	}
	s.dirty = s.dirty || old != s.blasTris
	align := max(16, r.dev.Caps().Limits.MinUniformBufferOffsetAlignment)
	stride := (gpuRayPoseSize + align - 1) / align * align
	size := uint64(len(d.tasks)) * stride
	if size > uint64(len(d.data)) {
		b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "rt.deform_params", Size: size, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		r.Defer(d.params.Resource())
		d.params, d.data = b, make([]byte, size)
	}
	d.cmd.Reset()
	// Pose sampling must precede deformation and the native build. On a
	// failed recording or submit the raster pass must still issue it.
	prev := r.animation.stats.Dispatches
	defer func() {
		if err != nil {
			r.animation.stats.Dispatches = prev
		}
	}()
	var offset uint64
	for key, task := range d.tasks {
		// A reordered pose may reuse its BLAS while its shading data
		// moves. Keep the two reuse decisions independent.
		slot := s.native.slots[key]
		if !s.dirty && slot.index != 0 && slot.triOff == task.triOff && slot.input.equal(task.input) {
			continue
		}
		m, ok := r.meshes.Get(meshHandle(key.mesh))
		if !ok {
			return gfx.ErrInvalidHandle
		}
		if !m.storage {
			return gfx.ErrUnsupported
		}
		corners, err := d.indices(r, rayPartKey{key.mesh, key.part}, task.part)
		if err != nil {
			return err
		}
		// Inactive bindings alias a read-only buffer already in use.
		joints, deltas, active := m.vbuf, m.vbuf, m.vbuf
		var palette uint32
		if key.palette != 0 {
			joints = r.shared.joints
			palette = p.Palettes[key.palette-1].First + 1
		}
		if task.state != 0 {
			deltas, active = m.morphs.deltas, r.morphs.buf
		}
		if (uint64(len(task.part.corners))+63)/64 > uint64(r.limits.MaxComputeWorkgroupsPerDimension) {
			return gfx.ErrUnsupported
		}
		count := uint32(len(task.part.corners))
		params := gpuRayPose{Params: [4]uint32{task.triOff * 3, count, palette, task.state}}
		if m.extra {
			params.Params[1] |= 1 << 31 // four extra vertex words before the skin data
		}
		if w := task.input.wind; w != nil {
			params.Model, params.InverseModel = w.model, w.inverse
			params.Bend = mgl32.Vec4{w.bend.Sway, w.bend.Bend, w.bend.Flutter, 1}
			params.Wind, params.WindPhase = w.field[0], w.field[1]
			copy(params.WindPaths[:], w.field[2:6])
			copy(params.WindFlows[:], w.field[6:])
		}
		params.Encode(d.data[offset:])
		skin := skinBindings{Joints: joints}
		morph := morphBindings{MorphDeltas: deltas, MorphActive: active}
		output := rayDeformBindings{Vertices: m.vbuf, Corners: corners, Triangles: s.blasTris, Frame: d.params}
		entries := slices.Concat(skin.entries(), morph.entries(), output.entries())
		entries[len(entries)-1].Offset = offset
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "rt.deform", Layout: d.layout, Entries: entries})
		if err != nil {
			return err
		}
		r.Defer(group.Resource())
		if offset == 0 {
			r.animation.dispatchInto(r, &d.cmd)
		}
		offset += stride
		d.cmd.BeginCompute()
		d.cmd.SetPipeline(d.pipe)
		d.cmd.SetBindGroup(groupRayDeform, group)
		d.cmd.Dispatch((count+63)/64, 1, 1)
		d.cmd.EndPass()
	}
	if offset == 0 {
		return nil
	}
	if err := r.dev.WriteBuffer(d.params, 0, d.data[:offset]); err != nil {
		return err
	}
	index, err := r.dev.Submit(&d.cmd)
	if err == nil {
		r.last = index
	}
	return err
}
