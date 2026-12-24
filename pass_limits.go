package render

import (
	"fmt"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// All passes share these resources, including captures and material
// previews. Reject impossible configurations before starting the compiler.
func (r *Renderer) checkSharedLimits() error {
	l := &r.limits
	for _, c := range [...]struct {
		pass, limit string
		need, have  uint64
	}{
		{"shadow atlas", "MaxTextureDimension2D", uint64(r.cfg.ShadowSize), l.MaxTextureDimension2D},
		{"shadow atlas", "MaxTextureArrayLayers", uint64(r.shadowLayers()), l.MaxTextureArrayLayers},
		{"environment", "MaxTextureDimension2D", uint64(max(r.cfg.ProbeSize, ibl.BRDFSize, ibl.IrradianceSize)), l.MaxTextureDimension2D},
		{"environment", "MaxTextureArrayLayers", 6 * (1 + MaxProbes), l.MaxTextureArrayLayers},
		{"frame", "MaxUniformBufferBindingSize", gpuFrameSize, l.MaxUniformBufferBindingSize},
		{"frame", "MaxBufferSize", gpuFrameSize, l.MaxBufferSize},
		{"shadow table", "MaxUniformBufferBindingSize", gpuShadowTableSize, l.MaxUniformBufferBindingSize},
		{"shadow table", "MaxBufferSize", gpuShadowTableSize, l.MaxBufferSize},
		{"view bucket", "MaxTextureDimension2D", uint64(r.cfg.TargetBucket), l.MaxTextureDimension2D},
	} {
		if c.need > c.have {
			return fmt.Errorf("render: %w: %s needs %s >= %d, device has %d", gfx.ErrUnsupported, c.pass, c.limit, c.need, c.have)
		}
	}
	return nil
}

// The culler and ray tracer are optional. Check their workgroups only
// when building the compute pipelines so raster-only devices still work.
func (r *Renderer) checkWorkgroup(pass string, x, y uint64) error {
	l := &r.limits
	if x > l.MaxComputeWorkgroupSizeX || y > l.MaxComputeWorkgroupSizeY || l.MaxComputeWorkgroupSizeZ < 1 || x*y > l.MaxComputeInvocationsPerWorkgroup {
		return fmt.Errorf("render: %w: %s workgroup %dx%dx1, device allows %dx%dx%d and %d invocations", gfx.ErrUnsupported, pass, x, y,
			l.MaxComputeWorkgroupSizeX, l.MaxComputeWorkgroupSizeY, l.MaxComputeWorkgroupSizeZ, l.MaxComputeInvocationsPerWorkgroup)
	}
	return nil
}

// Three resolve words plus two optional four-word reservoirs per cell. Check against
// both limits before allocating any replacement targets for this bucket.
func (r *Renderer) traceBytes(w, h uint32) uint64 {
	stride := uint64(12)
	if r.cfg.RayReservoirs {
		stride += 32
	}
	return ((uint64(w) + 1) / 2) * ((uint64(h) + 1) / 2) * stride
}

func (r *Renderer) checkViewLimits(i int, w, h uint32) error {
	return r.checkViewLimitsAtScale(i, w, h, r.sceneScale())
}

func (r *Renderer) checkViewLimitsAtScale(i int, w, h uint32, scale float32) error {
	l := &r.limits
	if uint64(max(w, h)) > l.MaxTextureDimension2D {
		return fmt.Errorf("render: %w: view %d %dx%d exceeds MaxTextureDimension2D %d", gfx.ErrUnsupported, i, w, h, l.MaxTextureDimension2D)
	}
	if !r.rt.on && !r.cull.active {
		return nil
	}
	w, h = internalSizeAtScale(w, h, scale)
	// The depth pyramid has 16 levels and indexes texels with u32.
	if r.cull.active {
		if max(w, h) > 1<<maxHzbLevels {
			return fmt.Errorf("render: %w: view %d occlusion pyramid for %dx%d exceeds %d levels", gfx.ErrUnsupported, i, w, h, maxHzbLevels)
		}
		if n, _ := pyramidSize(w, h); n > r.cullLimit() {
			return fmt.Errorf("render: %w: view %d occlusion pyramid needs %d bytes, storage capacity %d", gfx.ErrUnsupported, i, n, r.cullLimit())
		}
	}
	if r.rt.on {
		if uint64(w)*uint64(h) > math.MaxUint32 {
			return fmt.Errorf("render: %w: view %d ray tracing %dx%d exceeds 32-bit indexing", gfx.ErrUnsupported, i, w, h)
		}
		if n := r.traceBytes(w, h); n > min(l.MaxBufferSize, l.MaxStorageBufferBindingSize) {
			return fmt.Errorf("render: %w: view %d ray tracing needs %d bytes, MaxBufferSize %d, MaxStorageBufferBindingSize %d", gfx.ErrUnsupported, i, n, l.MaxBufferSize, l.MaxStorageBufferBindingSize)
		}
	}
	if groups := (uint64(max(w, h)) + 15) / 16; groups > l.MaxComputeWorkgroupsPerDimension {
		return fmt.Errorf("render: %w: view %d half-resolution compute needs %d groups, MaxComputeWorkgroupsPerDimension %d", gfx.ErrUnsupported, i, groups, l.MaxComputeWorkgroupsPerDimension)
	}
	return nil
}
