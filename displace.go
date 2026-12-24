package render

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// Displacement mapping ([gfx.SurfaceGraph.Displacement]). WebGPU has no
// tessellation stage, so a compute pass cuts the mesh and writes the moved
// vertices into buffers with the layout of any mesh. An instance of the
// original mesh is then drawn with that one: the depth prepass, the shadows,
// the motion vectors and the colour pass need no code for it, and all see the
// same surface. Each instance has its own buffers, as its cuts follow the
// cameras, and they are written again only when a cut changes.

// DefaultDisplacementTriangles is the limit of [Config.DisplacementTriangles]
// when that is zero.
const DefaultDisplacementTriangles = 1 << 20

const (
	// displacedPixels is the length on the screen that an edge is cut to.
	displacedPixels = 6
	// displacedKeep is how many frames the buffers of an instance that is no
	// longer drawn are kept.
	displacedKeep = 120
)

// displacedSurface is what a material says about its relief.
type displacedSurface struct {
	amplitude, midlevel, scale float32
	height                     gfx.TextureID
	mapped                     bool    // it has a normal map
	second                     bool    // the height uses the second UV set
	layer                      float32 // thickness of the ground that keeps tracks
}

type displacements struct {
	used    bool // a material with a relief was made
	refused bool
	sizes   map[gfx.TextureID][2]uint32
	bases   map[displacedKey]*displacedBase
	live    map[displacedInstance]*displacedDraw
	seen    map[displacedInstance]uint32 // how often a key came up in this frame
	list    []gfx.Instance
	draws   []*displacedDraw // of this frame
	views   []gfx.View
	heights []uint32
	frame   uint64
	epoch   uint64 // counts the changes of views, from 1
	// pressure cuts more coarsely when a frame has too many triangles.
	pressure float32

	layout            gfx.BindGroupLayoutID
	vertices, indices gfx.PipelineID
	cmd               gfx.CommandList
	jobs              []byte          // scratch
	cameras           []displacedView // scratch

	tasks *core.TaskGroup
}

// displacedKey names a prepared submesh.
type displacedKey struct {
	mesh    gfx.MeshID
	submesh uint32
	uv      int
	texels  float32
	cells   float32 // of the ground tracks, a unit of the mesh
}

type displacedBase struct {
	mu    sync.Mutex
	ready *displacedMesh // from the task, until its buffers are made
	err   error

	mesh                   *displacedMesh
	vertices, faces, welds gfx.BufferID
	used                   uint64
	bad                    bool
}

// displacedInstance names an instance from frame to frame. Instances that
// share everything else are told apart by their order.
type displacedInstance struct {
	base     displacedKey
	material gfx.MaterialID
	motion   uint64
	entity   uuid.UUID
	count    uint32
}

type displacedDraw struct {
	base    *displacedBase
	texels  float32
	relief  displacedSurface
	mesh    gfx.MeshID // 0 until first drawn
	params  gfx.BufferID
	jobs    gfx.BufferID
	jobCap  uint64
	group   gfx.BindGroupID
	sampler gfx.SamplerID

	index    int // in the packet
	used     uint64
	model    mgl32.Mat4
	epoch    uint64 // of the views the levels are for
	trails   uint64 // the version of the tracks it shows
	pressure float32
	levels   []uint8
	next     []uint8
	raised   bool // the relief is large enough to see
	changed  bool // the geometry does not follow the levels yet
}

func (s *displacements) remember(id gfx.TextureID, w, h uint32) {
	if s.sizes == nil {
		s.sizes = make(map[gfx.TextureID][2]uint32)
	}
	s.sizes[id] = [2]uint32{w, h}
}

// surface returns the relief of a material, or nil.
func (s *displacements) surface(d *gfx.MaterialDesc) *displacedSurface {
	g := d.Surface
	if g == nil {
		return nil
	}
	layer := float32(0)
	if g.Trail != nil && g.Trail.Relief {
		layer = g.Trail.Depth
	}
	if g.Displacement == 0 || d.Textures.MetallicRoughness == 0 {
		if layer == 0 {
			return nil
		}
		s.used = true
		return &displacedSurface{scale: 1, mapped: true, layer: layer}
	}
	s.used = true
	return &displacedSurface{layer: layer, amplitude: g.Displacement, midlevel: g.Midlevel, scale: orOne(g.UVScale), height: d.Textures.MetallicRoughness,
		mapped: d.Textures.Normal != 0, second: d.Textures.UV1&gfx.TexMetallicRoughness != 0}
}

// supported reports whether this device can displace, and says once in the
// log why it cannot.
func (s *displacements) supported(r *Renderer) bool {
	if s.refused || r.cfg.DisplacementTriangles < 0 || !r.builtins {
		return false
	}
	if s.vertices != 0 {
		return true
	}
	err := s.init(r)
	if err != nil {
		s.refused = true
		r.log.Warn("render: displaced materials are drawn flat", "err", err)
	}
	return err == nil
}

func (s *displacements) init(r *Renderer) error {
	if _, ok := r.dev.(gfx.BufferReader); !ok || !r.dev.Caps().Backend.DesktopCompute() {
		return gfx.ErrUnsupported
	}
	l := &r.limits
	if l.MaxStorageBuffersPerShaderStage < 7 || l.MaxBindingsPerBindGroup < 10 {
		return fmt.Errorf("%w: displacement needs seven storage buffers", gfx.ErrUnsupported)
	}
	if err := r.checkWorkgroup("displacement", 64, 1); err != nil {
		return err
	}
	layout := layoutDisplace()
	for i := range layout.Entries {
		layout.Entries[i].Visibility = gfx.StageCompute
	}
	var err error
	if s.layout, err = r.dev.CreateBindGroupLayout(&layout); err != nil {
		return err
	}
	err = r.computePipelines("displace.wgsl", "displace", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{
		"cs_vertices": &s.vertices, "cs_indices": &s.indices})
	if err != nil {
		s.vertices = 0
	}
	return err
}

// limit is the most triangles of a frame, within what one dispatch and one
// buffer can hold.
func (s *displacements) limit(r *Renderer) uint64 {
	n := uint64(DefaultDisplacementTriangles)
	if r.cfg.DisplacementTriangles > 0 {
		n = uint64(r.cfg.DisplacementTriangles)
	}
	n = min(n, 64*r.limits.MaxComputeWorkgroupsPerDimension)
	return min(n, r.cullLimit()/(3*extraStride))
}

// prepare returns the packet's instances with the displaced ones drawn from
// geometry of their own, or nil when there are none.
func (s *displacements) prepare(r *Renderer, p *gfx.FramePacket) ([]gfx.Instance, error) {
	s.frame++
	r.stats.Displacement = gfx.DisplacementStats{}
	stats := &r.stats.Displacement
	defer s.trim(r)
	s.draws = s.draws[:0]
	clear(s.seen)
	views := false
	for i := range p.Instances {
		in := &p.Instances[i]
		mat, ok := r.material(in.Material)
		if !ok || mat.relief == nil {
			continue
		}
		if !s.supported(r) {
			stats.Flat++
			continue
		}
		if !views {
			s.look(r, p)
			views = true
		}
		if err := s.instance(r, in, mat, i, stats); err != nil {
			return nil, err
		}
	}
	if len(s.draws) == 0 {
		return nil, nil
	}
	if err := s.fit(r); err != nil {
		return nil, err
	}
	s.list = append(s.list[:0], p.Instances...)
	replaced := false
	s.cmd.Reset()
	for _, d := range s.draws {
		if !d.raised {
			stats.Flat++
			continue
		}
		if d.changed {
			if err := s.encode(r, d); err != nil {
				return nil, err
			}
			stats.Updates++
		}
		_, n := d.base.mesh.size(d.levels)
		stats.Triangles += n
		stats.Instances++
		in := &s.list[d.index]
		in.Mesh, in.Submesh = d.mesh, 0
		replaced = true
	}
	if len(s.cmd.Cmds) > 0 {
		index, err := r.dev.Submit(&s.cmd)
		if err != nil {
			for _, d := range s.draws {
				d.changed = d.changed || d.raised
			}
			return nil, err
		}
		r.last = index
		for _, d := range s.draws {
			if d.raised {
				d.changed = false
			}
		}
	}
	if !replaced {
		return nil, nil
	}
	return s.list, nil
}

// look notes the frame's cameras. The levels of an instance hold while
// these stay.
func (s *displacements) look(r *Renderer, p *gfx.FramePacket) {
	same := s.epoch != 0 && len(s.views) == len(p.Views)
	for i := range p.Views {
		v, h := p.Views[i], p.Views[i].Height
		if v.Target == gfx.TargetSurface && i < len(r.views) && r.views[i].h != 0 {
			h = r.views[i].h
		}
		if same && (s.views[i].View != v.View || s.views[i].Proj != v.Proj || s.heights[i] != h) {
			same = false
		}
		if !same {
			break
		}
	}
	if same {
		return
	}
	s.views, s.heights = append(s.views[:0], p.Views...), s.heights[:0]
	for i := range p.Views {
		h := p.Views[i].Height
		if p.Views[i].Target == gfx.TargetSurface && i < len(r.views) && r.views[i].h != 0 {
			h = r.views[i].h
		}
		s.heights = append(s.heights, h)
	}
	s.epoch++
}

func (s *displacements) instance(r *Renderer, in *gfx.Instance, mat *material, i int, stats *gfx.DisplacementStats) error {
	m, ok := r.meshes.Get(meshHandle(in.Mesh))
	if !ok || int(in.Submesh) >= len(m.submeshes) {
		return nil
	}
	relief := *mat.relief
	uv := 6
	if relief.second && m.extra {
		uv = 12
	}
	if relief.amplitude == 0 && !r.trails.on {
		return nil // there is no track to show
	}
	size, ok := s.sizes[relief.height]
	if !ok && relief.height != 0 { // a texture drawn by the GPU
		size = [2]uint32{1024, 1024}
	}
	// Moving vertices and a relief on them would need both in one pass.
	if m.joints != 0 || m.morphs != nil || m.dynamic || m.submeshes[in.Submesh].Count > 3*displacedInput {
		stats.Flat++
		return nil
	}
	key := displacedKey{mesh: in.Mesh, submesh: in.Submesh, uv: uv, texels: relief.scale * float32(max(size[0], size[1]))}
	if relief.layer > 0 && r.trails.on {
		// Keep one cut for sizes that differ by little.
		axes, _ := stretch(&in.Transform)
		if unit := max(axes[0], axes[1], axes[2]); unit > 0 && finite(unit) {
			key.cells = float32(math.Exp2(math.Round(math.Log2(float64(unit) / r.trails.cell()))))
		}
	}
	base := s.bases[key]
	if base == nil {
		var err error
		if base, err = s.start(r, key, m); err != nil {
			return err
		}
	}
	base.used = s.frame
	if base.mesh == nil && !base.bad {
		if err := base.finish(r); err != nil {
			return err
		}
	}
	if base.bad {
		stats.Flat++
		return nil
	}
	if base.mesh == nil {
		stats.Waiting++
		r.incomplete = true
		return nil
	}
	id := displacedInstance{base: key, material: in.Material, motion: in.MotionID, entity: in.Entity}
	if s.seen == nil {
		s.seen = make(map[displacedInstance]uint32)
	}
	id.count = s.seen[id]
	first := id
	first.count = 0
	s.seen[first]++
	d := s.live[id]
	if d == nil {
		if s.live == nil {
			s.live = make(map[displacedInstance]*displacedDraw)
		}
		d = &displacedDraw{base: base, texels: key.texels}
		s.live[id] = d
	}
	if d.relief != relief || d.sampler != mat.maps.MaterialSampler {
		// The material was edited in place.
		d.relief, d.sampler, d.changed = relief, mat.maps.MaterialSampler, true
		r.Defer(d.group.Resource())
		d.group = 0
		d.epoch = 0
		if d.mesh != 0 {
			if err := r.DestroyMesh(d.mesh); err != nil {
				return err
			}
			d.mesh = 0
		}
	}
	if d.model != in.Transform {
		d.model, d.epoch = in.Transform, 0
	}
	if relief.layer > 0 && d.trails != r.trails.version {
		d.trails, d.epoch, d.changed = r.trails.version, 0, true
	}
	d.index, d.used = i, s.frame
	s.draws = append(s.draws, d)
	return nil
}

// start copies the mesh back from the GPU, once, and prepares it on a task.
func (s *displacements) start(r *Renderer, key displacedKey, m *mesh) (*displacedBase, error) {
	b := &displacedBase{}
	if s.bases == nil {
		s.bases = make(map[displacedKey]*displacedBase)
	}
	s.bases[key] = b
	words := meshVertexStride / 4
	if m.extra {
		words = extraStride / 4
	}
	reader := r.dev.(gfx.BufferReader)
	vertices := make([]byte, r.dev.Bytes(m.vbuf.Resource())&^3)
	sub := m.submeshes[key.submesh]
	indices := make([]byte, sub.Count*4)
	if err := errors.Join(reader.ReadBuffer(m.vbuf, 0, vertices), reader.ReadBuffer(m.ibuf, uint64(sub.First)*4, indices)); err != nil {
		b.bad = true
		if errors.Is(err, gfx.ErrDeviceLost) {
			return nil, err
		}
		r.log.Warn("render: a displaced mesh is drawn flat: it cannot be read back", "err", err)
		return b, nil
	}
	if s.tasks == nil {
		log := r.log
		s.tasks = newDisplaceTasks(log)
	}
	return b, s.tasks.Go("prepare", func(context.Context) error {
		done := newDisplacedMesh(wordsOf(vertices), words, key.uv, wordsOf(indices), key.texels, key.cells)
		b.mu.Lock()
		defer b.mu.Unlock()
		b.ready = done
		return nil
	})
}

func newDisplaceTasks(log *slog.Logger) *core.TaskGroup {
	return core.NewTaskGroup(context.Background(), "render.displace", func(e *core.TaskError) {
		log.Error("render: preparing a displaced mesh failed", "err", e)
	})
}

func wordsOf(b []byte) []uint32 {
	w := make([]uint32, len(b)/4)
	for i := range w {
		w[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
	return w
}

// finish uploads a mesh the task has prepared.
func (b *displacedBase) finish(r *Renderer) error {
	b.mu.Lock()
	m := b.ready
	b.ready = nil
	b.mu.Unlock()
	if m == nil {
		return nil
	}
	if len(m.faces) == 0 {
		b.bad = true
		return nil
	}
	faces, points := m.buffers()
	for _, u := range []struct {
		dst   *gfx.BufferID
		label string
		data  []byte
	}{{&b.vertices, "displace.vertices", uint32Bytes(m.vertices)}, {&b.faces, "displace.faces", faces}, {&b.welds, "displace.points", points}} {
		if uint64(len(u.data)) > r.cullLimit() {
			b.bad = true
			b.free(r)
			r.log.Warn("render: a displaced mesh is drawn flat: it is too large for the device", "bytes", len(u.data))
			return nil
		}
		var err error
		if *u.dst, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: u.label, Size: uint64(len(u.data)), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh}); err == nil {
			err = r.dev.WriteBuffer(*u.dst, 0, u.data)
		}
		if err != nil {
			b.free(r)
			return err
		}
	}
	b.mesh = m
	return nil
}

func (b *displacedBase) free(r *Renderer) {
	for _, id := range []*gfx.BufferID{&b.vertices, &b.faces, &b.welds} {
		r.Defer(id.Resource())
		*id = 0
	}
	b.mesh = nil
}

// fit chooses the levels of all instances, within the frame's budget.
func (s *displacements) fit(r *Renderer) error {
	limit := s.limit(r)
	if s.pressure == 0 {
		s.pressure = 1
	}
	for range 6 {
		var total, points uint64
		for _, d := range s.draws {
			if d.epoch != s.epoch || d.pressure != s.pressure {
				s.choose(r, d)
			}
			if d.raised {
				v, t := d.base.mesh.size(d.levels)
				total, points = total+t, points+v
			}
		}
		// A coarse grid has more vertices than triangles.
		total = max(total, points)
		if total <= limit {
			if s.pressure > 1 && total < limit/3 {
				s.pressure = max(1, s.pressure*.8) // for the next frame
			}
			return nil
		}
		s.pressure *= max(1.1, float32(math.Sqrt(float64(total)/float64(limit))))
	}
	// Even uncut, the meshes are too large.
	for _, d := range s.draws {
		d.raised = false
	}
	return nil
}

func (s *displacements) choose(r *Renderer, d *displacedDraw) {
	m := d.base.mesh
	axes, rest := stretch(&d.model)
	views := s.cameras[:0]
	for i := range s.views {
		if s.heights[i] != 0 {
			views = append(views, newDisplacedView(&s.views[i], s.heights[i], &rest))
		}
	}
	s.cameras = views
	if len(d.next) != len(m.edges) {
		d.next = make([]uint8, len(m.edges))
	}
	var deep func(e *displacedEdge) float32
	if t := &r.trails; d.relief.layer > 0 && t.on {
		size := max(axes[0], axes[1], axes[2])
		deep = func(e *displacedEdge) float32 {
			w, m := &d.model, &e.mid
			at := mgl32.Vec3{w[0]*m[0] + w[4]*m[1] + w[8]*m[2] + w[12], 0, w[2]*m[0] + w[6]*m[1] + w[10]*m[2] + w[14]}
			return min(t.near(at, e.along.Len()*size/2+.05), 1.5*d.relief.layer) / size
		}
	}
	raised, changed := m.levels(views, axes, d.relief.amplitude, d.texels, displacedPixels*s.pressure, d.raised, d.levels, d.next, deep)
	d.levels, d.next = d.next, d.levels
	d.raised, d.changed = raised, d.changed || changed
	d.epoch, d.pressure = s.epoch, s.pressure
}

// encode sizes the buffers of an instance and records their making.
func (s *displacements) encode(r *Renderer, d *displacedDraw) error {
	b, base := d.base, d.base.mesh
	points, triangles := base.size(d.levels)
	s.jobs = base.jobs(d.levels, s.jobs)
	jobs := s.jobs
	stride := uint64(base.words) * 4
	rebind := d.group == 0
	grow := func(dst *gfx.BufferID, have, need uint64, label string, usage gfx.BufferUsage) error {
		if have >= need {
			return nil
		}
		size := min(max(need, need/2*3)&^3, max(need, r.cullLimit()))
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: size, Usage: usage, Tag: gfx.MemMesh})
		if err != nil {
			return err
		}
		r.Defer(dst.Resource())
		*dst = id
		rebind = true
		return nil
	}
	bytes := func(id gfx.BufferID) uint64 {
		if id == 0 {
			return 0
		}
		return r.dev.Bytes(id.Resource())
	}
	if d.mesh == 0 {
		grown := max(d.relief.midlevel, 1-d.relief.midlevel) * d.relief.amplitude
		if d.relief.layer > 0 {
			// Rims may stand higher than the layer is deep.
			axes, _ := stretch(&d.model)
			grown += max(2*d.relief.layer, .3) / max(min(axes[0], axes[1], axes[2]), 1e-3)
		}
		var err error
		if d.mesh, err = s.newMesh(r, d, grown); err != nil {
			return err
		}
	}
	m, ok := r.meshes.Get(meshHandle(d.mesh))
	if !ok {
		return gfx.ErrInvalidHandle
	}
	err := grow(&m.vbuf, bytes(m.vbuf), points*stride, "displaced.vertices", gfx.BufferVertex|gfx.BufferStorage|gfx.BufferCopySrc)
	if err == nil {
		err = grow(&m.ibuf, bytes(m.ibuf), triangles*12, "displaced.indices", gfx.BufferIndex|gfx.BufferStorage|gfx.BufferCopySrc)
	}
	if err == nil {
		err = grow(&d.jobs, bytes(d.jobs), uint64(len(jobs)), "displaced.jobs", gfx.BufferStorage|gfx.BufferCopyDst)
	}
	if err == nil {
		err = grow(&d.params, bytes(d.params), gpuDisplaceSize, "displaced.params", gfx.BufferUniform|gfx.BufferCopyDst)
	}
	if err != nil {
		return err
	}
	m.submeshes[0] = gfx.IndexRange{Count: uint32(triangles * 3)}
	normals := float32(0)
	if d.relief.mapped {
		normals = 1
	}
	params := gpuDisplace{Size: [4]uint32{uint32(points), uint32(triangles), uint32(len(base.faces)), uint32(base.words) | uint32(base.uv)<<8},
		Height: mgl32.Vec4{d.relief.amplitude, d.relief.midlevel, d.relief.scale, normals}}
	if d.relief.layer > 0 {
		params.TrailArea, params.TrailInfo, params.TrailLook = r.trails.place()
		params.TrailLook[1] = d.relief.layer
		for i, row := range [3]*mgl32.Vec4{&params.ModelX, &params.ModelY, &params.ModelZ} {
			*row = d.model.Row(i)
		}
		params.Up = d.model.Mat3().Inv().Mul3x1(mgl32.Vec3{0, 1, 0}).Vec4(0)
	}
	height := d.relief.height
	if height == 0 {
		height = r.shared.whiteLinear
	}
	var data [gpuDisplaceSize]byte
	params.Encode(data[:])
	if err := errors.Join(r.dev.WriteBuffer(d.params, 0, data[:]), r.dev.WriteBuffer(d.jobs, 0, jobs)); err != nil {
		return err
	}
	if rebind {
		r.Defer(d.group.Resource())
		d.group = 0
		bind := displaceBindings{Displace: d.params, Base: b.vertices, Faces: b.faces, Welds: b.welds, Jobs: d.jobs,
			Vertices: m.vbuf, Indices: m.ibuf, HeightTex: height, HeightSampler: d.sampler, LtcTable: r.shared.ltc}
		if d.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "displace", Layout: s.layout, Entries: bind.entries()}); err != nil {
			return err
		}
	}
	s.cmd.BeginCompute()
	s.cmd.SetBindGroup(0, d.group)
	s.cmd.SetPipeline(s.vertices)
	s.cmd.Dispatch(uint32((points+63)/64), 1, 1)
	s.cmd.SetPipeline(s.indices)
	s.cmd.Dispatch(uint32((triangles+63)/64), 1, 1)
	s.cmd.EndPass()
	// Shadow maps kept from earlier frames show the old cut.
	r.shadowCache.addChange(transformShadowBox(&d.model, m.center, m.half))
	return nil
}

// newMesh makes the mesh that stands in for an instance, still without
// buffers. Rays see the submesh at the relief's lowest place.
func (s *displacements) newMesh(r *Renderer, d *displacedDraw, grown float32) (gfx.MeshID, error) {
	base := d.base.mesh
	m := mesh{storage: true, cut: true, extra: base.words*4 == extraStride, submeshes: []gfx.IndexRange{{}},
		center: base.center, half: base.half.Add(mgl32.Vec3{grown, grown, grown}), radius: base.radius + grown}
	id := gfx.MeshID(r.meshes.Insert(m))
	if !r.cfg.DisableRayTracing {
		r.rt.addMesh(id, base.lowered(d.relief.amplitude*d.relief.midlevel+d.sunk()), nil, r.cfg.HardwareRayQueries, r.log)
	}
	return id, nil
}

// sunk is how far below the mesh the deepest track is, in its units.
func (d *displacedDraw) sunk() float32 {
	if d.relief.layer == 0 {
		return 0
	}
	axes, _ := stretch(&d.model)
	return d.relief.layer / max(axes[0], axes[1], axes[2], 1e-3)
}

func (d *displacedDraw) free(r *Renderer) {
	if d.mesh != 0 {
		_ = r.DestroyMesh(d.mesh)
	}
	r.Defer(d.group.Resource())
	r.Defer(d.params.Resource())
	r.Defer(d.jobs.Resource())
}

// unbind drops the groups that hold the table of the lit pass.
func (s *displacements) unbind(r *Renderer) {
	for _, d := range s.live {
		r.Defer(d.group.Resource())
		d.group = 0
	}
}

// trim frees what has not been drawn for a while.
func (s *displacements) trim(r *Renderer) {
	for id, d := range s.live {
		if s.frame-d.used > displacedKeep {
			d.free(r)
			delete(s.live, id)
		}
	}
	for key, b := range s.bases {
		if s.frame-b.used > 2*displacedKeep {
			b.free(r)
			delete(s.bases, key)
		}
	}
}

// removeMesh frees what was made from a mesh.
func (s *displacements) removeMesh(r *Renderer, id gfx.MeshID) {
	for key, d := range s.live {
		if key.base.mesh == id {
			d.free(r)
			delete(s.live, key)
		}
	}
	for key, b := range s.bases {
		if key.mesh == id {
			b.free(r)
			delete(s.bases, key)
		}
	}
}

func (s *displacements) free(r *Renderer) {
	if s.tasks != nil {
		_ = s.tasks.Shutdown(5 * time.Second)
	}
	for _, d := range s.live {
		d.free(r)
	}
	for _, b := range s.bases {
		b.free(r)
	}
	r.Defer(s.vertices.Resource())
	r.Defer(s.indices.Resource())
	r.Defer(s.layout.Resource())
	*s = displacements{}
}
