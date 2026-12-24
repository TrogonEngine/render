package render

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Level of detail and cluster culling (decision 0018). A mesh may carry
// simplified versions ([gfx.MeshData.LODs]); each instance is drawn with
// the coarsest whose error projects under lodPixels on every view. A level may
// carry meshlets: then a compute pass (cullPass) tests each instance's
// meshlets against the view's frustum and normal cones, compacts the
// visible triangles' indices into cull.out, and the depth prepass and the
// opaque pass draw the instance with DrawIndexedIndirect.

// lodPixels is the screen error, in pixels, a level may show.
const lodPixels = 1

// meshLevel is one level of a mesh: its range of the index buffer, its
// error in object units, and whether it has meshlets.
type meshLevel struct {
	first, count uint32
	err          float32
	meshlets     bool
}

// validateLevels checks a mesh's LODs and meshlets.
func validateLevels(m *gfx.MeshData, verts uint32) error {
	if len(m.LODs) == 0 && len(m.Meshlets) == 0 {
		return nil
	}
	if len(m.Submeshes) > 1 || len(m.Submeshes) == 1 && (m.Submeshes[0].First != 0 || int(m.Submeshes[0].Count) != len(m.Indices)) {
		return fmt.Errorf("render: mesh %q: LODs and meshlets need one submesh", m.Label)
	}
	if len(m.LODs) > gfx.MaxMeshLODs {
		return fmt.Errorf("render: mesh %q: %d LODs (at most %d)", m.Label, len(m.LODs), gfx.MaxMeshLODs)
	}
	check := func(level int, idx []uint32, ml []gfx.Meshlet) error {
		if len(idx) == 0 || len(idx)%3 != 0 {
			return fmt.Errorf("render: mesh %q: level %d has %d indices", m.Label, level, len(idx))
		}
		for _, i := range idx {
			if i >= verts {
				return fmt.Errorf("render: mesh %q: level %d: index %d out of %d vertices", m.Label, level, i, verts)
			}
		}
		for k, c := range ml {
			if c.IndexCount == 0 || c.IndexCount%3 != 0 || uint64(c.FirstIndex)+uint64(c.IndexCount) > uint64(len(idx)) {
				return fmt.Errorf("render: mesh %q: level %d: meshlet %d is indices %d+%d of %d", m.Label, level, k, c.FirstIndex, c.IndexCount, len(idx))
			}
		}
		return nil
	}
	if err := check(0, m.Indices, m.Meshlets); err != nil {
		return err
	}
	for k := range m.LODs {
		if err := check(k+1, m.LODs[k].Indices, m.LODs[k].Meshlets); err != nil {
			return err
		}
	}
	return nil
}

// levelIndices returns the mesh's index buffer contents (every level, in
// turn) and its levels.
func levelIndices(m *gfx.MeshData) ([]uint32, []meshLevel) {
	if len(m.LODs) == 0 && len(m.Meshlets) == 0 {
		return m.Indices, nil
	}
	all := slices.Clone(m.Indices)
	levels := []meshLevel{{count: uint32(len(m.Indices)), meshlets: len(m.Meshlets) > 0}}
	for _, l := range m.LODs {
		levels = append(levels, meshLevel{first: uint32(len(all)), count: uint32(len(l.Indices)), err: l.Error, meshlets: len(l.Meshlets) > 0})
		all = append(all, l.Indices...)
	}
	return all, levels
}

// meshBounds returns the local box center, half extents and enclosing radius.
func meshBounds(m *gfx.MeshData) (mgl32.Vec3, mgl32.Vec3, float32) {
	n := m.Format.Floats()
	inf := float32(math.Inf(1))
	lo, hi := mgl32.Vec3{inf, inf, inf}, mgl32.Vec3{-inf, -inf, -inf}
	for v := 0; v+n <= len(m.Vertices); v += n {
		for k := range 3 {
			x := m.Vertices[v+k]
			lo[k], hi[k] = extendMin(lo[k], x), extendMax(hi[k], x)
		}
	}
	return lo.Add(hi).Mul(0.5), hi.Sub(lo).Mul(.5), hi.Sub(lo).Len() / 2
}

// maxScale is the largest axis scale of a transform.
func maxScale(t mgl32.Mat4) float32 {
	squared := max(t.Col(0).Vec3().LenSqr(), t.Col(1).Vec3().LenSqr(), t.Col(2).Vec3().LenSqr())
	return float32(math.Sqrt(float64(squared)))
}

// lodView is what level selection needs of one view.
type lodView struct {
	eye   mgl32.Vec3
	scale float32 // pixels per unit of size at distance 1
}

// lodViews picks levels for every view of a packet. An instance gets the
// finest level any view needs, so one set of batches serves every view
// (each view still culls its own meshlets, against its own frustum and
// depth pyramid, on the GPU): a second camera close to a mesh does not see
// the coarse level chosen for a first camera far away (§15.12).
type lodViews struct{ views []lodView }

// reset takes the views of p. A view of zero size is skipped, except a
// surface view, whose size is the swapchain's: drawn holds the views'
// targets, whose height is the one a view had when it was last drawn.
func (l *lodViews) reset(p *gfx.FramePacket, drawn []viewTargets) {
	l.views = l.views[:0]
	for i := range p.Views {
		v := &p.Views[i]
		h := v.Height
		if v.Target == gfx.TargetSurface {
			if i < len(drawn) {
				h = cmp.Or(drawn[i].h, h)
			}
		}
		if h == 0 || (v.Target != gfx.TargetSurface && v.Width == 0) {
			continue
		}
		l.views = append(l.views, lodView{eye: v.View.Inv().Col(3).Vec3(), scale: v.Proj[5] * float32(h) / 2})
	}
}

// level picks an instance's level: the coarsest whose error, seen from the
// nearest-needing view, stays under lodPixels. Without views it is 0.
// Morph targets let the mesh grow past its radius, and a level stray further
// from it by their spread. Joints stretch both by the scale they have.
func (l *lodViews) level(m *mesh, c mgl32.Vec3, s float32, shape morphed, stretch float32) uint8 {
	if len(l.views) == 0 || len(m.levels) < 2 {
		return 0
	}
	pick := uint8(len(m.levels) - 1)
	for _, lv := range l.views {
		d := max(c.Sub(lv.eye).Len()-(m.radius+shape.grow)*s, 0.01)
		k := uint8(0)
		for n := 1; n < int(pick)+1; n++ {
			if (m.levels[n].err+shape.spread)*stretch*s/d*lv.scale > lodPixels {
				break
			}
			k = uint8(n)
		}
		pick = min(pick, k)
		if pick == 0 {
			break
		}
	}
	return pick
}

// maxSingleCulled is the most instances of a batch culled without
// multi-draw, where each culled instance is an indirect draw of its own;
// a larger batch draws every triangle in one instanced draw instead.
const maxSingleCulled = 32

// clusterMesh is a mesh's meshlets and indices, kept for the cull pass's
// shared buffers.
type clusterMesh struct {
	levels      []clusterLevel
	maxMeshlets uint32 // the most of any level: an instance's words of occ_visible
}

type clusterLevel struct {
	indices                []uint32
	meshlets               []gfx.Meshlet
	meshletBase, indexBase uint32 // where they start in the shared buffers
}

// cullState is the cluster-culling pass: every mesh's meshlets and
// indices, this frame's jobs (one an instance), and the buffers.
type cullState struct {
	meshes map[gfx.MeshID]*clusterMesh
	dirty  bool

	meshlets, indices, jobs, out, args gfx.BufferID
	caps                               [5]uint64
	// Frames in a row each per-frame buffer (jobs, out, args) used at
	// most 3/8 of its capacity, and the most it needed meanwhile.
	lowFrames  [5]int
	lowPeak    [5]uint64
	group      gfx.BindGroupID
	groupStale bool
	groupJobs  uint32 // the job count the group binds

	reset, cull, lateSetup, cullLate, hzb gfx.PipelineID
	failed                                bool

	nJobs, maxMeshlets uint32
	overflow           bool // some batches did not fit cull.out and draw in full

	// occ_visible has a word for each meshlet of the largest level of
	// every packet instance of a clustered mesh, in packet order, so an
	// instance keeps its words while levels change. sig hashes that
	// layout; a view's history holds while it is unchanged.
	meshletCount     uint32
	sig              uint64
	instBase         []uint32 // each packet instance's first word
	jobInst          []uint32 // each job's packet instance
	jobWords         []uint32 // and its words of occ_visible
	jobLevel         []*clusterLevel
	jobXform         []mgl32.Mat4 // for MeshletVisibility
	jobData, argData []byte
	active           bool // this frame draws culled instances indirectly
	// firstInstance: the arguments carry each instance's place in the
	// instance buffer, which is bound once; multiDraw: a batch's
	// instances are drawn with one command.
	firstInstance, multiDraw bool
}

func (c *cullState) addMesh(id gfx.MeshID, m *gfx.MeshData) {
	cm := &clusterMesh{levels: []clusterLevel{{indices: m.Indices, meshlets: m.Meshlets}}}
	for _, l := range m.LODs {
		cm.levels = append(cm.levels, clusterLevel{indices: l.Indices, meshlets: l.Meshlets})
	}
	for _, l := range cm.levels {
		cm.maxMeshlets = max(cm.maxMeshlets, uint32(len(l.meshlets)))
	}
	if c.meshes == nil {
		c.meshes = map[gfx.MeshID]*clusterMesh{}
	}
	c.meshes[id] = cm
	c.dirty = true
}

func (c *cullState) removeMesh(id gfx.MeshID) {
	if _, ok := c.meshes[id]; ok {
		delete(c.meshes, id)
		c.dirty = true
	}
}

// cullEnsure makes buffer k of the cull pass at least size bytes. A
// per-frame buffer (k of 2 or more) that a large room grew is trimmed,
// as the instance buffer is, after instanceTrimFrames frames of low use.
func (r *Renderer) cullEnsure(k int, dst *gfx.BufferID, label string, size uint64, usage gfx.BufferUsage) error {
	c := &r.cull
	size = max(size, 64)
	trim := false
	if *dst != 0 && c.caps[k] >= size {
		if k < 2 || c.caps[k] <= 64<<10 || size > c.caps[k]/8*3 {
			c.lowFrames[k], c.lowPeak[k] = 0, 0
			return nil
		}
		c.lowPeak[k] = max(c.lowPeak[k], size)
		if c.lowFrames[k]++; c.lowFrames[k] < instanceTrimFrames {
			return nil
		}
		size, trim = c.lowPeak[k], true
	}
	c.lowFrames[k], c.lowPeak[k] = 0, 0
	capacity := uint64(256)
	if !trim {
		capacity = max(c.caps[k], 256)
	}
	for capacity < size {
		capacity *= 2
	}
	capacity = max(min(capacity, r.cullLimit()), size)
	b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: capacity, Usage: usage, Tag: gfx.MemMesh})
	if err != nil {
		if trim {
			return nil // the larger buffer still serves
		}
		return err
	}
	if *dst != 0 {
		r.Defer(dst.Resource())
	}
	*dst, c.caps[k] = b, capacity
	c.groupStale = true
	return nil
}

// cullBuffers sizes the per-frame buffers for this frame's jobs, or
// lets them trim when no instance is culled.
func (r *Renderer) cullBuffers(out uint32) error {
	c := &r.cull
	if err := r.cullEnsure(2, &c.jobs, "cull.jobs", uint64(len(c.jobData)), gfx.BufferStorage|gfx.BufferCopyDst); err != nil {
		return err
	}
	if err := r.cullEnsure(3, &c.out, "cull.out", uint64(out)*4, gfx.BufferStorage|gfx.BufferIndex); err != nil {
		return err
	}
	return r.cullEnsure(4, &c.args, "cull.args", uint64(len(c.argData)), gfx.BufferStorage|gfx.BufferIndirect|gfx.BufferCopyDst)
}

// uploadClusterMeshes writes every mesh's meshlets and indices into the
// shared buffers, when meshes changed.
func (r *Renderer) uploadClusterMeshes() error {
	c := &r.cull
	if !c.dirty {
		return nil
	}
	ids := make([]gfx.MeshID, 0, len(c.meshes))
	for id := range c.meshes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var ml, idx []byte
	var mlBase, idxBase uint32
	for _, id := range ids {
		for k := range c.meshes[id].levels {
			l := &c.meshes[id].levels[k]
			l.meshletBase, l.indexBase = mlBase, idxBase
			for _, m := range l.meshlets {
				g := gpuCullMeshlet{Sphere: m.Center.Vec4(m.Radius), Cone: m.ConeAxis.Vec4(m.ConeCutoff),
					Apex: m.ConeApex.Vec4(0), Range: [4]uint32{m.FirstIndex, m.IndexCount}}
				n := len(ml)
				ml = append(ml, make([]byte, gpuCullMeshletSize)...)
				g.Encode(ml[n:])
			}
			idx = append(idx, uint32Bytes(l.indices)...)
			mlBase += uint32(len(l.meshlets))
			idxBase += uint32(len(l.indices))
		}
	}
	if err := r.cullEnsure(0, &c.meshlets, "cull.meshlets", uint64(len(ml)), gfx.BufferStorage|gfx.BufferCopyDst); err != nil {
		return err
	}
	if err := r.cullEnsure(1, &c.indices, "cull.indices", uint64(len(idx)), gfx.BufferStorage|gfx.BufferCopyDst); err != nil {
		return err
	}
	for _, w := range []struct {
		b gfx.BufferID
		d []byte
	}{{c.meshlets, ml}, {c.indices, idx}} {
		if len(w.d) > 0 {
			if err := r.dev.WriteBuffer(w.b, 0, w.d); err != nil {
				return err
			}
		}
	}
	c.dirty = false
	return nil
}

// prepareCulling writes this frame's jobs: one for each instance drawn
// with a level that has meshlets.
func (r *Renderer) prepareCulling(p *gfx.FramePacket) error {
	c := &r.cull
	c.active, c.nJobs, c.maxMeshlets, c.meshletCount = false, 0, 0, 0
	f := r.dev.Caps().Features
	c.firstInstance = f.Has(gfx.FeatureIndirectFirstInstance)
	c.multiDraw = c.firstInstance && f.Has(gfx.FeatureMultiDrawIndirect)
	c.jobInst, c.jobWords = c.jobInst[:0], c.jobWords[:0]
	c.jobLevel, c.jobXform = c.jobLevel[:0], c.jobXform[:0]
	if !r.builtins || c.failed || len(c.meshes) == 0 {
		return nil
	}
	if c.cull == 0 {
		if err := r.buildCullPipelines(); err != nil {
			c.failed = true
			r.log.Error("render: cluster culling is off", "err", err)
			return nil
		}
	}
	// The culler binds all meshlet records and source indices at once.
	// A scene too large for either binding can still draw directly.
	limit := r.cullLimit()
	if c.dirty {
		var meshlets, indices uint64
		for _, mesh := range c.meshes {
			for _, level := range mesh.levels {
				meshlets += uint64(len(level.meshlets)) * gpuCullMeshletSize
				indices += uint64(len(level.indices)) * 4
			}
		}
		if max(meshlets, indices) > limit {
			if !c.overflow {
				r.log.Warn("render: drawing without meshlet culling", "meshlet_bytes", meshlets, "index_bytes", indices, "storage_limit", limit)
			}
			c.overflow = true
			return nil
		}
	}
	if err := r.uploadClusterMeshes(); err != nil {
		return err
	}
	c.jobData, c.argData = c.jobData[:0], c.argData[:0]
	c.instBase = slices.Grow(c.instBase[:0], len(p.Instances))[:len(p.Instances)]
	c.sig = 14695981039346656037 // FNV-1a over the clustered instances' meshes
	for i, in := range p.Instances {
		c.instBase[i] = c.meshletCount
		if cm, ok := c.meshes[in.Mesh]; ok {
			if uint64(c.meshletCount)+uint64(cm.maxMeshlets) > min(limit/4, math.MaxUint32) {
				c.overflow = true
				return nil
			}
			c.meshletCount += cm.maxMeshlets
			for _, w := range [2]uint64{uint64(i), uint64(in.Mesh)} {
				c.sig = (c.sig ^ w) * 1099511628211
			}
		}
	}
	var out uint32
	indexLimit, overflow := min(limit/4, math.MaxUint32), false
	for bi := range r.batches {
		b := &r.batches[bi]
		b.job = -1
		cm, ok := c.meshes[b.mesh]
		if !ok || int(b.lod) >= len(cm.levels) || len(cm.levels[b.lod].meshlets) == 0 || b.morphed {
			continue // without meshlets, or they do not bound its shape
		}
		// Baked meshlet bounds do not contain wind-deformed vertices.
		// A one-sided normal cone also cannot reject a double-sided leaf.
		if mat, ok := r.material(b.material); ok && (mat.blend || mat.margin > 0 || mat.lit.Cull == gfx.CullNone) {
			continue
		}
		l := &cm.levels[b.lod]
		if !c.multiDraw && b.count > maxSingleCulled {
			continue // one indirect draw an instance would cost more than culling saves
		}
		if uint64(out)+uint64(b.count)*uint64(len(l.indices)) > indexLimit ||
			(uint64(c.nJobs)+uint64(b.count))*gpuCullJobSize > limit {
			overflow = true // its culled indices or jobs would not fit one buffer
			continue
		}
		b.job = int32(c.nJobs)
		for k := range b.count {
			pi := r.order[b.first+k]
			in := &p.Instances[pi]
			j := gpuCullJob{Transform: in.Transform,
				Meshlets: [4]uint32{l.meshletBase, uint32(len(l.meshlets)), out, l.indexBase},
				Scale:    mgl32.Vec4{maxScale(in.Transform), 0, 0, 0},
				Visible:  [4]uint32{c.instBase[pi]}}
			c.jobInst = append(c.jobInst, uint32(pi))
			c.jobWords = append(c.jobWords, cm.maxMeshlets)
			c.jobLevel = append(c.jobLevel, l)
			c.jobXform = append(c.jobXform, in.Transform)
			n := len(c.jobData)
			c.jobData = append(c.jobData, make([]byte, gpuCullJobSize)...)
			j.Encode(c.jobData[n:])
			for _, w := range [5]uint32{0, 1, out, 0, c.firstOf(b.first + k)} {
				c.argData = binary.LittleEndian.AppendUint32(c.argData, w)
			}
			out += uint32(len(l.indices))
			c.nJobs++
		}
		c.maxMeshlets = max(c.maxMeshlets, uint32(len(l.meshlets)))
	}
	if overflow && !c.overflow {
		r.log.Warn("render: too many culled triangles for one buffer; some instances draw without cluster culling",
			"limit_indices", indexLimit)
	}
	c.overflow = overflow
	if c.nJobs == 0 {
		if c.jobs != 0 {
			return r.cullBuffers(0)
		}
		return nil
	}
	// The late phase's arguments follow, job n + j (cs_late_setup fills
	// their count and first index).
	for j := range c.nJobs {
		first := binary.LittleEndian.Uint32(c.argData[j*20+16:])
		for _, w := range [5]uint32{0, 1, 0, 0, first} {
			c.argData = binary.LittleEndian.AppendUint32(c.argData, w)
		}
	}
	if c.nJobs > 65535*65535 {
		return fmt.Errorf("render: %d culled instances", c.nJobs)
	}
	if err := r.cullBuffers(out); err != nil {
		return err
	}
	if err := r.dev.WriteBuffer(c.jobs, 0, c.jobData); err != nil {
		return err
	}
	if err := r.dev.WriteBuffer(c.args, 0, c.argData); err != nil {
		return err
	}
	if c.groupStale || c.group == 0 || c.groupJobs != c.nJobs {
		// The jobs are bound at their exact size, so arrayLength counts
		// this frame's.
		b := cullComputeBindings{CullJobs: c.jobs, CullMeshlets: c.meshlets, CullIndices: c.indices, CullOut: c.out, CullArgs: c.args}
		e := b.entries()
		e[0].Size = uint64(len(c.jobData))
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "cull", Layout: r.lay.cullCompute, Entries: e})
		if err != nil {
			return err
		}
		r.Defer(c.group.Resource())
		c.group, c.groupStale, c.groupJobs = g, false, c.nJobs
	}
	c.active = true
	return nil
}

// firstOf is an indirect record's first instance for the instance at
// place k of the instance buffer.
func (c *cullState) firstOf(k uint32) uint32 {
	if c.firstInstance {
		return k
	}
	return 0
}

// cullLimit is the largest buffer the cull pass may bind, in bytes.
func (r *Renderer) cullLimit() uint64 {
	return min(r.limits.MaxBufferSize, r.limits.MaxStorageBufferBindingSize) &^ 3
}

// buildCullPipelines compiles the reset and cull compute pipelines.
func (r *Renderer) buildCullPipelines() error {
	if err := r.checkWorkgroup(cullShader, 64, 1); err != nil {
		return err
	}
	if err := r.ensurePyramidPipeline(); err != nil {
		return err
	}
	c := &r.cull
	lay := []gfx.BindGroupLayoutID{r.lay.frame, r.lay.cullCompute, r.lay.occlusionCompute}
	return r.computePipelines("cull.wgsl", cullShader, lay, map[string]*gfx.PipelineID{
		"cs_reset": &c.reset, "cs_cull": &c.cull, "cs_late_setup": &c.lateSetup, "cs_cull_late": &c.cullLate,
	})
}

// Page feedback and meshlet culling share the depth pyramid. Streaming
// alone does not need the indirect draw and meshlet storage bindings.
func (r *Renderer) ensurePyramidPipeline() error {
	if r.cull.hzb != 0 {
		return nil
	}
	if err := r.checkWorkgroup(hzbShader, 8, 8); err != nil {
		return err
	}
	return r.computePipelines("hzb.wgsl", hzbShader, []gfx.BindGroupLayoutID{r.lay.frame, r.lay.hzbCompute},
		map[string]*gfx.PipelineID{"cs_hzb": &r.cull.hzb})
}

// computePipelines compiles a built-in WGSL file's compute entry points.
func (r *Renderer) computePipelines(file, label string, lay []gfx.BindGroupLayoutID, entries map[string]*gfx.PipelineID) error {
	text, _ := builtinFile(file)
	src, err := expand(file, text, nil)
	if err != nil {
		return err
	}
	wgsl, err := preprocess(src.text, func(string) bool { return false })
	if err != nil {
		return err
	}
	sh, err := createBuiltinShader(r.dev, &gfx.ShaderDesc{Label: label, WGSL: wgsl})
	if err != nil {
		return src.locate(err)
	}
	defer r.Defer(sh.Resource())
	names := slices.Sorted(maps.Keys(entries))
	for _, e := range names {
		if *entries[e], err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: label + "." + e, Shader: sh,
			Entry: e, BindGroupLayouts: lay}); err != nil {
			return err
		}
	}
	return nil
}

func (c *cullState) free(r *Renderer) {
	for _, b := range []*gfx.BufferID{&c.meshlets, &c.indices, &c.jobs, &c.out, &c.args} {
		if *b != 0 {
			r.Defer(b.Resource())
			*b = 0
		}
	}
	if c.group != 0 {
		r.Defer(c.group.Resource())
		c.group = 0
	}
	for _, p := range []*gfx.PipelineID{&c.reset, &c.cull, &c.lateSetup, &c.cullLate, &c.hzb} {
		if *p != 0 {
			r.Defer(p.Resource())
			*p = 0
		}
	}
}

// cullPass culls the view's meshlets before the depth prepass.
type cullPass struct{ r *Renderer }

func (cullPass) Name() string     { return "cluster-cull" }
func (cullPass) OwnTargets() bool { return true }

func (p cullPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !r.cull.active {
		return nil
	}
	if err := r.occlusionBegin(t); err != nil {
		return err
	}
	r.cullDispatch(ctx, t, r.cull.reset, (r.cull.nJobs+63)/64, 1, 1)
	y, z := r.cull.jobGrid()
	r.cullDispatch(ctx, t, r.cull.cull, (r.cull.maxMeshlets+63)/64, y, z)
	return nil
}

// jobGrid returns the y and z workgroup counts that cover the jobs (a
// dimension holds at most 65535).
func (c *cullState) jobGrid() (y, z uint32) {
	if c.nJobs > 65535 {
		return 65535, (c.nJobs + 65534) / 65535
	}
	return c.nJobs, 1
}

// cullDispatch runs one of the cull pipelines for view t, in a compute
// pass of its own.
func (r *Renderer) cullDispatch(ctx *gfx.PassContext, t *viewTargets, pipe gfx.PipelineID, x, y, z uint32) {
	cmds := ctx.Cmds
	cmds.BeginCompute()
	cmds.SetPipeline(pipe)
	cmds.SetBindGroup(0, ctx.FrameGroup)
	cmds.SetBindGroup(1, r.cull.group)
	cmds.SetBindGroup(2, t.occ.group)
	cmds.Dispatch(x, y, z)
	cmds.EndPass()
}

// InstanceLevel returns the level of detail instance i of the latest
// frame was drawn with, 0 being the full mesh, and false if the frame had
// no instance i.
func (r *Renderer) InstanceLevel(i int) (uint8, bool) {
	if i < 0 || i >= len(r.instLOD) {
		return 0, false
	}
	if level, ok := r.resident.levels.level(r, i); ok {
		return level, true
	}
	return r.instLOD[i], true
}
