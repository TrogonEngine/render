package render

import (
	"cmp"
	"errors"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// RayInstancesVisited counts packet records inspected during the latest
// frame's ray preparation. A retained camera-only frame needs none.
func (r *Renderer) RayInstancesVisited() int { return r.rt.visited }

// A traceable part can be absent from the draw stream and vice versa.
// Keep this correspondence independently of BVH leaf order.
type rayDelta struct {
	placements      rayPlacementEdits
	wind            []int
	field           gfx.Wind
	live            []rayStreamInstance
	native          bool
	index           []int32
	animated, edits []int
	changed         map[rtPoseKey]rtGeometry
	slots           map[uint32]int
	refits          []uint32
}

func (d *rayDelta) indexScene(r *Renderer, p *gfx.FramePacket) {
	s := &r.rt
	d.wind = d.wind[:0]
	d.field = p.Environment.Wind
	d.native = s.native.active
	d.index = slices.Grow(d.index[:0], len(p.Instances))[:len(p.Instances)]
	clear(d.index)
	d.live = d.live[:0]
	d.animated = d.animated[:0]
	for k, i := range s.instOrder {
		d.index[i] = int32(k) + 1
		if m, ok := r.material(p.Instances[i].Material); ok && m.margin > 0 {
			d.wind = append(d.wind, int(i))
		}
		if stream := s.streams[p.Instances[i].Mesh]; stream != nil {
			d.live = append(d.live, rayStreamInstance{int(i), stream.revision})
		}
		if p.Instances[i].Palette != 0 {
			d.animated = append(d.animated, int(i))
		}
	}
	clear(d.slots)
	if s.poses.valid > 0 && d.slots == nil {
		d.slots = make(map[uint32]int)
	}
	for i, v := range s.poses.slots[:s.poses.valid] {
		d.slots[v.geometry.triOff] = i
	}
	if d.native {
		if _, ok := r.dev.(rayPlacementDevice); ok {
			d.placements.index(&s.native)
		}
		for i := range s.native.reuse {
			s.native.reuse[i] = uint32(i + 1)
		}
	}
}

func (r *Renderer) patchRayScene(p *gfx.FramePacket, scene *Scene, dev gfx.RayQueryDevice) (bool, error) {
	s := &r.rt
	d, c, t := &s.delta, &s.top, &s.tlas
	if !d.native && len(s.tlasData) < len(t.nodes)*gpuBvhNodeSize || len(s.instanceData) < len(t.order)*gpuRtInstanceSize {
		return false, nil
	}
	if d.native && s.native.group == 0 {
		return false, nil
	}
	d.edits = append(d.edits[:0], scene.dirty...)
	if r.animation.gpu && r.animation.changed {
		for _, i := range d.animated {
			if !scene.marked[i] && r.animation.changedPalette(p, p.Instances[i].Palette) {
				d.edits = append(d.edits, i)
			}
		}
	}
	for j, record := range d.live {
		rev := s.streams[p.Instances[record.index].Mesh].revision
		if rev != record.revision {
			if !scene.marked[record.index] {
				d.edits = append(d.edits, record.index)
			}
			d.live[j].revision = rev
		}
	}
	if d.field != p.Environment.Wind {
		d.edits = append(d.edits, d.wind...)
		d.field = p.Environment.Wind
	}
	// Upload coalescing requires ascending geometry offsets even if the first
	// use of a shared pose was outside the packet edit list.
	slices.SortFunc(d.edits, func(i, j int) int {
		x, y := d.index[i], d.index[j]
		if x == 0 || y == 0 {
			return int(x) - int(y)
		}
		return cmp.Or(cmp.Compare(s.geometry[x-1].triOff, s.geometry[y-1].triOff), cmp.Compare(i, j))
	})
	d.edits = slices.Compact(d.edits)
	for _, i := range d.edits {
		in := &p.Instances[i]
		if mat, ok := r.material(in.Material); ok && mat.blend {
			m := s.meshes[in.Mesh]
			want := m != nil && int(in.Submesh) < len(m.parts) && !(mat.base[3]*in.Color[3] <= 0)
			if want != (d.index[i] != 0) {
				return false, nil
			}
		}
	}
	s.visited = len(d.edits)
	if len(d.edits) > 0 && r.animation.gpu && !s.gpu.enabled && (r.animation.changed || len(scene.weights) != 0) {
		r.animation.sampleRayPalettes(p, d.edits)
		original := p.Joints
		p.Joints = r.animation.scratch
		defer func() { p.Joints = original }()
	}
	c.start()
	d.refits = d.refits[:0]
	d.placements.dirty = d.placements.dirty[:0]
	clear(d.changed)
	s.poses.uploads = [2]instanceUploads{}

	for _, i := range d.edits {
		k := d.index[i] - 1
		if k < 0 {
			continue
		}
		in, g := &p.Instances[i], s.geometry[k]
		mat, valid := r.material(in.Material)
		if (valid && mat.margin > 0 || s.streams[in.Mesh] != nil || len(scene.joints) != 0 || len(scene.weights) != 0 || r.animation.gpu && r.animation.changed) && uint64(g.triOff)*rayTriangleSize >= s.staticTris {
			var ok bool
			g, ok = r.updateRayPose(p, i, g)
			if !ok {
				return false, nil
			}
			s.geometry[k] = g
		}
		if d.native {
			place := &s.native.previous[k]
			for j := range 3 {
				row := in.Transform.Row(j)
				copy(place.transform[4*j:], row[:])
			}
			if s.native.instances[k].Transform != place.transform {
				d.placements.dirty = append(d.placements.dirty, uint32(k))
				s.native.instances[k].Transform = place.transform
			}
		} else {
			t.lo[k], t.hi[k] = transformBox(in.Transform, g.lo, g.hi)
			c.touch(t, int(k))
		}
	}
	if d.native {
		ok, err := r.submitRayEdits(p, dev)
		if !ok || err != nil {
			return false, err
		}
	} else {
		if !c.refit(t) {
			t.nodes = t.nodes[:0]
			return false, nil
		}
		if len(d.changed) > 0 {
			if err := r.uploadBLAS(); err != nil {
				return false, err
			}
		}
		var nodes instanceUploads
		slices.Sort(c.changed)
		for _, k := range c.changed {
			at := int(k) * gpuBvhNodeSize
			appendNodes(s.tlasData[:at], t.nodes[k:k+1], nil)
			nodes.split(at, at+gpuBvhNodeSize)
		}
		if err := nodes.write(r.dev, s.tlasNodes, s.tlasData); err != nil {
			s.tlasData = s.tlasData[:0]
			return false, err
		}
	}
	var records instanceUploads
	for _, i := range d.edits {
		k := d.index[i] - 1
		if k < 0 {
			continue
		}
		slot := uint32(k)
		if !d.native {
			slot = t.nodes[c.leaf[k]].leftOrFirst
		}
		in := &p.Instances[i]
		record := r.rayRecord(in, s.geometry[k])
		if mat, ok := r.material(in.Material); ok && (mat.mask || mat.blend) {
			record.Offsets[2] = math.Float32bits(mat.base[3] * in.Color[3])
			record.Offsets[3] = s.inst[slot].Offsets[3]
		}
		if s.inst[slot] == record {
			continue
		}
		s.inst[slot] = record
		record.Encode(s.instanceData[int(slot)*gpuRtInstanceSize:])
		c.records = append(c.records, slot)
	}
	slices.Sort(c.records)
	for _, slot := range c.records {
		at := int(slot) * gpuRtInstanceSize
		records.split(at, at+gpuRtInstanceSize)
	}
	if err := records.write(r.dev, s.instances, s.instanceData); err != nil {
		s.instanceData = s.instanceData[:0]
		return false, err
	}
	return true, nil
}

func (r *Renderer) submitRayEdits(p *gfx.FramePacket, dev gfx.RayQueryDevice) (bool, error) {
	s := &r.rt
	d, h := &s.delta, &s.native
	u := &s.poses.uploads[1]
	for _, span := range u.spans[:u.count] {
		if err := r.dev.WriteBuffer(s.blasTris, s.staticTris+uint64(span.start), s.poses.tris[span.start:span.end]); err != nil {
			return false, err
		}
	}
	if len(d.placements.dirty) == 0 && len(d.refits) == 0 {
		h.active = true
		h.stats = RayBuildStats{SceneReused: true, Reused: len(h.slots)}
		return true, nil
	}
	cached, ok := dev.(gfx.IncrementalRayQueryDevice)
	if !ok {
		h.releaseScene(r)
		return false, nil
	}
	if err := s.gpu.dispatch(r, p); err != nil {
		h.releaseScene(r)
		if errors.Is(err, gfx.ErrDeviceLost) {
			return false, err
		}
		s.gpu.failed = true
		return false, nil
	}
	for key, task := range s.gpu.tasks {
		slot := h.slots[key]
		slot.input.update(task.input)
		h.slots[key] = slot
	}
	group, err := d.placements.create(h, cached, d.refits)
	for _, i := range d.refits {
		h.geometry[i] = gfx.RayGeometry{}
	}
	if err != nil {
		h.releaseScene(r)
		if errors.Is(err, gfx.ErrDeviceLost) {
			return false, err
		}
		return false, nil
	}
	r.Defer(h.group.Resource())
	h.group, h.active = group, true
	h.stats = RayBuildStats{Refit: len(d.refits), Reused: len(h.slots) - len(d.refits)}
	return true, nil
}

// updateRayPose rewrites one shared triangle range in place. Static
// prefixes and every other pose retain their offsets, even for a cache
// larger than the CPU input snapshot budget.
func (r *Renderer) updateRayPose(p *gfx.FramePacket, i int, g rtGeometry) (rtGeometry, bool) {
	s := &r.rt
	d, a, h := &s.delta, &s.poses, &s.native
	in := &p.Instances[i]
	m := s.meshes[in.Mesh]
	part := &m.parts[in.Submesh]
	key := rtPoseKey{mesh: in.Mesh, part: in.Submesh}
	state := r.morphs.state(int32(i))
	if state != 0 {
		key.morphs = in.Morphs
	}
	wind := r.rayWind(p, i)
	if wind != nil {
		key.wind = wind.id
	}
	source := m.poseSource(in.Submesh, wind)
	if source == nil {
		return g, false
	}
	if len(source.skin) > 0 {
		key.palette = in.Palette
	}
	if changed, ok := d.changed[key]; ok {
		return changed, true
	}
	if old, ok := a.cache[key]; !ok || old.triOff != g.triOff {
		return g, false
	}
	input := rayPoseInput{wind: wind, revision: s.streams[in.Mesh].pose(source, s.gpu.enabled)}
	if key.palette != 0 {
		if r.animation.gpu && s.gpu.enabled {
			input.playback = r.animation.rayPose(key.palette)
		} else {
			mesh, ok := r.meshes.Get(meshHandle(in.Mesh))
			if !ok {
				return g, false
			}
			joints, err := jointsOf(p, in, mesh)
			if err != nil || joints == nil {
				return g, false
			}
			input.joints = joints
		}
	}
	if state != 0 {
		first, n := state>>morphCountBits, state&((1<<morphCountBits)-1)
		input.active = r.morphs.data[first*gpuMorphActiveSize:][:n*gpuMorphActiveSize]
	}
	slot := h.slots[key]
	off := int(uint64(g.triOff)*rayTriangleSize - s.staticTris)
	end := off + len(part.corners)*16
	if s.gpu.enabled {
		if slot.input.equal(input) {
			return g, true
		}
		for _, joint := range input.joints {
			if !finite(joint[:]...) {
				return g, false
			}
		}
		s.gpu.tasks[key] = rayTask{input, part, g.triOff, state}
		h.geometry[slot.index-1] = gfx.RayGeometry{VertexBuffer: s.blasTris, FirstVertex: g.triOff * 3, VertexCount: uint32(len(part.corners))}
		d.refits = append(d.refits, slot.index-1)
	} else {
		idx, retained := d.slots[g.triOff]
		if !d.native && retained && a.slots[idx].input.equal(input) {
			return g, true
		}
		if !a.deformVertices(source, input) {
			return g, false
		}
		if d.native {
			data := a.tris[off:end]
			for j, corner := range part.corners {
				putFloats(data[j*16:], a.vertices[corner][:])
			}
			if !slot.matches(data) {
				slot.positions = rayVertices(slot.positions, data)
				h.slots[key] = slot
				h.geometry[slot.index-1] = gfx.RayGeometry{Vertices: slot.positions}
				d.refits = append(d.refits, slot.index-1)
			}
		} else {
			nodes := int(uint64(g.nodeOff)*gpuBvhNodeSize - s.staticNodes)
			allNodes, allTris := a.nodes, a.tris
			a.nodes, a.tris = allNodes[:nodes], allTris[:off]
			a.refit(part)
			a.uploads[0].add(nodes, len(a.nodes))
			a.nodes, a.tris = allNodes, allTris
			g.lo, g.hi = a.tree[0].lo, a.tree[0].hi
			a.cache[key] = g
			if retained {
				a.slots[idx].input.update(input)
				a.slots[idx].geometry = g
			}
		}
		a.uploads[1].add(off, end)
	}
	if d.changed == nil {
		d.changed = make(map[rtPoseKey]rtGeometry)
	}
	d.changed[key] = g
	return g, true
}
