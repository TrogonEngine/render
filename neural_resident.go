package render

import (
	"bytes"
	"fmt"
	"image"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
)

const neuralShader = "trogon.neural"

type residentNeural struct {
	encoded  gfx.BufferID
	coverage gfx.TextureID
}

func (n residentNeural) free(r *Renderer) {
	r.Defer(n.encoded.Resource())
	r.Defer(n.coverage.Resource())
}

// Use a separate layout only for material colour passes. Depth, picking,
// shadows and motion use the standard material group, as do error draws.
func (r *Renderer) registerNeuralMaterial() error {
	if r.neural.sampleLayout != 0 {
		return nil
	}
	desc := layoutNeuralSample()
	// Leave all eight vertex storage slots available for skinned morphs.
	desc.Entries[0].Visibility = gfx.StageFragment
	desc.Entries = append(layoutMaterial().Entries, desc.Entries...)
	layout, err := r.dev.CreateBindGroupLayout(&desc)
	if err != nil {
		return err
	}
	const src = "#include \"neural_sample.wgsl\"\n#include \"lit.wgsl\""
	if err := r.registerShapeProgram(neuralShader, src, layout, append(litFeatures(), "NEURAL_BASE_COLOR")...); err != nil {
		r.Defer(layout.Resource())
		return err
	}
	r.neural.sampleLayout = layout
	return nil
}

type neuralTail struct {
	first          int
	prefix, blocks []byte
	proxyLevel     int
	width, height  uint32
	coverage       gfx.TextureDesc
}

// Ray hits and automatic GI sample conventional textures. Give them a
// proxy at most a quarter of the resident dimensions and at most 128²,
// the resolution of a ray tile. Non-opaque chains also need an R8 image
// at the retained resolution for the hardware-filtered coverage tests.
func (r *Renderer) chooseNeuralTail(d *neuraltexture.Decoder) (neuralTail, error) {
	w, h := d.Size()
	limit := min(r.limits.MaxTextureDimension2D, 128)
	free := r.StreamingHeadroom()
	lastAlpha := d.LastAlphaLevel()
	for first := range d.Levels() {
		prefix, blocks, err := d.PackedTail(first)
		if err != nil {
			return neuralTail{}, err
		}
		size := uint64(len(prefix) + len(blocks))
		if size > r.cullLimit() {
			continue
		}
		var coverage gfx.TextureDesc
		if first <= lastAlpha {
			aw, ah := gfx.MipSize(w, h, uint32(first))
			if uint64(max(aw, ah)) > r.limits.MaxTextureDimension2D {
				continue
			}
			coverage = gfx.TextureDesc{Width: aw, Height: ah, MipLevels: uint32(d.Levels() - first),
				Format: gfx.FormatR8Unorm, Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}
			size += coverage.Bytes()
		}
		i := first + 2
		pw, ph := gfx.MipSize(w, h, uint32(i))
		for uint64(max(pw, ph)) > limit && limit > 0 {
			i++
			pw, ph = gfx.MipSize(w, h, uint32(i))
		}
		if limit > 0 && size+uint64(pw)*uint64(ph)*4 <= free {
			return neuralTail{first, prefix, blocks, min(i, d.Levels()-1), pw, ph, coverage}, nil
		}
	}
	return neuralTail{}, fmt.Errorf("render: no resident neural mip fits the storage and texture budget: %w", gfx.ErrUnsupported)
}

// A partial source chain can end before the desired proxy level. In that
// case sample the centres of the footprints directly from the last level.
func (n neuralTail) proxy(d *neuraltexture.Decoder) (*gfx.TextureData, error) {
	w, h := d.Size()
	w, h = gfx.MipSize(w, h, uint32(n.proxyLevel))
	dst := image.NewNRGBA(image.Rect(0, 0, int(n.width), int(n.height)))
	err := d.SampleGrid(n.proxyLevel, dst,
		func(x int) int { return (2*x + 1) * int(w) / (2 * int(n.width)) },
		func(y int) int { return (2*y + 1) * int(h) / (2 * int(n.height)) })
	if err != nil {
		return nil, err
	}
	return &gfx.TextureData{Width: n.width, Height: n.height, Format: d.Format(), Mips: [][]byte{dst.Pix}}, nil
}

// Upload one channel per mip. Depth, motion, shadows and picking can then
// sample the exact same coverage as colour without running neural inference.
func (n neuralTail) uploadCoverage(r *Renderer, label string, d *neuraltexture.Decoder) (gfx.TextureID, []byte, error) {
	desc := n.coverage
	if desc.MipLevels == 0 {
		return 0, nil, nil
	}
	desc.Label = label + ".coverage"
	id, err := r.dev.CreateTexture(&desc)
	if err != nil {
		return 0, nil, err
	}
	var top []byte
	for i := range desc.MipLevels {
		plane, err := d.AlphaPlane(n.first + int(i))
		if err == nil {
			if i == 0 && !r.cfg.DisableRayTracing {
				top = plane
			}
			w, h := gfx.MipSize(desc.Width, desc.Height, i)
			if plane == nil {
				plane = bytes.Repeat([]byte{255}, int(w*h))
			}
			// The ray plane has word padding. Texture rows are tightly packed.
			err = r.dev.WriteTexture(id, i, 0, plane[:w*h])
		}
		if err != nil {
			r.Defer(id.Resource())
			return 0, nil, fmt.Errorf("render: neural coverage mip %d: %w", i, err)
		}
	}
	return id, top, nil
}

// UploadNeuralBaseColor keeps a neuraltexture.Compress payload compressed
// for on-demand, trilinear sampling in built-in PBR and unlit materials.
// Set MaterialTextures.BaseColor to the returned handle. Multiple materials
// may share it. Call between frames and DestroyTexture after the last user.
// Non-opaque chains also store R8 coverage. Ray tracing and GI use a small
// colour proxy. Use UploadNeuralTextureGPU for arbitrary texture slots.
func (r *Renderer) UploadNeuralBaseColor(label string, payload []byte) (gfx.TextureID, error) {
	if err := r.optionAllowed("resident neural textures"); err != nil {
		return 0, err
	}
	d, err := neuraltexture.Open(payload)
	if err != nil {
		return 0, err
	}
	// The lighting group already uses five storage buffers.
	if !r.dev.Caps().Backend.DesktopCompute() || r.limits.MaxStorageBuffersPerShaderStage < 6 || r.limits.MaxBindingsPerBindGroup < 8 {
		return 0, fmt.Errorf("render: neural sampling needs desktop fragment storage buffers: %w", gfx.ErrUnsupported)
	}
	tail, err := r.chooseNeuralTail(d)
	if err != nil {
		return 0, err
	}
	if err := r.registerNeuralMaterial(); err != nil {
		return 0, err
	}
	proxy, err := tail.proxy(d)
	if err != nil {
		return 0, err
	}
	buf, err := r.neuralBuffer(label, payload, tail.prefix, tail.blocks)
	if err != nil {
		return 0, err
	}
	coverage, alpha, err := tail.uploadCoverage(r, label, d)
	if err != nil {
		r.Defer(buf.Resource())
		return 0, err
	}
	texture := residentNeural{buf, coverage}
	proxy.Label = label + ".proxy"
	id, _, err := r.UploadTextureLevels(proxy, 1)
	if err != nil || id == 0 {
		texture.free(r)
		if err == nil {
			err = fmt.Errorf("render: neural proxy exceeds remaining budget: %w", gfx.ErrUnsupported)
		}
		return 0, err
	}
	if r.neural.resident == nil {
		r.neural.resident = make(map[gfx.TextureID]residentNeural)
	}
	r.neural.resident[id] = texture
	// Replace even a non-empty proxy mask when the retained top is opaque.
	r.setRayAlpha(id, tail.coverage.Width, tail.coverage.Height, alpha)
	r.stats.Memory.DroppedMips += uint64(tail.first) + uint64(d.OmittedMips())
	return id, nil
}
