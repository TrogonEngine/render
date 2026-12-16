package render

import (
	"fmt"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

const skinStride = meshVertexStride + 32

// The rigid path keeps its original vertex bandwidth and bind groups.
func (r *Renderer) registerSkin(p gfx.ShaderProgram) error {
	p.VertexLayouts = [][]gfx.VertexBufferLayout{skinLayout(p.Name)}
	p.Name += ".skin"
	p.Features = append(slices.Clone(p.Features), "SKINNED")
	p.BindGroupLayouts = append(slices.Clone(p.BindGroupLayouts), r.lay.skin)
	return r.cache.register(&p)
}

func skinLayout(program string) []gfx.VertexBufferLayout {
	v := programLayout(program)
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
	case pickShader, pickMaskShader:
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
		return morphKey(k, m.joints != 0)
	case m.joints != 0:
		return skinKey(k)
	}
	return k
}

func skinVertices(v []byte, skin []gfx.Influence) ([]byte, uint32, error) {
	out := make([]byte, len(skin)*skinStride)
	var count uint32
	for i, inf := range skin {
		b := out[i*skinStride:]
		copy(b[:meshVertexStride], v[i*meshVertexStride:])
		var sum float32
		for j, w := range inf.Weights {
			if !(w >= 0 && w <= 1) || inf.Joints[j] >= gfx.MaxPaletteJoints {
				return nil, 0, fmt.Errorf("render: invalid skin influence at vertex %d", i)
			}
			sum += w
			count = max(count, uint32(inf.Joints[j])+1)
			putF32(b[meshVertexStride+j*4:], float32(inf.Joints[j]))
		}
		if sum < .999 || sum > 1.001 {
			return nil, 0, fmt.Errorf("render: skin weights sum to %g at vertex %d", sum, i)
		}
		for j, w := range inf.Weights {
			putF32(b[meshVertexStride+16+j*4:], w/sum)
		}
	}
	return out, count, nil
}

func (r *Renderer) uploadJoints(p []gfx.Palette) error {
	if len(p) == 0 {
		return nil
	}
	if len(p) > gfx.MaxPalettes {
		r.stats.JointOverflows += uint64(len(p) - gfx.MaxPalettes)
		p = p[:gfx.MaxPalettes]
	}
	const stride = gfx.MaxPaletteJoints * 64
	size := len(p) * stride
	r.jointData = slices.Grow(r.jointData[:0], size)[:size]
	for i := range p {
		if p[i].Count == 0 || p[i].Count > gfx.MaxPaletteJoints {
			return fmt.Errorf("render: invalid joint count %d", p[i].Count)
		}
		for j := range p[i].Count {
			putFloats(r.jointData[i*stride+int(j)*64:], p[i].Matrices[j][:])
		}
	}
	s := &r.shared
	if s.joints == 0 {
		b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "skin.joints", Size: gfx.MaxPalettes * stride, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		bindings := skinBindings{Joints: b}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "skin", Layout: r.lay.skin, Entries: bindings.entries()})
		if err != nil {
			_ = r.dev.Release(b.Resource())
			return err
		}
		s.joints, s.skinGroup = b, g
	}
	return r.dev.WriteBuffer(s.joints, 0, r.jointData)
}
