package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// Each binding contains the previous packet followed by this packet. Joint
// matrices are followed by the old model transforms of tracked skinned parts.
// Keep offsets in motionPose relative to a single packet so reordering the
// next packet's palettes, instances or morph weights cannot change history.
type motionStorage struct {
	data       []byte
	resident   []byte
	begin, end int
	prefix     int // bytes reserved for GPU-written previous and current joints
	buf        gfx.BufferID
	capacity   uint64
}

func (s *motionStorage) finish(ok bool) {
	if ok && s.end != 0 && s.prefix == 0 {
		s.data = s.data[:copy(s.data, s.data[s.begin:s.end])]
	} else {
		s.data = s.data[:0]
	}
	s.begin, s.end, s.prefix = 0, 0, 0
}

func (s *motionStorage) skin(p *gfx.FramePacket, gpu bool, dst []byte, palette uint32, prev motionPose, valid bool) error {
	if gpu {
		s.begin = len(p.Joints) * jointStride
		s.prefix = 2 * s.begin
		s.end = s.prefix
	} else if s.end == 0 {
		s.begin = len(s.data)
		joints := p.Joints[:min(len(p.Joints), gfx.MaxFrameJoints)]
		for i := range joints {
			at := len(s.data)
			s.data = append(s.data, make([]byte, jointStride)...)
			putFloats(s.data[at:], joints[i][:])
		}
		s.end = len(s.data)
	}
	palette += uint32(s.begin / jointStride)
	putU32(dst[84:], palette)
	if !valid {
		// Keep joint reads in range. The zero old model marks invalid history.
		prev.palette = palette
	}
	at := s.prefix + len(s.data)
	if at/jointStride >= 1<<24 { // exact integer range of the vec2 vertex input
		return fmt.Errorf("render: too many motion matrices")
	}
	putF32(dst[instanceStride:], float32(prev.palette))
	putF32(dst[instanceStride+4:], float32(at/jointStride))
	s.data = append(s.data, make([]byte, jointStride)...)
	putFloats(s.data[at-s.prefix:], prev.model[:])
	return nil
}

func (s *motionStorage) morph(weights, dst []byte, shape, previous uint32) error {
	if s.end == 0 {
		s.begin = len(s.data)
		s.data = append(s.data, weights...)
		s.end = len(s.data)
		if s.end/gpuMorphActiveSize > 1<<(32-morphCountBits) {
			return fmt.Errorf("render: too many motion weights")
		}
	}
	putU32(dst[80:], previous)
	if shape != 0 {
		putU32(dst[96:], shape+uint32(s.begin/gpuMorphActiveSize)<<morphCountBits)
	}
	return nil
}

func (s *motionStream) removeMesh(r *Renderer, id gfx.MeshID) {
	s.snapshots.remove(r, id)
	if g := s.shapes[id]; g != 0 {
		r.Defer(g.Resource())
		delete(s.shapes, id)
	}
}

func (s *motionStream) releaseGroups(r *Renderer) {
	r.Defer(s.skin.Resource())
	s.skin = 0
	for id := range s.shapes {
		s.removeMesh(r, id)
	}
}

func (s *motionStream) uploadStorage(r *Renderer, store *motionStorage, label string, stride int) error {
	if store.end == 0 {
		return nil
	}
	if n := uint64(store.prefix + len(store.data)); n > store.capacity {
		capacity := min(uint64(store.prefix+cap(store.data)), r.cullLimit())
		if n > capacity {
			return fmt.Errorf("render: %s exceeds storage buffer limit", label)
		}
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: capacity, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		s.releaseGroups(r)
		r.Defer(store.buf.Resource())
		store.buf, store.capacity = buf, capacity
		store.resident = store.resident[:0]
	}
	if store.prefix != 0 {
		// Only instance models originate on the CPU. Never overwrite the
		// computed joint ranges with stale packet placeholders.
		store.resident = store.resident[:0]
		if err := r.dev.WriteBuffer(store.buf, uint64(store.prefix), store.data); err != nil {
			return err
		}
		return r.animation.bindHistory(r, store.buf)
	}
	return writeResidentRecords(r.dev, store.buf, &store.resident, store.data, stride)
}

func (s *motionStream) uploadAnimation(r *Renderer) error {
	if err := s.uploadStorage(r, &s.joints, "motion.joints", jointStride); err != nil {
		return err
	}
	if err := s.uploadStorage(r, &s.weights, "motion.weights", gpuMorphActiveSize); err != nil {
		return err
	}
	skin := skinBindings{Joints: s.joints.buf}
	if s.joints.end != 0 && s.skin == 0 {
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "motion.skin", Layout: r.lay.skin, Entries: skin.entries()})
		if err != nil {
			return err
		}
		s.skin = g
	}
	if s.weights.end == 0 {
		return nil
	}
	if s.shapes == nil {
		s.shapes = make(map[gfx.MeshID]gfx.BindGroupID)
	}
	for _, batches := range [2][]batch{s.batches, s.blended} {
		for _, b := range batches {
			if !b.morphed || s.shapes[b.mesh] != 0 {
				continue
			}
			m, ok := r.meshes.Get(meshHandle(b.mesh))
			if !ok {
				continue
			}
			mb := morphBindings{MorphDeltas: m.morphs.deltas, MorphActive: s.weights.buf}
			desc := gfx.BindGroupDesc{Label: "motion.morph", Layout: r.lay.morph, Entries: mb.entries()}
			if m.joints != 0 {
				desc.Layout, desc.Entries = r.lay.skinMorph, append(skin.entries(), desc.Entries...)
			}
			g, err := r.dev.CreateBindGroup(&desc)
			if err != nil {
				return err
			}
			s.shapes[b.mesh] = g
		}
	}
	return nil
}
