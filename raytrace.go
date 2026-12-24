package render

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// Real-time ray tracing (decision 0017, [gfx.Environment.RayTracing]). The
// background builder constructs object-space BVHs for each submesh (§15.18).
// Portable traversal refits those trees for animated poses and builds a
// top-level BVH with one leaf per instance. Native traversal shares the
// primitive order and queues incremental updates on the device. A
// mesh whose BVH is not built yet casts no rays' shadows and makes the
// frame incomplete, so captures wait for it. A compute pass
// traces each pixel's sun shadow, ambient occlusion and mirror reflection
// through it (shaders/rt.wgsl), and two fullscreen passes resolve the
// results into the AO map and a reflection texture. Sun shadow maps and
// SSAO are off while it is on.

// bvhNode is a BVH node on the CPU.
type bvhNode struct {
	lo, hi             mgl32.Vec3
	leftOrFirst, count uint32
}

// bvhBuilder builds BVHs over boxes with a binned surface-area heuristic.
// Its slices are reused between builds.
type bvhBuilder struct {
	lo, hi, mid []mgl32.Vec3
	order       []uint32
	nodes       []bvhNode
	stop        *atomic.Bool // set: give up (the result is not used)
}

const bvhBins = 12

// Even before the first recursive split, a large mesh can take hundreds
// of milliseconds to prepare. Poll cancellation during the linear scans.
func stopped(stop *atomic.Bool, index int) bool {
	return stop != nil && index%4096 == 0 && stop.Load()
}

// build makes a BVH over the boxes b.lo[i]..b.hi[i], with at most leafMax
// boxes a leaf. b.order lists the boxes leaf by leaf.
func (b *bvhBuilder) build(leafMax int) {
	n := len(b.lo)
	b.mid = slices.Grow(b.mid[:0], n)
	b.order = slices.Grow(b.order[:0], n)
	for i := range n {
		if stopped(b.stop, i) {
			return
		}
		b.mid = append(b.mid, b.lo[i].Add(b.hi[i]).Mul(0.5))
		b.order = append(b.order, uint32(i))
	}
	b.nodes = append(b.nodes[:0], bvhNode{count: uint32(n)})
	if n == 0 {
		// Nothing to hit: a box no ray reaches (inverted).
		b.nodes[0] = bvhNode{lo: mgl32.Vec3{1, 1, 1}, hi: mgl32.Vec3{-1, -1, -1}, count: 1}
		return
	}
	b.split(0, leafMax)
}

// WebAssembly lowers floating-point min/max to runtime calls. Interior
// coordinates can skip those calls. Keep min/max for signed zero and NaNs.
func extendMin(bound, x float32) float32 {
	if runtime.GOARCH == "wasm" && x >= bound && x != 0 {
		return bound
	}
	return min(bound, x)
}

func extendMax(bound, x float32) float32 {
	if runtime.GOARCH == "wasm" && x <= bound && x != 0 {
		return bound
	}
	return max(bound, x)
}

func (b *bvhBuilder) bounds(first, count uint32) (lo, hi, clo, chi mgl32.Vec3) {
	inf := float32(math.Inf(1))
	lo, clo = mgl32.Vec3{inf, inf, inf}, mgl32.Vec3{inf, inf, inf}
	hi, chi = lo.Mul(-1), lo.Mul(-1)
	for j, i := range b.order[first : first+count] {
		if stopped(b.stop, j) {
			return
		}
		for k := range 3 {
			lo[k], hi[k] = extendMin(lo[k], b.lo[i][k]), extendMax(hi[k], b.hi[i][k])
			clo[k], chi[k] = extendMin(clo[k], b.mid[i][k]), extendMax(chi[k], b.mid[i][k])
		}
	}
	return
}

func area(lo, hi mgl32.Vec3) float32 {
	d := hi.Sub(lo)
	return d[0]*d[1] + d[1]*d[2] + d[2]*d[0]
}

type bvhBin struct {
	lo, hi mgl32.Vec3
	n      int
}

func (b *bvhBin) include(lo, hi mgl32.Vec3, n int) {
	if n == 0 {
		return
	}
	if b.n == 0 {
		b.lo, b.hi = lo, hi
	} else {
		for c := range 3 {
			b.lo[c], b.hi[c] = extendMin(b.lo[c], lo[c]), extendMax(b.hi[c], hi[c])
		}
	}
	b.n += n
}

func (b *bvhBuilder) split(ni int, leafMax int) {
	if b.stop != nil && b.stop.Load() {
		return
	}
	nd := &b.nodes[ni]
	first, count := nd.leftOrFirst, nd.count
	lo, hi, clo, chi := b.bounds(first, count)
	if b.stop != nil && b.stop.Load() {
		return
	}
	nd.lo, nd.hi = lo, hi
	if int(count) <= leafMax {
		return
	}
	// The best split over bins of the centroids along each axis.
	bestAxis, bestBin, bestCost := -1, 0, float32(math.Inf(1))
	for axis := range 3 {
		ext := chi[axis] - clo[axis]
		if ext <= 0 {
			continue
		}
		var bins [bvhBins]bvhBin
		for j, i := range b.order[first : first+count] {
			if stopped(b.stop, j) {
				return
			}
			k := min(int((b.mid[i][axis]-clo[axis])/ext*bvhBins), bvhBins-1)
			bins[k].include(b.lo[i], b.hi[i], 1)
		}
		// Accumulate each side once. Evaluate candidates from left to right
		// so equally good splits retain the same primitive order.
		var right [bvhBins]bvhBin
		for k := bvhBins - 1; k >= 1; k-- {
			if k+1 < bvhBins {
				right[k] = right[k+1]
			}
			right[k].include(bins[k].lo, bins[k].hi, bins[k].n)
		}
		var left bvhBin
		for s := 1; s < bvhBins; s++ {
			bin := &bins[s-1]
			left.include(bin.lo, bin.hi, bin.n)
			r := &right[s]
			if left.n == 0 || r.n == 0 {
				continue
			}
			if cost := float32(left.n)*area(left.lo, left.hi) + float32(r.n)*area(r.lo, r.hi); cost < bestCost {
				bestAxis, bestBin, bestCost = axis, s, cost
			}
		}
	}
	var mid uint32
	if bestAxis < 0 {
		mid = count / 2 // every centroid in one place: split the list
	} else {
		ext := chi[bestAxis] - clo[bestAxis]
		part := b.order[first : first+count]
		l := 0
		for j := range part {
			if stopped(b.stop, j) {
				return
			}
			if min(int((b.mid[part[j]][bestAxis]-clo[bestAxis])/ext*bvhBins), bvhBins-1) < bestBin {
				part[l], part[j] = part[j], part[l]
				l++
			}
		}
		mid = uint32(l)
	}
	left := uint32(len(b.nodes))
	b.nodes = append(b.nodes, bvhNode{leftOrFirst: first, count: mid}, bvhNode{leftOrFirst: first + mid, count: count - mid})
	b.nodes[ni].leftOrFirst, b.nodes[ni].count = left, 0
	b.split(int(left), leafMax)
	b.split(int(left)+1, leafMax)
}

// appendNodes encodes nodes for the GPU.
func appendNodes(dst []byte, nodes []bvhNode, stop *atomic.Bool) []byte {
	if len(nodes) == 0 {
		return dst
	}
	if stopped(stop, 0) || len(nodes) > (math.MaxInt-len(dst))/gpuBvhNodeSize {
		return nil
	}
	start := len(dst)
	size := len(nodes) * gpuBvhNodeSize
	dst = slices.Grow(dst, size)[:start+size]
	for j, nd := range nodes {
		if stopped(stop, j) {
			return nil
		}
		// Fixed offsets let the compiler check the node bounds once.
		// TestPackedRayNodes compares this layout with the generated encoder.
		d := (*[gpuBvhNodeSize]byte)(dst[start+j*gpuBvhNodeSize:])
		putF32(d[:], nd.lo[0])
		putF32(d[4:], nd.lo[1])
		putF32(d[8:], nd.lo[2])
		putU32(d[12:], nd.leftOrFirst)
		putF32(d[16:], nd.hi[0])
		putF32(d[20:], nd.hi[1])
		putF32(d[24:], nd.hi[2])
		putU32(d[28:], nd.count)
	}
	return dst
}

// rtMesh is a mesh's BVH: nodes and their triangles (three corners each,
// with the corner's normal octahedron-encoded in w), encoded for the GPU.
type rtMesh struct {
	nodes, tris     []byte
	nNodes, nTris   uint32
	nodeOff, triOff uint32
	parts           []rtPart
	deform          *rtDeform
}

// A separate root per submesh keeps adjacent materials out of each
// other's rays. Animated parts keep their topology in leaf order.
type rtPart struct {
	uv    []byte
	extra []byte // UV1 and vertex colors, also in BLAS triangle order
	rtGeometry
	rigid   *rtDeform
	source  []uint32 // native vertex indices for a rigid wind pass
	tree    []bvhNode
	corners []uint32
}

// rtGeometry locates one rigid mesh or one pose in the scene's buffers.
type rtGeometry struct {
	lo, hi          mgl32.Vec3
	nodeOff, triOff uint32
}

// build constructs the submesh BVHs and returns nil on cancellation.
func (j bvhJob) build(stop *atomic.Bool) *rtMesh {
	m := j.m
	rm := &rtMesh{}
	if j.live || len(m.Skin) != 0 || len(j.deltas) != 0 {
		rm.deform = newRTDeform(m, j.deltas, stop)
		if rm.deform == nil {
			return nil
		}
	}
	ranges := m.Submeshes
	if len(ranges) == 0 {
		ranges = []gfx.IndexRange{{Count: uint32(len(m.Indices))}}
	}
	rm.parts = make([]rtPart, len(ranges))
	for i, sub := range ranges {
		if j.hardware && rm.deform == nil {
			rm.parts[i].source = make([]uint32, 0, sub.Count)
		}
		if !rm.buildPart(&rm.parts[i], m, m.Indices[sub.First:][:sub.Count], stop) {
			return nil
		}
	}
	return rm
}

func (rm *rtMesh) buildPart(part *rtPart, m *gfx.MeshData, indices []uint32, stop *atomic.Bool) bool {
	stride := m.Format.Floats()
	pos := func(i uint32) mgl32.Vec3 {
		v := m.Vertices[int(i)*stride:]
		return mgl32.Vec3{v[0], v[1], v[2]}
	}
	corner := func(i uint32) mgl32.Vec4 {
		v := m.Vertices[int(i)*stride:]
		return mgl32.Vec4{v[0], v[1], v[2], math.Float32frombits(octNormal(mgl32.Vec3{v[3], v[4], v[5]}))}
	}
	b := bvhBuilder{stop: stop}
	nt := len(indices) / 3
	for t := range nt {
		if stopped(stop, t) {
			return false
		}
		a, c, d := pos(indices[3*t]), pos(indices[3*t+1]), pos(indices[3*t+2])
		lo := mgl32.Vec3{min(a[0], c[0], d[0]), min(a[1], c[1], d[1]), min(a[2], c[2], d[2])}
		hi := mgl32.Vec3{max(a[0], c[0], d[0]), max(a[1], c[1], d[1]), max(a[2], c[2], d[2])}
		b.lo, b.hi = append(b.lo, lo), append(b.hi, hi)
	}
	b.build(4)
	if stop != nil && stop.Load() {
		return false
	}
	part.lo, part.hi = b.nodes[0].lo, b.nodes[0].hi
	part.nodeOff, part.triOff = rm.nNodes, rm.nTris
	rm.nNodes += uint32(len(b.nodes))
	rm.nTris += uint32(len(b.order))
	if rm.deform != nil {
		part.tree = b.nodes
		part.corners = make([]uint32, 0, len(indices))
	}
	// Skinning always needs a pose. Only rigid and morph-only meshes
	// can also use a static copy of their rest geometry on the GPU.
	if len(m.Skin) == 0 {
		rm.nodes = appendNodes(rm.nodes, b.nodes, stop)
		if stop != nil && stop.Load() {
			return false
		}
		rm.tris = slices.Grow(rm.tris, len(b.order)*rayTriangleSize)
	}
	if stride >= 8 {
		part.uv = make([]byte, 0, len(indices)*8)
		if m.Format == gfx.MeshPosNormalUVTangentUV1Color {
			part.extra = make([]byte, 0, len(indices)*24)
		}
	}
	for j, t := range b.order {
		if stopped(stop, j) {
			return false
		}
		for k := range uint32(3) {
			idx := indices[3*t+k]
			if part.source != nil {
				part.source = append(part.source, idx)
			}
			if stride >= 8 {
				v := m.Vertices[int(idx)*stride:]
				part.uv = append(part.uv, make([]byte, 8)...)
				putFloats(part.uv[len(part.uv)-8:], v[6:8])
				if part.extra != nil {
					part.extra = append(part.extra, make([]byte, 24)...)
					putFloats(part.extra[len(part.extra)-24:], v[12:18])
				}
			}
			if rm.deform != nil {
				part.corners = append(part.corners, idx)
			}
			if len(m.Skin) != 0 {
				continue
			}
			v := corner(idx)
			rm.tris = append(rm.tris, make([]byte, 16)...)
			putFloats(rm.tris[len(rm.tris)-16:], v[:])
		}
	}
	return true
}

// rtScene is the ray-traced scene: the meshes' BVHs, this frame's
// instances, and the GPU buffers they live in.
type rtScene struct {
	streams    map[gfx.MeshID]*rayStream
	delta      rayDelta
	shadowless bool // the coverage says which materials cast no shadows
	honest     bool // a reference of the scene's own look is being traced
	coverage   rayCoverage
	alpha      map[gfx.TextureID]rayAlpha
	native     hardwareRays
	meshes     map[gfx.MeshID]*rtMesh
	dirty      bool // meshes changed: rebuild the mesh buffers
	nodesStale bool // native traversal skipped the portable static node upload
	bvh        bvhQueue

	blasNodes, blasTris, tlasNodes, instances gfx.BufferID
	caps                                      [5]uint64 // the buffers' sizes
	gen                                       uint64    // bumped when a buffer is replaced

	pipe       gfx.PipelineID
	failed     bool
	on         bool // this frame traces rays
	warnedPose bool

	tlas                    bvhBuilder
	top                     rayTopLevel
	sparse                  bool
	visited                 int
	inst                    []gpuRtInstance
	instOrder               []int32
	geometry                []rtGeometry
	poses                   rtPoses
	gpu                     rayDeformer
	staticNodes, staticTris uint64 // byte lengths of the rigid prefixes
	scratch                 []byte
	tlasData, instanceData  []byte
}

// addMesh queues a mesh's BVH to be built on the background builder,
// from a copy of its vertices and indices.
func (s *rtScene) addMesh(id gfx.MeshID, m *gfx.MeshData, deltas []uint32, hardware bool, log *slog.Logger) {
	// The mesh upload already owns its packed morph deltas.
	data := &gfx.MeshData{Format: m.Format, Vertices: slices.Clone(m.Vertices), Indices: slices.Clone(m.Indices),
		Submeshes: slices.Clone(m.Submeshes), Skin: slices.Clone(m.Skin)}
	if m.Baked != nil {
		data.Baked = new(gfx.BakedMotion) // says how to read the deltas
	}
	s.bvh.add(bvhJob{id: id, m: data, deltas: deltas, hardware: hardware}, log)
}

func (s *rtScene) removeMesh(id gfx.MeshID) {
	delete(s.streams, id)
	s.bvh.remove(id)
	if _, ok := s.meshes[id]; ok {
		delete(s.meshes, id)
		s.dirty = true
	}
}

// collectBVHs takes the completed BVHs of meshes that still exist and
// reports whether more builds are pending.
func (r *Renderer) collectBVHs() bool {
	s := &r.rt
	done, pending := s.bvh.take()
	for _, d := range done {
		if _, ok := r.meshes.Get(meshHandle(d.id)); !ok || d.m == nil {
			continue // destroyed meanwhile
		}
		if s.meshes == nil {
			s.meshes = map[gfx.MeshID]*rtMesh{}
		}
		s.meshes[d.id] = d.m
		s.dirty = true
	}
	return pending
}

// bvhQueue builds mesh BVHs on a background task (§5.6: a TaskGroup the
// renderer owns), one at a time, oldest first. The frame takes finished
// ones at its start (collectBVHs), a safe point.
type bvhQueue struct {
	mu       sync.Mutex
	queue    []bvhJob
	done     []bvhDone
	building gfx.MeshID // 0: none
	built    uint64
	closed   bool
	permit   bool // one mesh per ray-traced browser frame
	tasks    *core.TaskGroup
	wake     chan struct{} // holds one wake-up; full: one is queued (drop-newest)
	stop     atomic.Bool   // set by close: builds give up
}

type bvhJob struct {
	live, hardware bool
	id             gfx.MeshID
	m              *gfx.MeshData
	deltas         []uint32
}

type bvhDone struct {
	id gfx.MeshID
	m  *rtMesh
}

func (q *bvhQueue) add(job bvhJob, log *slog.Logger) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.queue = append(q.queue, job)
	// The browser renderer grants work only on frames requesting rays.
	if runtime.GOOS != "js" {
		q.wakeLocked(log)
	}
}

// Browser goroutines share the frame thread. Let the worker process at
// most one mesh per ray-traced frame so it yields to the browser between
// builds. A raster frame cancels any unused grant, even after first use.
func (q *bvhQueue) browserFrame(trace bool, log *slog.Logger) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.permit = trace && !q.closed && len(q.queue) > 0
	if q.permit {
		q.wakeLocked(log)
	}
	// Count work before releasing the lock. Even a build finished since
	// collectBVHs cannot participate until the next frame.
	return q.permit || q.building != 0 || len(q.done) > 0
}

func (q *bvhQueue) wakeLocked(log *slog.Logger) {
	if q.tasks == nil {
		q.wake = make(chan struct{}, 1)
		q.tasks = core.NewTaskGroup(context.Background(), "render.bvh", func(e *core.TaskError) {
			log.Error("render: BVH builder failed", "err", e)
		})
		_ = q.tasks.Go("build", q.worker) // cannot fail: the group was just made
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// remove drops a queued build of a destroyed mesh.
func (q *bvhQueue) remove(id gfx.MeshID) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.queue = slices.DeleteFunc(q.queue, func(j bvhJob) bool { return j.id == id })
	q.done = slices.DeleteFunc(q.done, func(d bvhDone) bool { return d.id == id })
}

// pending returns the number of BVHs queued or building.
func (q *bvhQueue) pending() int {
	n, _ := q.stats()
	return n
}

// stats returns the number of BVHs queued or building, and built.
func (q *bvhQueue) stats() (pending int, built uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	pending = len(q.queue)
	if q.building != 0 {
		pending++
	}
	return pending, q.built
}

// take returns the finished BVHs and reports whether more are pending.
func (q *bvhQueue) take() ([]bvhDone, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := q.done
	q.done = nil
	// Capture pending work under the same lock: a build finishing
	// after take cannot participate until the next frame.
	return d, len(q.queue) > 0 || q.building != 0
}

func (q *bvhQueue) worker(ctx context.Context) error {
	for {
		q.mu.Lock()
		if len(q.queue) == 0 || q.closed || (runtime.GOOS == "js" && !q.permit) {
			q.mu.Unlock()
			select {
			case <-q.wake:
				continue
			case <-ctx.Done():
				return nil
			}
		}
		q.permit = false
		j := q.queue[0]
		q.queue[0] = bvhJob{}
		q.queue = q.queue[1:]
		q.building = j.id
		q.mu.Unlock()
		m := j.build(&q.stop)
		q.mu.Lock()
		if q.building == j.id && m != nil { // not removed meanwhile
			q.done = append(q.done, bvhDone{j.id, m})
			q.built++
		}
		q.building = 0
		q.mu.Unlock()
	}
}

// close stops the builder, abandoning queued and running builds.
func (q *bvhQueue) close() error {
	q.mu.Lock()
	q.closed = true
	q.queue, q.done = nil, nil
	tasks := q.tasks
	q.mu.Unlock()
	q.stop.Store(true)
	if tasks == nil {
		return nil
	}
	return tasks.Shutdown(10 * time.Second)
}

// ensure makes buffer k at least size bytes, replacing it if smaller.
func (r *Renderer) rtEnsure(k int, dst *gfx.BufferID, label string, size uint64) error {
	s := &r.rt
	size = max(size, 256)
	vertexOutput := k == 1 && s.gpu.bytes != 0
	if *dst != 0 && s.caps[k] >= size && (!vertexOutput || *dst == s.gpu.output) {
		return nil
	}
	limit := r.cullLimit()
	if size > limit {
		return fmt.Errorf("%w: %s needs %d bytes, storage capacity %d", gfx.ErrUnsupported, label, size, limit)
	}
	capacity := max(s.caps[k], 256)
	for capacity < size {
		capacity = min(capacity*2, limit)
	}
	// The combined plan can choose exact allocation under memory pressure.
	if k < 2 && s.poses.budget.planned[k] >= size {
		capacity = min(capacity, s.poses.budget.planned[k])
	}
	create := r.dev.CreateBuffer
	usage := gfx.BufferStorage | gfx.BufferCopyDst
	if vertexOutput {
		create = r.dev.(rayVertexDevice).CreateRayVertexBuffer
		usage |= gfx.BufferCopySrc
	}
	b, err := create(&gfx.BufferDesc{Label: label, Size: capacity,
		Usage: usage, Tag: gfx.MemMesh})
	if err != nil {
		return err
	}
	if *dst != 0 {
		r.Defer(dst.Resource())
	}
	*dst, s.caps[k] = b, capacity
	if k == 2 {
		s.tlasData = s.tlasData[:0]
	}
	if k == 3 {
		s.instanceData = s.instanceData[:0]
	}
	if k == 1 {
		s.gpu.output = 0
		if vertexOutput {
			s.gpu.output = b
		}
	}
	s.gen++
	return nil
}

// prepareRayTracing selects traversal, updates the acceleration structures
// and uploads the current frame's shading data.
func (r *Renderer) prepareRayTracing(p *gfx.FramePacket) error {
	return r.prepareFrameRays(p, false)
}

func (r *Renderer) prepareFrameRays(p *gfx.FramePacket, reuse bool) error {
	s := &r.rt
	previous := s.sparse
	s.sparse = false
	s.visited = 0
	s.native.active = false
	if s.native.group != 0 {
		defer func() {
			if !s.native.active {
				s.native.releaseScene(r)
			}
		}()
	}
	pending := r.collectBVHs()
	enabled := p.Environment.RayTracing
	if r.stats.Preset != "" {
		enabled = r.presetRays()
	}
	s.on = r.builtins && !r.cfg.DisableRayTracing && enabled && !r.opts.noShadows && !r.opts.noAO && !s.failed
	if runtime.GOOS == "js" {
		pending = s.bvh.browserFrame(s.on, r.log)
	}
	if !s.on {
		return nil
	}
	if pending {
		r.incomplete = true // a mesh's BVH is still being built
	}
	if s.pipe == 0 {
		if err := r.buildRTPipeline(); err != nil {
			s.failed, s.on = true, false
			r.log.Error("render: ray tracing is off", "err", err)
			return nil
		}
	}
	if s.dirty {
		s.layoutStatic()
	}
	// Native traversal indexes the shader records directly in packet order.
	// Only prepare portable tree data when it will actually be consumed.
	var native gfx.RayQueryDevice
	if r.cfg.HardwareRayQueries && len(p.Instances) != 0 {
		var err error
		native, err = s.native.device(r)
		if err != nil {
			return err
		}
	}
	scene := r.scenes.source
	defer func() { clear(s.gpu.tasks) }()
	env := &p.Environment
	if want := s.honest || env.LightTracing.Mode != gfx.TracedLightOff || env.Caustics.Photons > 0; s.shadowless != want {
		s.shadowless, reuse = want, false
	}
	if previous && reuse && scene != nil && scene.tail == 0 && !scene.full && !pending && !s.dirty && s.delta.native == (native != nil) && len(s.delta.index) == len(p.Instances) {
		if ok, err := r.patchRayScene(p, scene, native); ok || err != nil {
			s.sparse = err == nil
			if err != nil {
				s.poses.valid = 0
				s.tlasData = s.tlasData[:0]
				if s.delta.native {
					s.native.releaseScene(r)
				}
			}
			return err
		}
		s.poses.valid = 0
		s.tlasData = s.tlasData[:0]
		if s.delta.native {
			s.native.releaseScene(r)
		}
	}
	s.visited = len(p.Instances)
	if err := r.collectRayGeometry(p, native != nil); err != nil || !s.on {
		return err
	}
	if len(s.instOrder) == 0 && (pending || len(p.Instances) != 0) {
		s.on = false // nothing traceable, e.g. a fully transparent scene
		return nil
	}
	if native != nil {
		if err := s.gpu.dispatch(r, p); err != nil {
			if errors.Is(err, gfx.ErrDeviceLost) {
				return err
			}
			s.gpu.failed = true
			r.log.Warn("render: using CPU ray deformation", "err", err)
			if err := r.collectRayGeometry(p, true); err != nil || !s.on {
				return err
			}
		}
		if err := s.native.prepare(r, p, native); err != nil {
			return err
		}
		if !s.native.active {
			// Recreate all node data for this frame on a failed build.
			if err := r.collectRayGeometry(p, false); err != nil || !s.on {
				return err
			}
		}
	}
	if err := r.uploadBLAS(); err != nil {
		return err
	}
	if err := r.uploadRayInstances(p); err != nil {
		return err
	}
	s.sparse = s.on && !pending && len(s.instOrder) > 0 && scene != nil
	if s.sparse {
		s.delta.indexScene(r, p)
	}
	return nil
}

func (r *Renderer) collectRayGeometry(p *gfx.FramePacket, native bool) error {
	s := &r.rt
	s.poses.reset(!native && !s.dirty)
	s.gpu.reset(r, native)
	if r.animation.gpu && !s.gpu.enabled {
		// A device can reject native traversal or ray vertex storage after
		// GPU playback has already been selected for the raster pass.
		r.animation.sampleRayPalettes(p, nil)
		original := p.Joints
		p.Joints = r.animation.scratch
		defer func() { p.Joints = original }()
	}
	s.geometry = s.geometry[:0]
	// The instances' BVH, over their world-space boxes.
	t := &s.tlas
	t.lo, t.hi = t.lo[:0], t.hi[:0]
	if native {
		t.order, t.nodes = t.order[:0], t.nodes[:0]
	}
	s.instOrder = s.instOrder[:0]
	for i := range p.Instances {
		in := &p.Instances[i]
		m, ok := s.meshes[in.Mesh]
		if !ok || uint64(in.Submesh) >= uint64(len(m.parts)) {
			continue
		}
		if mat, valid := r.material(in.Material); valid && mat.blend && mat.base[3]*in.Color[3] <= 0 {
			continue
		}
		part := &m.parts[in.Submesh]
		g := part.rtGeometry
		g.nodeOff += m.nodeOff
		g.triOff += m.triOff
		state := r.morphs.state(int32(i))
		stream := s.streams[in.Mesh]
		wind := r.rayWind(p, i)
		source := m.poseSource(in.Submesh, wind)
		if source != nil && (wind != nil || stream != nil || len(source.skin) != 0 || state != 0) {
			var joints []mgl32.Mat4
			if len(source.skin) != 0 {
				mesh, valid := r.meshes.Get(meshHandle(in.Mesh))
				if !valid {
					continue
				}
				var err error
				joints, err = jointsOf(p, in, mesh)
				if err != nil {
					return err
				}
				if joints == nil {
					continue // over the raster palette limit
				}
			}
			input := rayPoseInput{joints: joints, revision: stream.pose(source, s.gpu.enabled)}
			if r.animation.gpu && s.gpu.enabled && len(joints) != 0 {
				input = rayPoseInput{playback: r.animation.rayPose(in.Palette)}
			}
			input.wind = wind
			g, ok = s.pose(source, part, in, input, state, r.morphs.data, r, native)
			if !ok {
				// Keep raster shadows and AO for the whole frame if a
				// pose would exceed the budget or has invalid bounds.
				if !s.warnedPose {
					r.log.Warn("render: using raster shadows and AO because animated ray geometry exceeded the frame budget or produced invalid bounds", "mesh", in.Mesh)
					s.warnedPose = true
				}
				s.on = false
				return nil
			}
		}
		s.geometry = append(s.geometry, g)
		if native {
			t.order = append(t.order, uint32(len(s.instOrder)))
		} else {
			lo, hi := transformBox(in.Transform, g.lo, g.hi)
			t.lo, t.hi = append(t.lo, lo), append(t.hi, hi)
		}
		s.instOrder = append(s.instOrder, int32(i))
	}
	return nil
}

func (r *Renderer) uploadRayInstances(p *gfx.FramePacket) error {
	s := &r.rt
	t := &s.tlas
	if !s.native.active && (s.top.update(t) || len(s.tlasData) == 0) {
		s.scratch = appendNodes(s.scratch[:0], t.nodes, nil)
		if err := r.rtEnsure(2, &s.tlasNodes, "rt.tlas_nodes", uint64(len(s.scratch))); err != nil {
			s.tlasData = s.tlasData[:0]
			return err
		}
		if err := writeResidentRecords(r.dev, s.tlasNodes, &s.tlasData, s.scratch, gpuBvhNodeSize); err != nil {
			return err
		}
	} else if s.native.active && s.tlasNodes == 0 {
		// The shared layout requires a binding, even without portable nodes.
		if err := r.rtEnsure(2, &s.tlasNodes, "rt.tlas_nodes", 0); err != nil {
			return err
		}
	}
	s.inst = s.inst[:0]
	for _, k := range t.order {
		in := &p.Instances[s.instOrder[k]]
		m := s.geometry[k]
		s.inst = append(s.inst, r.rayRecord(in, m))
	}
	if err := r.uploadCoverage(p); err != nil {
		return err
	}
	if len(s.inst) == 0 {
		s.inst = append(s.inst, gpuRtInstance{})
	}
	s.scratch = s.scratch[:0]
	for i := range s.inst {
		n := len(s.scratch)
		s.scratch = append(s.scratch, make([]byte, gpuRtInstanceSize)...)
		s.inst[i].Encode(s.scratch[n:])
	}
	if err := r.rtEnsure(3, &s.instances, "rt.instances", uint64(len(s.scratch))); err != nil {
		return err
	}
	return writeResidentRecords(r.dev, s.instances, &s.instanceData, s.scratch, gpuRtInstanceSize)
}

// transformBox returns the world box of an object box under m.
func transformBox(m mgl32.Mat4, lo, hi mgl32.Vec3) (wlo, whi mgl32.Vec3) {
	// Each axis is a sum of independent terms. Pick the smaller and
	// larger product per column, keeping the corner transform's sum order.
	for a := range 3 {
		x, y, z := m[a], m[4+a], m[8+a]
		wlo[a] = min(x*lo[0], x*hi[0]) + min(y*lo[1], y*hi[1]) + min(z*lo[2], z*hi[2]) + m[12+a]
		whi[a] = max(x*lo[0], x*hi[0]) + max(y*lo[1], y*hi[1]) + max(z*lo[2], z*hi[2]) + m[12+a]
	}
	if !finite(wlo[:]...) || !finite(whi[:]...) {
		return transformBoxCorners(m, lo, hi)
	}
	return
}

// Preserve the original NaN propagation if any intermediate overflows.
func transformBoxCorners(m mgl32.Mat4, lo, hi mgl32.Vec3) (wlo, whi mgl32.Vec3) {
	inf := float32(math.Inf(1))
	wlo, whi = mgl32.Vec3{inf, inf, inf}, mgl32.Vec3{-inf, -inf, -inf}
	for k := range 8 {
		c := mgl32.Vec3{lo[0], lo[1], lo[2]}
		if k&1 != 0 {
			c[0] = hi[0]
		}
		if k&2 != 0 {
			c[1] = hi[1]
		}
		if k&4 != 0 {
			c[2] = hi[2]
		}
		w := m.Mul4x1(c.Vec4(1)).Vec3()
		for a := range 3 {
			wlo[a], whi[a] = min(wlo[a], w[a]), max(whi[a], w[a])
		}
	}
	return
}

// buildRTPipeline compiles the trace's compute pipeline.
func (r *Renderer) buildRTPipeline() error {
	if err := r.checkWorkgroup(rtShader, 8, 8); err != nil {
		return err
	}
	text, _ := builtinFile("rt.wgsl")
	src, err := expand("rt.wgsl", text, nil)
	if err != nil {
		return err
	}
	wgsl, err := preprocess(src.text, func(string) bool { return false })
	if err != nil {
		return err
	}
	sh, err := createBuiltinShader(r.dev, &gfx.ShaderDesc{Label: rtShader, WGSL: wgsl})
	if err != nil {
		return src.locate(err)
	}
	defer r.Defer(sh.Resource())
	r.rt.pipe, err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: rtShader, Shader: sh, Entry: "cs_trace",
		BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute}})
	return err
}

func (s *rtScene) free(r *Renderer) {
	s.native.free(r)
	s.gpu.free(r)
	s.meshes, s.geometry, s.poses = nil, nil, rtPoses{}
	for _, b := range []*gfx.BufferID{&s.blasNodes, &s.blasTris, &s.tlasNodes, &s.instances, &s.coverage.buffer} {
		if *b != 0 {
			r.Defer(b.Resource())
			*b = 0
		}
	}
	s.tlasData, s.instanceData = nil, nil
	s.top = rayTopLevel{}
	r.Defer(s.coverage.tiles.pipe.Resource())
	r.Defer(s.coverage.tiles.layout.Resource())
	s.alpha, s.coverage = nil, rayCoverage{}
	if s.pipe != 0 {
		r.Defer(s.pipe.Resource())
		s.pipe = 0
	}
}

// rtTargets makes the view's ray-tracing results buffer and its groups.
func (r *Renderer) rtTargets(t *viewTargets, label string) error {
	var err error
	if t.rtOut, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".rt", Size: r.traceBytes(t.bw, t.bh),
		Usage: gfx.BufferStorage, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	rb := rtResolvePassBindings{RtResult: t.rtOut, RtResolveDepth: t.depth}
	t.rtResolve, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".rt_resolve", Layout: r.lay.rtResolvePass,
		Entries: rb.entries()})
	if err != nil {
		r.Defer(t.rtOut.Resource())
		t.rtOut = 0
		return err
	}
	t.rtTrace = [2]rayTraceGroup{}
	return nil
}

// Cache both temporal input bindings so ping-pong history never creates
// a group per frame. Scene, light and volume buffer growth invalidate it.
type rayTraceGroup struct {
	id              gfx.BindGroupID
	sceneGen, giGen uint64
	depth           gfx.TextureID
	lights          gfx.BufferID
}

// rtGroup returns the view's trace group, remade when the scene's buffers
// were replaced.
func (r *Renderer) rtGroup(t *viewTargets) (gfx.BindGroupID, error) {
	return r.rayGroup(t, &t.rtTrace, t.rtOut, r.shared.envIrr)
}

// rayGroup is a cached group of the ray-tracing layout that writes to out
// and lights rays with env.
func (r *Renderer) rayGroup(t *viewTargets, slots *[2]rayTraceGroup, out gfx.BufferID, env gfx.TextureID) (gfx.BindGroupID, error) {
	s := &r.rt
	prev := 1 - t.taa.write
	depth := t.taa.frames[prev].color
	if depth == 0 {
		depth = r.shared.whiteLinear
	}
	slot := &slots[prev]
	if slot.id != 0 && slot.sceneGen == s.gen && slot.giGen == r.gi.gen && slot.depth == depth && slot.lights == t.lb.lights {
		return slot.id, nil
	}
	probes, err := r.giBuffer()
	if err != nil {
		return 0, err
	}
	b := rtComputeBindings{CloudShadeMap: r.cloudShade(), RtPreviousHdr: t.hdr, RtPreviousDepth: depth, RtPreviousRefl: t.rtRefl, RtLights: t.lb.lights, GiProbes: probes, RtCoverage: s.coverage.buffer, RtDepth: t.depth, BlasNodes: s.blasNodes, BlasTris: s.blasTris, TlasNodes: s.tlasNodes,
		RtInstances: s.instances, RtOut: out, RtIrradiance: env, RtSampler: r.shared.clampSampler}
	g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "rt.trace", Layout: r.lay.rtCompute, Entries: b.entries()})
	if err != nil {
		return 0, err
	}
	r.Defer(slot.id.Resource())
	*slot = rayTraceGroup{id: g, sceneGen: s.gen, giGen: r.gi.gen, depth: depth, lights: t.lb.lights}
	return g, nil
}

// rtPass traces the view's rays and resolves them into the AO map and the
// reflection texture (replacing SSAO, contact shadows and sun shadow maps).
type rtPass struct{ r *Renderer }

func (rtPass) Name() string     { return "raytrace" }
func (rtPass) OwnTargets() bool { return true }

func (p rtPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.rtOn {
		return nil
	}
	ao, ok1, f1 := r.ready(fullscreenKey(rtResolveAO, 0, aoFormat))
	refl, ok2, f2 := r.ready(fullscreenKey(rtResolveRefl, 0, hdrFormat))
	if f1 || f2 {
		return errBuiltinFailed
	}
	c := ctx.Cmds
	if t.path.alone {
		// Traced paths light every material: nothing reads these results.
		ok1, ok2 = false, false
	} else {
		g, err := r.rtGroup(t)
		if err != nil {
			return fmt.Errorf("render: ray tracing: %w", err)
		}
		c.BeginCompute()
		pipe := r.rt.pipe
		if r.rt.native.active {
			pipe = r.rt.native.pipe
		}
		c.SetPipeline(r.rayPipeline(pipe, "rt.wgsl", "cs_trace", r.rt.native.active))
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, g)
		if r.rt.native.active {
			c.SetBindGroup(2, r.rt.native.group)
		}
		c.Dispatch(((t.w+1)/2+7)/8, ((t.h+1)/2+7)/8, 1)
		c.EndPass()
	}
	if t.indirect.on {
		if err := t.indirect.encode(ctx, r, t); err != nil {
			return fmt.Errorf("render: per-pixel indirect light: %w", err)
		}
	}
	// Until a resolve pipeline is built: no occlusion, no shadow, no hits.
	for _, e := range []struct {
		target gfx.TextureID
		pipe   gfx.PipelineID
		ok     bool
		clear  gfx.Color
	}{{t.ao, ao, ok1, gfx.Color{R: 1, G: 1, B: 1, A: 1}}, {t.rtRefl, refl, ok2, gfx.Color{}}} {
		c.BeginPass(gfx.RenderPassDesc{Label: "rt.resolve", Color: gfx.ColorAttachment{Target: e.target, Clear: e.clear},
			Width: t.w, Height: t.h})
		if e.ok {
			c.SetPipeline(e.pipe)
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, t.rtResolve)
			c.Draw(3, 1, 0, 0)
		}
		c.EndPass()
	}
	if t.indirect.on {
		return t.indirect.encodeResolve(ctx, r, t)
	}
	return nil
}

// octNormal encodes a normal on an octahedron as two snorm16s (the
// trace's corner_normal decodes it).
func octNormal(n mgl32.Vec3) uint32 {
	l := abs32(n[0]) + abs32(n[1]) + abs32(n[2])
	if l == 0 {
		return 0
	}
	x, y, z := n[0]/l, n[1]/l, n[2]/l
	if z < 0 {
		x, y = (1-abs32(y))*signNZ(x), (1-abs32(x))*signNZ(y)
	}
	snorm := func(v float32) uint32 {
		return uint32(uint16(int16(math.Round(float64(max(-1, min(1, v)) * 32767)))))
	}
	return snorm(x) | snorm(y)<<16
}

func abs32(v float32) float32 { return float32(math.Abs(float64(v))) }

func signNZ(v float32) float32 {
	if v < 0 {
		return -1
	}
	return 1
}

func (r *Renderer) rayRecord(in *gfx.Instance, m rtGeometry) gpuRtInstance {
	inv := in.Transform.Inv()
	// The colour reflections show, and in w the roughness (the trace
	// reflects only glossy surfaces).
	var emission mgl32.Vec4
	albedo := mgl32.Vec4{in.Color[0], in.Color[1], in.Color[2], 1}
	if mat, ok := r.material(in.Material); ok {
		emission = mat.emission
		albedo = mgl32.Vec4{albedo[0] * mat.base[0], albedo[1] * mat.base[1], albedo[2] * mat.base[2], mat.rough}
		if mat.lit.Shader == oceanShader {
			albedo = mgl32.Vec4{.0015, .023, .062, mat.rough}
		}
	}
	// Whole twos above the roughness are the light channels it is not in.
	albedo[3] += 2 * float32(unshared(in.Channels))
	return gpuRtInstance{Inv0: inv.Row(0), Inv1: inv.Row(1), Inv2: inv.Row(2),
		Offsets: [4]uint32{m.nodeOff, m.triOff}, Albedo: albedo, Emission: emission}
}
