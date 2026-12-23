package render

import "github.com/trogonengine/core/contracts/gfx"

const streamMotionShader = "trogon.motion.stream"

func streamMotionKey() gfx.PipelineKey {
	k := motionKey()
	k.Shader, k.Features = streamMotionShader, 1
	return k
}

func streamMotionProgram(p gfx.ShaderProgram) *gfx.ShaderProgram {
	p.Name, p.Features = streamMotionShader, []string{"STREAM_MOTION", "WEIGHTED_MOTION"}
	position := gfx.VertexBufferLayout{Stride: 12, Attributes: []gfx.VertexAttribute{{Format: gfx.VertexFloat32x3, Location: 15}}}
	p.VertexLayouts = [][]gfx.VertexBufferLayout{append(programLayout(motionShader), position)}
	return &p
}

type positionSnapshot struct {
	group             gfx.BindGroupID
	buf               gfx.BufferID
	groups            uint32
	ready, queued     bool
	revision, pending uint64
}

// All instances and views of a fixed-topology stream share one previous
// position buffer. An Update is not itself a frame boundary.
type motionSnapshots struct {
	layout gfx.BindGroupLayoutID
	pipe   gfx.PipelineID
	meshes map[gfx.MeshID]*positionSnapshot
	jobs   []*positionSnapshot
}

func (h *motionSnapshots) track(r *Renderer, d *DeformationStream, live gfx.BufferID) error {
	if h.pipe == 0 {
		desc := layoutMotionSnapshotCompute()
		layout, err := r.dev.CreateBindGroupLayout(&desc)
		if err != nil {
			return err
		}
		if err := r.computePipelines("motion_snapshot_compute.wgsl", "motion.capture", []gfx.BindGroupLayoutID{layout}, map[string]*gfx.PipelineID{"cs_snapshot": &h.pipe}); err != nil {
			r.Defer(layout.Resource())
			return err
		}
		h.layout, h.meshes = layout, make(map[gfx.MeshID]*positionSnapshot)
	}
	s := h.meshes[d.id]
	if s == nil {
		vertices := len(d.rest) / meshVertexStride
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "motion.positions", Size: uint64(vertices) * 12, Usage: gfx.BufferVertex | gfx.BufferStorage, Tag: gfx.MemMesh})
		if err != nil {
			return err
		}
		b := motionSnapshotComputeBindings{LiveMesh: live, PriorPositions: buf}
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "motion.capture", Layout: h.layout, Entries: b.entries()})
		if err != nil {
			r.Defer(buf.Resource())
			return err
		}
		s = &positionSnapshot{buf: buf, group: group, groups: uint32((vertices + 63) / 64)}
		h.meshes[d.id] = s
	}
	if !s.queued && (!s.ready || s.revision != d.live.revision) {
		s.queued, s.pending = true, d.live.revision
		h.jobs = append(h.jobs, s)
	}
	return nil
}

func (h *motionSnapshots) encode(r *Renderer) {
	if len(h.jobs) == 0 {
		return
	}
	r.cmds.BeginCompute()
	r.cmds.SetPipeline(h.pipe)
	for _, s := range h.jobs {
		r.cmds.SetBindGroup(0, s.group)
		r.cmds.Dispatch(s.groups, 1, 1)
	}
	r.cmds.EndPass()
}

func (h *motionSnapshots) finish(submitted bool) {
	for _, s := range h.jobs {
		if submitted {
			s.ready, s.revision = true, s.pending
		}
		s.queued = false
	}
	clear(h.jobs)
	h.jobs = h.jobs[:0]
}

func (h *motionSnapshots) remove(r *Renderer, id gfx.MeshID) {
	if s := h.meshes[id]; s != nil {
		r.Defer(s.group.Resource())
		r.Defer(s.buf.Resource())
		delete(h.meshes, id)
	}
}

func (h *motionSnapshots) release(r *Renderer) {
	for id := range h.meshes {
		h.remove(r, id)
	}
	r.Defer(h.pipe.Resource())
	r.Defer(h.layout.Resource())
}
