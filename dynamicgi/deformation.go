package dynamicgi

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// PositionStream references a storage buffer containing object-space
// float32 XYZ positions at byte zero of each vertex, before skinning or
// morphing. Use the same vertex order as MeshData and keep the buffer
// live through submission. Increase Revision whenever positions change.
type PositionStream struct {
	Buffer   gfx.BufferID
	Stride   uint32 // bytes per vertex
	Revision uint64
	// IgnoreTint lets procedural surfaces use the instance color for shader parameters.
	IgnoreTint bool
}

func (item *part) deforms() bool {
	return item.bend != (gfx.WindBend{}) || len(item.mesh.Skin) != 0 || len(item.mesh.Morphs) != 0 || item.stream.Buffer != 0
}

func checkMorphRange(p *gfx.FramePacket, item *part) error {
	r := item.Morphs
	if r.Count > 0 && uint64(r.First)+uint64(r.Count) > uint64(len(p.Morphs)) {
		return fmt.Errorf("invalid morph weights")
	}
	return nil
}

// Each run binds one position stream. Consecutive meshes using their
// immutable bind positions share a single dispatch.
type skinRun struct {
	stream        gfx.BufferID
	offset, count uint64
}

func (s *Scene) planStream(item *part, faces int) error {
	if faces == 0 {
		return nil
	}
	lim := s.gpu.dev.Caps().Limits
	runs := s.runScratch
	padding := 0
	if len(runs) == 0 || runs[len(runs)-1].stream != item.stream.Buffer {
		align := max(lim.MinStorageBufferOffsetAlignment, 1)
		end := uint64(len(s.skinScratch))
		pad := (align - end%align) % align
		if pad > math.MaxInt {
			return gfx.ErrUnsupported
		}
		padding = int(pad)
		runs = append(runs, skinRun{stream: item.stream.Buffer, offset: end + pad})
	}
	last := &runs[len(runs)-1]
	last.count += uint64(faces)
	if last.offset+last.count*skinStride > min(lim.MaxBufferSize, lim.MaxStorageBufferBindingSize, uint64(math.MaxInt)) {
		return fmt.Errorf("%w: dynamicgi position stream too large", gfx.ErrUnsupported)
	}
	s.runScratch = runs
	s.skinScratch = append(s.skinScratch, make([]byte, padding)...)
	return nil
}

type targetRange struct {
	first, count uint32
	active       bool
}

type morphTable struct {
	targets map[*gfx.MeshData][]targetRange
	data    []byte
}

// Retain one sparse delta table per mesh, even when many actors share it.
func (t *morphTable) build(items []part, lim gfx.Limits) error {
	for i := range items {
		m := items[i].mesh
		if len(m.Morphs) == 0 || t.targets[m] != nil {
			continue
		}
		if t.targets == nil {
			t.targets = make(map[*gfx.MeshData][]targetRange)
		}
		ranges := make([]targetRange, len(m.Morphs))
		t.targets[m] = ranges
		for j := range m.Morphs {
			target := &m.Morphs[j]
			if !hasDeltas(target) {
				continue
			}
			if len(target.Position) != 0 && len(target.Position) != len(target.Vertices) {
				return fmt.Errorf("dynamicgi: invalid morph deltas")
			}
			size := uint64(len(t.data)) + uint64(len(target.Position))*16
			if size > min(lim.MaxStorageBufferBindingSize, lim.MaxBufferSize, uint64(math.MaxInt)) || size/16 > math.MaxUint32 {
				return fmt.Errorf("%w: dynamicgi morph table too large", gfx.ErrUnsupported)
			}
			ranges[j] = targetRange{uint32(len(t.data) / 16), uint32(len(target.Position)), true}
			for k, d := range target.Position {
				v := target.Vertices[k]
				if uint64(v) >= uint64(len(m.Vertices)/m.Format.Floats()) || k > 0 && v <= target.Vertices[k-1] {
					return fmt.Errorf("dynamicgi: invalid morph vertex")
				}
				for _, x := range d {
					if !finite(x) {
						return fmt.Errorf("dynamicgi: non-finite morph delta")
					}
					t.data = binary.LittleEndian.AppendUint32(t.data, math.Float32bits(x))
				}
				t.data = binary.LittleEndian.AppendUint32(t.data, v)
			}
		}
	}
	return nil
}

// Each model owns a fixed active list so changing the number or strength
// of one actor's targets cannot invalidate another actor's descriptors.
const activeStride = 16 * gfx.MaxActiveMorphs

func (t *morphTable) active(dst []byte, item *part, weights []gfx.MorphWeight) []byte {
	start := len(dst)
	dst = append(dst, make([]byte, activeStride)...)
	if item.Morphs.Count == 0 || len(t.data) == 0 {
		return dst
	}
	targets := t.targets[item.mesh]
	var best [gfx.MaxActiveMorphs + 1]gfx.MorphWeight
	n := 0
	for _, w := range weights[item.Morphs.First:][:item.Morphs.Count] {
		if w.Weight == 0 || !finite(w.Weight) || uint64(w.Target) >= uint64(len(targets)) || !targets[w.Target].active {
			continue
		}
		k := n
		for k > 0 {
			last := best[k-1]
			a, b := max(last.Weight, -last.Weight), max(w.Weight, -w.Weight)
			if a > b || a == b && last.Target < w.Target {
				break
			}
			best[k] = last
			k--
		}
		best[k] = w
		n = min(n+1, gfx.MaxActiveMorphs)
	}
	for i, w := range best[:n] {
		at := dst[start+i*16:]
		r := targets[w.Target]
		binary.LittleEndian.PutUint32(at, r.first)
		binary.LittleEndian.PutUint32(at[4:], r.count)
		binary.LittleEndian.PutUint32(at[8:], math.Float32bits(w.Weight))
	}
	return dst
}

func windTip(m *gfx.MeshData, vertex int) float32 {
	if m.Format == gfx.MeshPosNormalUVTangent {
		return m.Vertices[vertex*gfx.MeshFullVertexFloats+7]
	}
	return 0
}
