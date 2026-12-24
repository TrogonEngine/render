package render

import (
	"encoding/binary"
	"math"
	"math/bits"
	"slices"
	"sync/atomic"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// rtDeform is immutable after the builder publishes it. All parts of
// the same mesh share the rest vertices, skin and packed deltas.
type rtDeform struct {
	rest, uv []byte
	tips     []float32
	vertices []rtVertex
	skin     []gfx.Influence
	deltas   []uint32
	baked    bool // deltas are a baked motion's
}

type rtVertex struct{ pos, normal mgl32.Vec3 }

func newRTDeform(m *gfx.MeshData, deltas []uint32, stop *atomic.Bool) *rtDeform {
	stride := m.Format.Floats()
	d := &rtDeform{
		vertices: make([]rtVertex, len(m.Vertices)/stride),
		skin:     m.Skin, deltas: deltas, baked: m.Baked != nil,
	}
	if stride >= 8 {
		d.tips = make([]float32, len(d.vertices))
	}
	for i := range d.vertices {
		if stopped(stop, i) {
			return nil
		}
		v := m.Vertices[i*stride:]
		if stride >= 8 {
			d.tips[i] = v[7]
		}
		d.vertices[i] = rtVertex{mgl32.Vec3(v[:3]), mgl32.Vec3(v[3:6])}
		if len(d.skin) > 0 {
			// The worker owns this copy. Normalize exactly as skinVertices.
			w := &d.skin[i].Weights
			sum := w[0] + w[1] + w[2] + w[3]
			for k := range w {
				w[k] /= sum
			}
		}
	}
	return d
}

// Apply the selected, quantized deltas from morph.wgsl, including target
// truncation and the sparse block masks. Rays do not use tangents.
func (v rtVertex) morph(i uint32, deltas []uint32, active []byte) rtVertex {
	snorm := func(x uint32) float32 { return float32(int16(x)) / 32767 }
	normal := v.normal
	for len(active) > 0 {
		addr := binary.LittleEndian.Uint32(active[12:])
		kind, base := addr&3, addr&^3
		at := base + i*2
		scale := math.Float32frombits(binary.LittleEndian.Uint32(active))
		nscale := math.Float32frombits(binary.LittleEndian.Uint32(active[4:]))
		active = active[gpuMorphActiveSize:]
		if kind != 0 {
			block, bit := base+(i>>5)*2, uint32(1)<<(i&31)
			mask := deltas[block]
			if mask&bit == 0 {
				continue
			}
			stride := kind + 1
			if kind == 3 {
				stride = 5
			}
			at = deltas[block+1] + uint32(bits.OnesCount32(mask&(bit-1)))*stride
		}
		a, b := deltas[at], deltas[at+1]
		v.pos = v.pos.Add(mgl32.Vec3{snorm(a), snorm(a >> 16), snorm(b)}.Mul(scale))
		if kind >= 2 {
			c := deltas[at+2]
			normal = normal.Add(mgl32.Vec3{snorm(b >> 16), snorm(c), snorm(c >> 16)}.Mul(nscale))
		}
	}
	if normal.LenSqr() > 1e-12 {
		v.normal = normal.Normalize()
	}
	return v
}

// As in mesh_input.wgsl, use the cofactor of the blended transform for
// normals. The trace applies the instance transform after interpolation.
func (v rtVertex) skin(inf gfx.Influence, joints []mgl32.Mat4) rtVertex {
	var m mgl32.Mat4
	for j, w := range inf.Weights {
		if w != 0 {
			m = m.Add(joints[inf.Joints[j]].Mul(w))
		}
	}
	v.pos = m.Mul4x1(v.pos.Vec4(1)).Vec3()
	x, y, z := m.Col(0).Vec3(), m.Col(1).Vec3(), m.Col(2).Vec3()
	yz := y.Cross(z)
	n := yz.Mul(v.normal[0]).Add(z.Cross(x).Mul(v.normal[1])).Add(x.Cross(y).Mul(v.normal[2]))
	if x.Dot(yz) < 0 {
		n = n.Mul(-1)
	}
	if n.LenSqr() > 1e-30 {
		v.normal = n
	}
	return v
}

const rayTriangleSize = 3 * 16

type rtPoseKey struct {
	mesh    gfx.MeshID
	part    uint32
	palette uint32
	wind    uint32
	morphs  gfx.MorphRange
	play    uint32
}

// Each slot mirrors a consecutive part of both animated tails. Bound
// retained input snapshots even for meshes with many tiny submeshes and
// independent palettes. Excess slots still render and share within a frame.
const maxPortablePoseSlots = 1024

type portablePose struct {
	key      rtPoseKey
	input    rayPoseInput
	geometry rtGeometry
}

type rtPoses struct {
	budget      rayPoseBudget
	cache       map[rtPoseKey]rtGeometry
	last        rtPoseKey // last deformed vertices, reusable across submeshes
	count       int
	nodes, tris []byte
	// A portable upload publishes valid slots only after both writes
	// succeed. Reuse the packed tails themselves instead of copying them.
	slots           []portablePose
	valid, reusable int
	uploads         [2]instanceUploads
	verticesReady   bool
	// Reused by successive poses.
	tree     []bvhNode
	vertices []mgl32.Vec4
}

func (a *rtPoses) reset(portable bool) {
	a.reusable, a.valid = a.valid, 0
	if !portable {
		a.reusable = 0
	}
	a.uploads = [2]instanceUploads{}
	clear(a.cache)
	a.count = 0
	a.budget = rayPoseBudget{}
	a.last = rtPoseKey{}
	a.nodes, a.tris = a.nodes[:0], a.tris[:0]
}

func (s *rtScene) pose(d *rtDeform, part *rtPart, in *gfx.Instance, input rayPoseInput, state uint32, data []byte, r *Renderer, native bool) (rtGeometry, bool) {
	a := &s.poses
	key := rtPoseKey{mesh: in.Mesh, part: in.Submesh}
	if input.wind != nil {
		key.wind = input.wind.id
	}
	joints := input.joints
	if len(joints) > 0 || input.playback.clip != nil {
		key.palette = in.Palette
	}
	if state != 0 {
		key.morphs, key.play = in.Morphs, in.Play
	}
	if g, ok := a.cache[key]; ok {
		return g, true
	}
	nodes, tris := uint64(len(a.nodes)), uint64(len(a.tris))+s.gpu.bytes
	nextNodes := nodes + uint64(len(part.tree))*gpuBvhNodeSize
	if native {
		nextNodes = 0 // the hardware builder consumes triangles directly
	}
	nextTris := tris + uint64(len(part.corners))*16
	if a.budget.limit == 0 {
		a.budget = r.poseBudget(native)
	}
	boundNodes := s.staticNodes + nextNodes
	if native {
		boundNodes = 0
	}
	if !a.budget.plan(boundNodes, s.staticTris+nextTris, d.count(), s.gpu.enabled) {
		return rtGeometry{}, false
	}

	active := rayActive(state, data)
	vertexKey := key
	vertexKey.part = 0
	if a.count == 0 || vertexKey != a.last {
		if d.count() > math.MaxInt-a.count {
			return rtGeometry{}, false
		}
		a.last = vertexKey
		a.verticesReady = false
		a.count += d.count()
	}

	g := rtGeometry{triOff: uint32((s.staticTris + tris) / rayTriangleSize)}
	var slot *portablePose
	input.active = active
	if !native {
		g.nodeOff = uint32((s.staticNodes + nodes) / gpuBvhNodeSize)
		if i := len(a.cache); i < maxPortablePoseSlots {
			if i == len(a.slots) {
				a.slots = append(a.slots, portablePose{})
			}
			slot = &a.slots[i]
			old := slot.geometry
			if i < a.reusable && slot.key == key && old.nodeOff == g.nodeOff && old.triOff == g.triOff && slot.input.equal(input) {
				// Appending earlier poses cannot overwrite a matching range.
				// Its end also lies within the previous buffers' capacities.
				a.nodes = a.nodes[:nextNodes]
				a.tris = a.tris[:nextTris]
				a.cache[key] = old
				return old, true
			}
		}
	}
	// A cached first part may be followed by a newly visible part of
	// the same mesh. Its vertices must still be deformed on demand.
	if !s.gpu.enabled && !a.verticesReady {
		if !a.deformVertices(d, input) {
			return rtGeometry{}, false
		}
		a.verticesReady = true
	}
	if s.gpu.enabled {
		for _, joint := range joints {
			if !finite(joint[:]...) {
				return rtGeometry{}, false
			}
		}
		s.gpu.tasks[key] = rayTask{input, part, g.triOff, state}
		s.gpu.bytes = nextTris
	} else if native {
		// Normals use the same primitive order as the native intersection.
		out := a.reserveTriangles(len(part.corners))
		for i, corner := range part.corners {
			putFloats(out[i*16:], a.vertices[corner][:])
		}
	} else {
		a.refit(part)
		g.lo, g.hi = a.tree[0].lo, a.tree[0].hi
		if slot != nil {
			slot.key, slot.geometry = key, g
			slot.input.update(input)
		}
		a.uploads[0].add(int(nodes), int(nextNodes))
		a.uploads[1].add(int(tris), int(nextTris))
	}
	if a.cache == nil {
		a.cache = make(map[rtPoseKey]rtGeometry)
	}
	a.cache[key] = g
	return g, true
}

func (a *rtPoses) deformVertices(d *rtDeform, input rayPoseInput) bool {
	joints, active := input.joints, input.active
	a.vertices = slices.Grow(a.vertices[:0], d.count())[:d.count()]
	if d.rest != nil {
		return a.bendRigid(d, input.wind)
	}
	for i, v := range d.vertices {
		if len(active) != 0 && d.baked {
			v = v.baked(uint32(i), d.deltas, active)
		} else if len(active) != 0 {
			v = v.morph(uint32(i), d.deltas, active)
		}
		height := v.pos[1]
		if len(joints) > 0 {
			v = v.skin(d.skin[i], joints)
		}
		if input.wind != nil {
			var tip float32
			if i < len(d.tips) {
				tip = d.tips[i]
			}
			v.pos = input.wind.apply(v.pos, height, tip)
		}
		if !finite(v.pos[:]...) || !finite(v.normal[:]...) {
			return false
		}
		a.vertices[i] = v.pos.Vec4(math.Float32frombits(octNormal(v.normal)))
	}
	return true
}

func (a *rtPoses) reserveTriangles(corners int) []byte {
	start := len(a.tris)
	a.tris = slices.Grow(a.tris, corners*16)[:start+corners*16]
	return a.tris[start:]
}

// Children always follow their parents in the builder's node array. A
// reverse pass thus propagates exact leaf boxes all the way to the root.
func (a *rtPoses) refit(d *rtPart) {
	a.tree = append(a.tree[:0], d.tree...)
	out := a.reserveTriangles(len(d.corners))
	for i := len(a.tree) - 1; i >= 0; i-- {
		node := &a.tree[i]
		first := node.leftOrFirst
		var box bvhBin
		if node.count == 0 {
			for _, child := range a.tree[first : first+2] {
				box.include(child.lo, child.hi, 1)
			}
		} else {
			for j := first * 3; j < (first+node.count)*3; j++ {
				v := a.vertices[d.corners[j]]
				box.include(v.Vec3(), v.Vec3(), 1)
				putFloats(out[j*16:], v[:])
			}
		}
		node.lo, node.hi = box.lo, box.hi
	}
	a.nodes = appendNodes(a.nodes, a.tree, nil)
}

func (s *rtScene) layoutStatic() {
	ids := make([]gfx.MeshID, 0, len(s.meshes))
	for id := range s.meshes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	s.staticNodes, s.staticTris = 0, 0
	for _, id := range ids {
		m := s.meshes[id]
		m.nodeOff, m.triOff = uint32(s.staticNodes/gpuBvhNodeSize), uint32(s.staticTris/rayTriangleSize)
		s.staticNodes += uint64(len(m.nodes))
		s.staticTris += uint64(len(m.tris))
	}
}

// Keep static geometry at the front of each buffer. Write only the
// animated tails each frame unless new buffers need the static data too.
func (r *Renderer) uploadBLAS() error {
	s := &r.rt
	for i, b := range []struct {
		id     *gfx.BufferID
		label  string
		prefix uint64
		tail   []byte
	}{
		{&s.blasNodes, "rt.blas_nodes", s.staticNodes, s.poses.nodes},
		{&s.blasTris, "rt.blas_tris", s.staticTris, s.poses.tris},
	} {
		if i == 0 && s.native.active {
			// Both pipelines share a layout. Bind a minimum-sized node
			// buffer, but defer its first upload until a compute fallback.
			if err := r.rtEnsure(i, b.id, b.label, 0); err != nil {
				return err
			}
			s.nodesStale = s.nodesStale || s.dirty
			continue
		}
		old := *b.id
		if err := r.rtEnsure(i, b.id, b.label, b.prefix+uint64(len(b.tail))); err != nil {
			return err
		}
		if old != *b.id {
			s.dirty = true
		}
		if (s.dirty || i == 0 && s.nodesStale) && b.prefix != 0 {
			data := make([]byte, b.prefix)
			for _, m := range s.meshes {
				if i == 0 {
					copy(data[m.nodeOff*gpuBvhNodeSize:], m.nodes)
				} else {
					copy(data[m.triOff*rayTriangleSize:], m.tris)
				}
			}
			if err := r.dev.WriteBuffer(*b.id, 0, data); err != nil {
				return err
			}
		}
		if len(b.tail) == 0 {
			continue
		}
		if s.native.active || s.dirty || i == 0 && s.nodesStale {
			if err := r.dev.WriteBuffer(*b.id, b.prefix, b.tail); err != nil {
				return err
			}
			continue
		}
		uploads := &s.poses.uploads[i]
		for _, span := range uploads.spans[:uploads.count] {
			if err := r.dev.WriteBuffer(*b.id, b.prefix+uint64(span.start), b.tail[span.start:span.end]); err != nil {
				return err
			}
		}
	}
	s.dirty = false
	if !s.native.active {
		s.nodesStale = false
		s.poses.valid = min(len(s.poses.cache), maxPortablePoseSlots)
	}
	return nil
}
