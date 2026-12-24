package render

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Scene owns the packet arrays for a persistent scene. Use on the render
// thread. Materials, meshes, textures and irradiance remain externally owned.
// Each changed instance is queued once, even after multiple edits in a tick.
type Scene struct {
	billboardsChanged bool
	palettesChanged   bool
	joints            []int
	probeRegions      []probeRegion
	probeBoxes        bool
	weights           []int
	packet            gfx.FramePacket
	version, base     uint64
	full              bool
	motionLayout      bool
	regroup           bool
	origin            []int32 // old packet index, -1 for inserted objects
	tail              int     // net change to the final draw since commit
	dirty             []int
	marked            []bool
}

// NewScene takes a snapshot. Unchanged arrays need not be submitted again.
func NewScene(p *gfx.FramePacket) *Scene {
	s := new(Scene)
	s.Replace(p)
	return s
}

// Replace reconciles a complete packet. For edits to a few objects, prefer
// SetInstance, which visits only the supplied object.
func (s *Scene) Replace(p *gfx.FramePacket) {
	s.replace(p, nil, false)
}

func (s *Scene) replace(p *gfx.FramePacket, edits []int, tracked bool) {
	q := &s.packet
	if !tracked {
		s.reconcileSplice(p.Instances)
	}
	n := min(len(q.Instances), len(p.Instances))
	if tracked {
		for _, i := range edits {
			s.SetInstance(i, p.Instances[i])
		}
	} else {
		// Arbitrary producers may edit any element. Compare small blocks
		// once so that a single change never triggers a second full scan.
		for lo := 0; lo < n; lo += 64 {
			end := min(lo+64, n)
			if !slices.Equal(q.Instances[lo:end], p.Instances[lo:end]) {
				for i := lo; i < end; i++ {
					s.SetInstance(i, p.Instances[i])
				}
			}
		}
	}
	if len(p.Instances) != len(q.Instances) {
		if n == 0 || s.full {
			q.Instances = append(q.Instances[:n], p.Instances[n:]...)
			s.rebuild()
		} else {
			for s.Len() > n {
				s.Remove(s.Len() - 1)
			}
			for _, in := range p.Instances[n:] {
				s.Add(in)
			}
		}
	}
	if syncArray(&q.GIProxies, p.GIProxies) {
		s.version++
	}
	if syncArray(&q.Lights, p.Lights) {
		s.version++
	}
	if syncArray(&q.Palettes, p.Palettes) {
		s.palettesChanged = true
		s.regroup = true
		s.version++
	}
	if len(q.Joints) != len(p.Joints) {
		q.Joints = append(q.Joints[:0], p.Joints...)
		s.palettesChanged = true
		s.regroup = true
		s.version++
	} else if !slices.Equal(q.Joints, p.Joints) {
		for i, v := range p.Joints {
			s.SetJoint(i, v)
		}
	}
	if len(q.Morphs) != len(p.Morphs) {
		q.Morphs = append(q.Morphs[:0], p.Morphs...)
		s.regroup = true
		s.version++
	} else if !slices.Equal(q.Morphs, p.Morphs) {
		for i, w := range p.Morphs {
			s.SetMorph(i, w)
		}
	}
	if syncArray(&q.Plays, p.Plays) {
		s.regroup = true
		s.version++
	}
	if len(q.Probes) != len(p.Probes) {
		q.Probes = append(q.Probes[:0], p.Probes...)
		s.version++
		s.probeBoxes = true
		s.probeRegions = nil
	} else {
		for i, v := range p.Probes {
			s.SetProbe(i, v)
		}
	}
	if syncArray(&q.GaussianSH, p.GaussianSH) {
		s.billboardsChanged = true
		s.version++
	}
	if len(q.Billboards) != len(p.Billboards) {
		q.Billboards = append(q.Billboards[:0], p.Billboards...)
		s.billboardsChanged = true
		s.version++
	} else {
		for i, b := range p.Billboards {
			s.SetBillboard(i, b)
		}
	}
	if syncArray(&q.GPUEmitters, p.GPUEmitters) {
		s.version++
	}
	if syncArray(&q.Looks, p.Looks) {
		s.billboardsChanged = true
		s.version++
	}
	if syncArray(&q.Decals, p.Decals) {
		s.version++
	}
	if syncArray(&q.Capsules, p.Capsules) {
		s.version++
	}
	if syncArray(&q.Portals, p.Portals) {
		s.version++
	}
	if syncArray(&q.Strikes, p.Strikes) {
		s.version++
	}
	if syncArray(&q.FogVolumes, p.FogVolumes) {
		s.version++
	}
	if syncArray(&q.Volumes, p.Volumes) {
		s.version++
	}
	if syncArray(&q.PostVolumes, p.PostVolumes) {
		s.version++
	}
	if syncArray(&q.HeatVolumes, p.HeatVolumes) {
		s.version++
	}
	if syncArray(&q.Liquids, p.Liquids) {
		s.version++
	}
	s.UpdateFrame(p)
}

func syncArray[T comparable](dst *[]T, src []T) bool {
	if slices.Equal(*dst, src) {
		return false
	}
	*dst = append((*dst)[:0], src...)
	return true
}

// UpdateFrame replaces only the views, time, sun, environment and fog.
// Packet Revision tracks the world for Settled, independently of scene edits.
func (s *Scene) UpdateFrame(p *gfx.FramePacket) {
	q := &s.packet
	q.Frame, q.Tick, q.Alpha, q.Elapsed, q.Revision = p.Frame, p.Tick, p.Alpha, p.Elapsed, p.Revision
	q.Sun, q.Moon, q.Environment, q.Fog = p.Sun, p.Moon, p.Environment, p.Fog
	q.PlaySeconds = p.PlaySeconds
	syncArray(&q.Views, p.Views)
}

// Instance returns a copy of a scene record.
func (s *Scene) Instance(i int) gfx.Instance { return s.packet.Instances[i] }

// Len returns the number of scene records.
func (s *Scene) Len() int { return len(s.packet.Instances) }

func (s *Scene) rebuild() { s.version++; s.full = true }

// Add appends a new object and returns its packet index.
func (s *Scene) Add(in gfx.Instance) int {
	i := s.Len()
	if !s.full && s.tail < 0 {
		s.startReorder()
	}
	s.packet.Instances = append(s.packet.Instances, in)
	if s.origin != nil {
		s.origin = append(s.origin, -1)
	}
	if s.full {
		s.rebuild()
	} else {
		s.version++
		s.tail++
		s.marked = append(s.marked, true)
		s.dirty = append(s.dirty, i)
	}
	return s.Len() - 1
}

// Remove deletes the record at i. Later indices shift down by one.
func (s *Scene) Remove(i int) {
	if !s.full && (i != s.Len()-1 || s.origin != nil || s.tail > 0 || s.marked[i]) {
		s.startReorder()
		s.packet.Instances = slices.Delete(s.packet.Instances, i, i+1)
		s.origin = slices.Delete(s.origin, i, i+1)
		s.marked = slices.Delete(s.marked, i, i+1)
		s.reindexDirty()
		return
	}
	s.packet.Instances = slices.Delete(s.packet.Instances, i, i+1)
	if s.full {
		s.rebuild()
		return
	}
	s.tail--
	s.marked = s.marked[:i]
	s.version++
}

// RemoveSwap fills the hole with the last object and returns its former
// index. Update any external index for the moved object. Unlike Remove,
// no intervening entries shift. Use only where ordering is unimportant.
func (s *Scene) RemoveSwap(i int) int {
	last := s.Len() - 1
	if i != last {
		s.SetInstance(i, s.Instance(last))
	}
	s.Remove(last)
	return last
}

// SetInstance records an edit. Changes to draw groups,
// winding or deformation inputs can move an entry between batches.
func (s *Scene) SetInstance(i int, in gfx.Instance) {
	old := s.packet.Instances[i]
	if old == in {
		return
	}
	s.packet.Instances[i] = in
	s.version++
	if s.full {
		return
	}
	// Picking and motion read the current IDs directly from the packet.
	if (old.MotionID == 0) != (in.MotionID == 0) {
		s.motionLayout = true
	}
	old.Entity, old.MotionID = in.Entity, in.MotionID
	old.Transform, old.Color = in.Transform, in.Color
	if old != in || [12]float32(in.Transform[:12]) == ([12]float32{}) {
		s.regroup = true
	}
	if !s.marked[i] {
		s.marked[i] = true
		s.dirty = append(s.dirty, i)
	}
}

func (s *Scene) commit() {
	s.probeBoxes = false
	s.probeRegions = s.probeRegions[:0]
	s.weights = s.weights[:0]
	s.joints = s.joints[:0]
	s.palettesChanged = false
	s.billboardsChanged = false
	s.regroup = false
	s.origin = nil
	s.motionLayout = false
	s.tail = 0
	if s.full {
		s.marked = slices.Grow(s.marked[:0], s.Len())[:s.Len()]
		clear(s.marked)
	} else {
		for _, i := range s.dirty {
			s.marked[i] = false
		}
	}
	s.base, s.full, s.dirty = s.version, false, s.dirty[:0]
}

// SceneStats accounts for CPU instance work on the last submitted scene.
type SceneStats struct {
	Prepared, Patched int
}

// SceneStats returns staging counts from the last scene call.
func (r *Renderer) SceneStats() SceneStats { return r.scenes.stats }

type sceneState struct {
	quadViews []sceneQuadView
	skin      sceneSkin
	blocks    []probeRegion
	shapes    sceneMorphs
	hint      instanceHint
	compared  int
	automatic Scene
	packets   *gfx.Packets
	published uint64
	source    *Scene
	applied   uint64
	slots     []uint32
	patchable bool
	ordered   bool
	stats     SceneStats
	layout    sceneLayout
}

func (r *Renderer) useScene(s *Scene) {
	state := &r.scenes
	if state.source != s {
		r.invalidateResident()
		state.source = s
		state.ordered = false
		state.patchable = false
	}
}

// RenderScene reuses unchanged records. A different renderer or missed
// generation causes a complete refresh before drawing.
func (r *Renderer) RenderScene(s *Scene) (bool, error) {
	return r.drawScene(s, &s.packet)
}

func (r *Renderer) drawScene(s *Scene, p *gfx.FramePacket) (bool, error) {
	r.useScene(s)
	state := &r.scenes
	state.stats = SceneStats{}
	if !state.patchable && state.ordered && (len(s.dirty) > 0 || len(s.joints) > 0 || len(s.weights) > 0) {
		s.regroup = true
	}
	if s.full || state.applied != s.base || (len(s.dirty) > 0 && !state.ordered) {
		r.invalidateResident()
	} else if state.applied != s.version {
		r.viewCache.valid = false
	}
	r.resident.world = p.Revision
	drew, err := r.renderIfChanged(p, 1)
	if err != nil {
		r.invalidateResident()
		return false, err
	}
	state.applied = s.version
	s.commit()
	return drew, nil
}

// The packet plugin owns two rotating buffers. A new publication can be
// identical even after a tick. Compare it once, before scheduling a draw.
func (r *Renderer) publishedScene(pk *gfx.Packets, p *gfx.FramePacket) *Scene {
	a := &r.scenes
	if a.packets != pk || a.published != pk.Published() {
		a.reconcile(pk, p)
	}
	return &a.automatic
}

// Store a reverse map from stable input index to packed slot. Joined
// depth draws share transforms and must be split on independent edits.
func (a *sceneState) index(r *Renderer) {
	a.ordered = false
	a.patchable = false
	a.blocks = a.blocks[:0]
	if a.source == nil {
		return
	}
	a.updateQuadViews(r, &a.source.packet)
	a.stats.Prepared = len(r.order) - int(r.resident.stats.Reused)
	if r.resident.revision == 0 || len(r.order) == 0 {
		return
	}
	a.slots = slices.Grow(a.slots[:0], len(r.order))[:len(r.order)]
	for slot, i := range r.order {
		a.slots[i] = uint32(slot)
	}
	a.ordered = true
	if r.cull.active {
		return
	}
	for _, b := range r.depthBatches {
		if b.extraParts != 0 {
			return
		}
	}
	a.skin.index(&a.source.packet)
	a.indexMorphs(&a.source.packet)
	a.indexProbes(r, &a.source.packet)
	a.patchable = true
}

func (a *sceneState) patchMeshes(r *Renderer, p *gfx.FramePacket) (bool, error) {
	if len(a.source.joints) > 0 {
		if ok, err := a.patchJoints(r, p); !ok || err != nil {
			return false, err
		}
	}
	if len(a.source.weights) > 0 {
		if ok, err := a.patchMorphs(r, p); !ok || err != nil {
			return false, err
		}
	}
	if a.source.probeBoxes {
		if err := a.patchProbes(r, p); err != nil {
			return false, err
		}
	}
	if len(a.source.dirty) == 0 && a.source.tail == 0 {
		return true, nil
	}
	if !a.patchable {
		return false, nil
	}
	edits := a.source.dirty
	for _, i := range edits {
		in := &p.Instances[i]
		m, ok := r.meshes.Get(meshHandle(in.Mesh))
		if !ok || m.dynamic && !m.streamed() && r.rt.streams[in.Mesh] == nil || len(m.levels) > 0 || i < len(r.mirror) && mirroredTransform(&in.Transform) != r.mirror[i] {
			return false, nil
		}
	}
	oldCount := len(r.order)
	if a.source.tail != 0 {
		a.blocks = a.blocks[:0]
		if ok, err := a.resizeTail(r, p); !ok || err != nil {
			return ok, err
		}
	}
	if len(edits) > len(r.order)/4 {
		// Walk the retained draw order once for dense edits. This keeps
		// writes ascending without sorting the changed records or rebuilding
		// the batches. Each marked index occurs exactly once in r.order.
		edits = edits[:0]
		for _, i := range r.order {
			if a.source.marked[i] {
				edits = append(edits, int(i))
			}
		}
		a.source.dirty = edits
	} else {
		slices.SortFunc(edits, func(i, j int) int { return cmp.Compare(a.slots[i], a.slots[j]) })
	}
	var instances, camera, casters instanceUploads
	for _, i := range edits {
		in := &p.Instances[i]
		slot := a.slots[i]
		off := int(slot) * instanceStride
		dst := (*[instanceStride]byte)(r.instData[off:])
		data := *dst
		putInstanceBase(&data, in)
		fresh := i >= oldCount
		if fresh {
			clear(data[80:])
			putU32(data[80:], r.table.slot(r, in.Material))
			putU32(data[88:], uint32(i)+1)
		}
		data[channelByte] = unshared(in.Channels)
		shape := r.morphs.shape(int32(i))
		poseChange := shape.state != 0 && len(a.source.weights) > 0 || in.Palette != 0 && len(a.source.joints) > 0
		if !fresh && data == *dst && !poseChange {
			continue
		}
		if fresh || poseChange || [64]byte(data[:64]) != [64]byte(dst[:64]) {
			if !fresh {
				r.rememberCaster(slot, in, dst, true)
			}
			if len(p.Probes) > 0 {
				pos := in.Transform.Col(3).Vec3()
				if int(slot)/probeChunk < len(a.blocks) {
					a.blocks[int(slot)/probeChunk].extend(pos)
				}
				putU32(data[80:], probeWord(probeFor(p, pos), in)|r.table.slot(r, in.Material))
			}
			m, _ := r.meshes.Get(meshHandle(in.Mesh))
			mat, _ := r.material(in.Material)
			x, y, z, scale := instanceBounds(&in.Transform, m.center)
			radius := m.radius + shape.grow
			if m.joints != 0 {
				joints, err := jointsOf(p, in, m)
				if err != nil || joints == nil {
					return false, err
				}
				radius, _ = r.animation.bounds(m, joints, radius, radius, 1)
			}
			sphere := mgl32.Vec4{x, y, z, radius*scale + mat.margin}
			r.spheres[i] = sphere
			if g := &r.gpuCasters; g.active > 0 {
				patchSphere(g, &casters, slot, sphere, fresh)
			}
			if g := &r.resident.stream; g.active > 0 {
				sphere[3] = cameraRadius(sphere[3], &in.Transform, m)
				patchSphere(g, &camera, slot, sphere, fresh)
			}
		}
		if fresh || *dst != data {
			*dst = data
			instances.add(off, off+instanceStride)
		}
	}
	if !r.shadowCache.deferPages {
		r.shadowCache.invalidateMoved()
	}
	if instances.count > 0 || camera.count > 0 {
		r.resident.visible = false
	}
	if err := instances.write(r.dev, r.instBuf, r.instData); err != nil {
		r.instValid = 0
		return false, fmt.Errorf("render: patch instances: %w", err)
	}
	if err := camera.write(r.dev, r.resident.stream.bounds, r.resident.stream.boundData); err != nil {
		r.resident.stream.active = 0
		return false, fmt.Errorf("render: patch camera bounds: %w", err)
	}
	if err := casters.write(r.dev, r.gpuCasters.bounds, r.gpuCasters.boundData); err != nil {
		r.gpuCasters.active = 0
		return false, fmt.Errorf("render: patch caster bounds: %w", err)
	}
	a.stats.Patched = len(edits)
	r.resident.stats.Reused -= uint32(len(edits))
	return true, nil
}

func patchSphere(g *gpuCasterStream, u *instanceUploads, slot uint32, sphere mgl32.Vec4, fresh bool) {
	off := int(slot) * 16
	if updateRecord16(g.boundData[off:], sphere[0], sphere[1], sphere[2], math.Float32bits(sphere[3])) || fresh {
		u.add(off, off+16)
	}
}
