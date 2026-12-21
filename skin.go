package render

import (
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	skinStride  = meshVertexStride + 32
	jointStride = 64
	minJoints   = 8 * gfx.MaxPaletteJoints // the joint buffer's first size
)

// The rigid path keeps its original vertex bandwidth and bind groups.
func (r *Renderer) registerSkin(p gfx.ShaderProgram) error {
	p.VertexLayouts = meshLayouts(p.Name, skinLayout(p.Name), false)
	p.Name += ".skin"
	p.Features = append(slices.Clone(p.Features), "SKINNED")
	p.BindGroupLayouts = append(slices.Clone(p.BindGroupLayouts), r.lay.skin)
	return r.cache.registerBuiltin(&p)
}

func skinLayout(program string) []gfx.VertexBufferLayout {
	v := programLayout(program)
	if program == motionShader {
		// Skinning needs locations 10–12. Supply the old palette and model
		// as indices into the joint buffer instead of four model columns.
		v = meshVertexLayout()
		v[1].Stride = motionStride
		v[1].Attributes = append(v[1].Attributes, gfx.VertexAttribute{Location: 13, Offset: instanceStride, Format: gfx.VertexFloat32x2})
	}
	v[0].Stride = skinStride
	v[0].Attributes = append(v[0].Attributes,
		gfx.VertexAttribute{Location: 10, Offset: meshVertexStride, Format: gfx.VertexFloat32x4},
		gfx.VertexAttribute{Location: 11, Offset: meshVertexStride + 16, Format: gfx.VertexFloat32x4})
	v[1].Attributes = append(v[1].Attributes, gfx.VertexAttribute{Location: 12, Offset: 84, Format: gfx.VertexUint32})
	return v
}

func skinKey(k gfx.PipelineKey) gfx.PipelineKey {
	switch k.Shader {
	case LitShader:
		k.Features |= 1 << 3
		k.Shader = LitShader + ".skin"
	case shadowShader:
		k.Features |= 1
		k.Shader = shadowShader + ".skin"
	case shadowMask:
		k.Features |= 1
		k.Shader = shadowMask + ".skin"
	case pickShader, pickMaskShader, motionShader:
		k.Features |= 1
		k.Shader += ".skin"
	case depthShader:
		k.Features |= 1
		k.Shader = depthShader + ".skin"
	case depthMaskShader:
		k.Features |= 1
		k.Shader = depthMaskShader + ".skin"
	default:
		return k
	}
	return k
}

// key is the key that draws batch b of mesh m as k draws a rigid one.
func (m *mesh) key(k gfx.PipelineKey, b batch) gfx.PipelineKey {
	switch {
	case b.morphed:
		k = morphKey(k, m.joints != 0)
	case m.joints != 0:
		k = skinKey(k)
	}
	return m.layout(k)
}

// layout is k with the vertex layout of m's vertices.
func (m *mesh) layout(k gfx.PipelineKey) gfx.PipelineKey {
	if m.extra {
		k.VertexLayout = 1
	}
	return k
}

// skinVertices appends each vertex's influences to its stride bytes in v.
func skinVertices(v []byte, stride int, skin []gfx.Influence) ([]byte, uint32, error) {
	out := make([]byte, len(skin)*(stride+32))
	var count uint32
	for i, inf := range skin {
		b := out[i*(stride+32):]
		copy(b[:stride], v[i*stride:])
		var sum float32
		for j, w := range inf.Weights {
			if !(w >= 0 && w <= 1) || inf.Joints[j] >= gfx.MaxPaletteJoints {
				return nil, 0, fmt.Errorf("render: invalid skin influence at vertex %d", i)
			}
			sum += w
			count = max(count, uint32(inf.Joints[j])+1)
			putF32(b[stride+j*4:], float32(inf.Joints[j]))
		}
		if sum < .999 || sum > 1.001 {
			return nil, 0, fmt.Errorf("render: skin weights sum to %g at vertex %d", sum, i)
		}
		for j, w := range inf.Weights {
			putF32(b[stride+16+j*4:], w/sum)
		}
	}
	return out, count, nil
}

// uploadJoints takes the packet's palettes. Those past the limit are left
// out, with what is drawn with them; see jointsOf.
func (r *Renderer) uploadJoints(p *gfx.FramePacket) error {
	if len(p.Palettes) == 0 {
		return nil
	}
	for _, pal := range p.Palettes {
		if pal.Count == 0 || pal.Count > gfx.MaxPaletteJoints || uint64(pal.First)+uint64(pal.Count) > uint64(len(p.Joints)) {
			return fmt.Errorf("render: invalid palette of joints %d+%d of %d", pal.First, pal.Count, len(p.Joints))
		}
		if pal.First+pal.Count > gfx.MaxFrameJoints {
			r.stats.JointOverflows++
		}
	}
	joints := p.Joints[:min(len(p.Joints), gfx.MaxFrameJoints)]
	if r.animation.gpu {
		// The pose compute pass populates every matrix before the first draw.
		return nil
	}
	if err := r.ensureJointBuffer(uint32(len(joints))); err != nil {
		return err
	}
	s := &r.shared
	// A Mat4 is 16 column-major float32s, already in the GPU layout.
	data := uploadBytes(joints)
	if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
		r.jointScratch = slices.Grow(r.jointScratch[:0], len(data))[:len(data)]
		for i := range joints {
			putFloats(r.jointScratch[i*jointStride:], joints[i][:])
		}
		data = r.jointScratch
	}
	if handled, err := r.animation.gather(r, p, data); handled || err != nil {
		return err
	}
	return writeResidentRecords(r.dev, s.joints, &r.jointData, data, jointStride)
}

func (r *Renderer) ensureJointBuffer(n uint32) error {
	s := &r.shared
	if n > s.jointCap {
		capacity := uint32(minJoints)
		for capacity < n {
			capacity *= 2
		}
		b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "skin.joints", Size: uint64(capacity) * jointStride, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		bindings := skinBindings{Joints: b}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "skin", Layout: r.lay.skin, Entries: bindings.entries()})
		if err != nil {
			_ = r.dev.Release(b.Resource())
			return err
		}
		if s.joints != 0 {
			r.Defer(s.skinGroup.Resource())
			r.Defer(s.joints.Resource())
			r.morphs.gen++ // skinned meshes bind both buffers
		}
		s.joints, s.skinGroup, s.jointCap = b, g, capacity
		r.jointData = r.jointData[:0]
	}
	return nil
}

// jointsOf returns the matrices of an instance of a skinned mesh, or none
// when they did not fit.
func jointsOf(p *gfx.FramePacket, in *gfx.Instance, m *mesh) ([]mgl32.Mat4, error) {
	idx := in.Palette
	if idx == 0 || uint64(idx) > uint64(len(p.Palettes)) || p.Palettes[idx-1].Count < m.joints {
		return nil, fmt.Errorf("render: missing or short palette %d", idx)
	}
	pal := p.Palettes[idx-1]
	if pal.First+pal.Count > gfx.MaxFrameJoints {
		return nil, nil
	}
	return p.Joints[pal.First:][:m.joints], nil
}
