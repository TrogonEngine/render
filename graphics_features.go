package render

import (
	"errors"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/virtualtexture"
)

// GraphicsFeatures reports the requested settings. HardwareRayQueriesActive
// reports the actual traversal mode selected for the last frame.
func (r *Renderer) GraphicsFeatures() (hardwareRayQueries, geometryStreaming, virtualTextures bool) {
	return r.cfg.HardwareRayQueries, r.cfg.GeometryStreaming, r.cfg.VirtualTextures
}

// SetGraphicsFeatures changes the scene upload policy and traversal preference
// between frames. Low still skips rays, and explicit packet policy applies
// when no quality preset has been selected.
func (r *Renderer) SetGraphicsFeatures(hardwareRayQueries, geometryStreaming, virtualTextures bool) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return errors.New("render: change graphics settings between frames")
	}
	if hardwareRayQueries && r.cfg.DisableRayTracing {
		return errors.New("render: ray tracing was disabled at startup")
	}
	if virtualTextures {
		if err := r.RegisterVirtualTextures(); err != nil {
			return err
		}
	}
	r.cfg.HardwareRayQueries, r.cfg.GeometryStreaming, r.cfg.VirtualTextures = hardwareRayQueries, geometryStreaming, virtualTextures
	return nil
}

func (r *Renderer) presetRays() bool {
	return r.stats.Preset == "High" || r.stats.Preset == "Default" && r.cfg.HardwareRayQueries
}

// RegisterVirtualTextures installs the shared page-table material once.
func (r *Renderer) RegisterVirtualTextures() error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.virtualTexturesRegistered {
		return nil
	}
	if r.inFrame {
		return errors.New("render: register virtual textures between frames")
	}
	if err := virtualtexture.Register(r); err != nil {
		return err
	}
	r.virtualTexturesRegistered = true
	return nil
}
