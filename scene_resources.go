package render

import (
	"encoding/binary"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// SetLight updates one light without resubmitting the packet.
func (s *Scene) SetLight(i int, light gfx.Light) {
	if s.packet.Lights[i] != light {
		s.packet.Lights[i] = light
		s.version++
	}
}

// SetDecal updates one projector. Its draw order may change.
func (s *Scene) SetDecal(i int, decal gfx.Decal) {
	if s.packet.Decals[i] != decal {
		s.packet.Decals[i] = decal
		s.version++
	}
}

// SetProbe updates the capture settings or influence box of one reflection probe.
func (s *Scene) SetProbe(i int, probe gfx.ProbePlacement) {
	old := s.packet.Probes[i]
	if old == probe {
		return
	}
	if old.BoxMin != probe.BoxMin || old.BoxMax != probe.BoxMax {
		if !s.probeBoxes || len(s.probeRegions) > 0 {
			s.probeRegions = append(s.probeRegions, probeRegion{old.BoxMin, old.BoxMax}, probeRegion{probe.BoxMin, probe.BoxMax})
		}
		s.probeBoxes = true
	}
	s.packet.Probes[i] = probe
	s.version++
}

// SetMorph changes a shared packet weight. Instances using its range
// receive the new shape, including nonadjacent submeshes.
func (s *Scene) SetMorph(i int, weight gfx.MorphWeight) {
	if s.packet.Morphs[i] == weight {
		return
	}
	s.packet.Morphs[i] = weight
	s.version++
	if !s.full {
		s.weights = append(s.weights, i)
	}
}

// Chunk bounds conservatively expand when an instance moves. Checking both
// old and new influence boxes covers objects entering or leaving a probe.
const probeChunk = 128

type probeRegion struct{ lo, hi mgl32.Vec3 }

func (b *probeRegion) extend(v mgl32.Vec3) {
	for i := range 3 {
		b.lo[i] = min(b.lo[i], v[i])
		b.hi[i] = max(b.hi[i], v[i])
	}
}
func (b probeRegion) affected(regions []probeRegion) bool {
	for _, v := range regions {
		if b.lo[0] > v.hi[0] || b.lo[1] > v.hi[1] || b.lo[2] > v.hi[2] || b.hi[0] < v.lo[0] || b.hi[1] < v.lo[1] || b.hi[2] < v.lo[2] {
			continue
		}
		return true
	}
	return len(regions) == 0 // probe count changed
}
func (a *sceneState) indexProbes(r *Renderer, p *gfx.FramePacket) {
	if len(p.Probes) == 0 {
		return
	}
	for j, i := range r.order {
		pos := p.Instances[i].Transform.Col(3).Vec3()
		if j%probeChunk == 0 {
			a.blocks = append(a.blocks, probeRegion{pos, pos})
		} else {
			a.blocks[j/probeChunk].extend(pos)
		}
	}
}

// Re-evaluate membership in packed order only when probe boxes move.
// Changes to the captures themselves don't affect instance records.
func (a *sceneState) patchProbes(r *Renderer, p *gfx.FramePacket) error {
	var u instanceUploads
	for start := 0; start < len(r.order); start += probeChunk {
		if k := start / probeChunk; k < len(a.blocks) && !a.blocks[k].affected(a.source.probeRegions) {
			continue
		}
		for j := start; j < min(start+probeChunk, len(r.order)); j++ {
			i := r.order[j]
			if int(i) >= len(p.Instances) {
				continue
			} // shortened tail
			off := j*instanceStride + 80
			dst := r.instData[off:]
			probe := probeWord(probeFor(p, p.Instances[i].Transform.Col(3).Vec3()), &p.Instances[i]) | r.table.slot(r, p.Instances[i].Material)
			if binary.LittleEndian.Uint32(dst) != probe {
				putU32(dst, probe)
				u.split(off, off+4)
			}
		}
	}
	if u.count > 0 {
		r.resident.visible = false
	}
	return u.write(r.dev, r.instBuf, r.instData)
}

// Reverse weight membership is bounded even for packets where many
// different ranges overlap. A dense overlap falls back to ordinary packing.
type sceneMorphs struct {
	heads   []int
	links   []weightLink
	scratch morphs
}
type weightLink struct{ instance, next int }

func (a *sceneState) indexMorphs(p *gfx.FramePacket) {
	x := &a.shapes
	x.heads = slices.Grow(x.heads[:0], len(p.Morphs))[:len(p.Morphs)]
	clear(x.heads)
	x.links = x.links[:0]
	if len(x.heads) == 0 {
		return
	}
	for i := range p.Instances {
		v := p.Instances[i].Morphs
		if uint64(v.First)+uint64(v.Count) > uint64(len(x.heads)) || uint64(len(x.links))+uint64(v.Count) > 4*uint64(len(x.heads)+len(p.Instances)) {
			x.heads = x.heads[:0]
			return
		}
		for j := range v.Count {
			k := int(v.First + j)
			x.links = append(x.links, weightLink{i, x.heads[k]})
			x.heads[k] = len(x.links)
		}
	}
}

// Verify the active set can stay in place before changing any resident
// bytes. A count change shifts all following shapes and requires packing.
func (a *sceneState) patchMorphs(r *Renderer, p *gfx.FramePacket) (bool, error) {
	const countMask = (1 << morphCountBits) - 1
	s, x, m := a.source, &a.shapes, &r.morphs
	if len(x.heads) != len(p.Morphs) || !a.patchable || s.tail != 0 || r.stats.Morphs.Overflow != 0 {
		return false, nil
	}
	for _, k := range s.weights {
		for n := x.heads[k]; n != 0; n = x.links[n-1].next {
			i := x.links[n-1].instance
			if !s.marked[i] {
				s.dirty = append(s.dirty, i)
				s.marked[i] = true
			}
		}
	}
	slices.Sort(s.dirty)
	saved := r.stats.Morphs
	defer func() { r.stats.Morphs = saved }()
	tmp := &x.scratch
	tmp.reset()
	last := uint32(0)
	for _, i := range s.dirty {
		in := &p.Instances[i]
		if in.Morphs.Count == 0 {
			continue
		}
		mesh, ok := r.meshes.Get(meshHandle(in.Mesh))
		if !ok || mesh.morphs == nil || len(mesh.levels) > 0 || len(m.states) <= i || m.states[i] == 0 {
			return false, nil
		}
		id := m.states[i]
		if id == last {
			continue
		}
		last = id
		v := in.Morphs
		shape := r.packWeightSet(tmp, p.Morphs[v.First:][:v.Count], mesh.morphs.targets)
		old := m.active[id-1]
		if shape.state&countMask != old.state&countMask || r.stats.Morphs.Overflow != 0 {
			return false, nil
		}
		shape.state = old.state
		tmp.active = append(tmp.active, shape)
		tmp.states = append(tmp.states, id)
	}
	at := 0
	for j, shape := range tmp.active {
		off := int(shape.state>>morphCountBits) * gpuMorphActiveSize
		n := int(shape.state&countMask) * gpuMorphActiveSize
		copy(m.data[off:off+n], tmp.data[at:at+n])
		at += n
		m.active[tmp.states[j]-1] = shape
		m.uploads.add(off, off+n)
	}
	if err := m.uploads.write(r.dev, m.buf, m.data); err != nil {
		m.valid = 0
		return false, err
	}
	return true, nil
}
