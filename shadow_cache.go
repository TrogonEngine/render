package render

import (
	"bytes"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// ShadowCacheStats counts camera shadow maps in the latest frame. Probe
// captures use a temporary projection and are excluded from both counts.
type ShadowCacheStats struct {
	Rendered, Reused int
}

// ShadowCacheStats reports maps (or pages) redrawn and reused in the last frame.
func (r *Renderer) ShadowCacheStats() ShadowCacheStats { return r.shadowCache.stats }

type shadowLayer struct {
	vp    mgl32.Mat4
	reach mgl32.Vec4
	valid bool
}

// One record per physical map or page. The last view to write it
// owns it. Queue ordering lets a later frame read it without waiting.
type shadowCache struct {
	layers                [maxCascades + maxShadowPages]shadowLayer
	changed               []shadowBox
	batches               []batch
	joints                []byte // owned copy of matrices used by skinned casters
	stats                 ShadowCacheStats
	enabled, customShader bool
}

func (s *shadowCache) invalidate() {
	for i := range s.layers {
		s.layers[i].valid = false
	}
}

func (s *shadowCache) reloaded(name string) {
	// A replacement vertex program may depend on arbitrary frame data.
	if name == shadowShader || name == shadowMask || strings.HasPrefix(name, shadowShader+".") || strings.HasPrefix(name, shadowMask+".") {
		s.customShader = true
		s.invalidate()
	}
}

func (s *shadowCache) prepare(r *Renderer, p *gfx.FramePacket) {
	s.enabled = false
	if r.cfg.NoShadowCache || s.customShader || !r.hasShadowLights(p) {
		s.invalidate()
		return
	}
	// The instance upload comparison covers transform, tint and fade.
	// Batch identity also covers LOD changes and mesh/material replacement
	// even when none of the packed instance bytes changed.
	if !slices.Equal(s.batches, r.depthBatches) {
		s.invalidate()
		s.batches = append(s.batches[:0], r.depthBatches...)
	}
	changed := false
	for _, b := range r.depthBatches {
		mat, m, ok := r.batchObjects(b)
		if !ok {
			s.invalidate()
			return
		}
		if mat.noCast {
			continue
		}
		// These casters can move or change coverage independently of the
		// instance buffer. A texture can be rewritten via the device.
		if m.dynamic || mat.mask || mat.margin != 0 {
			s.invalidate()
			return
		}
		if m.joints != 0 && s.updateJoints(r, p, b, m.joints) {
			changed = true
		}
		if !changed && b.morphed && r.morphs.uploads.count > 0 && dirtyCasterWeights(r, b) {
			changed = true
		}
	}
	if changed {
		s.invalidate()
	} else {
		s.invalidateMoved()
	}
	s.enabled = true
}

// A palette number or offset can stay fixed while animation changes its
// matrices in place. Compare only ranges read by a caster. The snapshot
// uses the same offsets as the GPU, so shared palettes occupy one range
// and the total snapshot cannot exceed MaxFrameJoints matrices.
func (s *shadowCache) updateJoints(r *Renderer, p *gfx.FramePacket, b batch, n uint32) bool {
	current := uploadBytes(p.Joints[:min(len(p.Joints), gfx.MaxFrameJoints)])
	if len(s.joints) < len(current) {
		s.joints = slices.Grow(s.joints, len(current)-len(s.joints))[:len(current)]
	}
	changed := false
	last := -1
	for _, i := range r.order[b.first : b.first+b.count] {
		pal := p.Palettes[p.Instances[i].Palette-1]
		start := int(pal.First) * jointStride
		if start == last {
			continue
		}
		last = start
		end := start + int(n)*jointStride
		if !bytes.Equal(s.joints[start:end], current[start:end]) {
			copy(s.joints[start:end], current[start:end])
			changed = true
		}
	}
	return changed
}

// Morph packing already compares GPU records bitwise. A range can cover
// short clean gaps; redrawing those is harmless. Ignore uploads belonging
// only to meshes which don't cast shadows.
func dirtyCasterWeights(r *Renderer, b batch) bool {
	u := &r.morphs.uploads
	for _, i := range r.order[b.first : b.first+b.count] {
		state := r.morphs.state(i)
		start := int(state>>morphCountBits) * gpuMorphActiveSize
		end := start + int(state&((1<<morphCountBits)-1))*gpuMorphActiveSize
		for _, span := range u.spans[:u.count] {
			if start < span.end && span.start < end {
				return true
			}
		}
	}
	return false
}
