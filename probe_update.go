package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi"
)

// UpdateSceneGI traces up to budget mesh probes into the lit passes' own
// storage buffer and binds the volume to p. Call on the render thread
// directly before Render, with all scene instances and lights in p.
// The return value counts remaining probes if the scene stays fixed.
// Use dynamicgi.Scene.Update for CPU snapshots or a non-compute backend.
// Close scene before closing the renderer.
func (r *Renderer) UpdateSceneGI(p *gfx.FramePacket, scene *dynamicgi.Scene, src dynamicgi.Sources, budget int) (int, error) {
	if r.closed {
		return 0, gfx.ErrClosed
	}
	if r.inFrame || p == nil || scene == nil || budget < 1 {
		return 0, fmt.Errorf("render: UpdateSceneGI requires a packet, scene and positive budget outside a frame")
	}
	if r.low() || r.dev.Caps().Backend == gfx.BackendNull || r.dev.Caps().Backend == gfx.BackendSoftware {
		return 0, fmt.Errorf("render: GPU probe updates unavailable on this backend or preset: %w", gfx.ErrUnsupported)
	}
	vol := scene.Volume()
	reset := r.gi.vol != vol || r.gi.version != vol.Version
	prev := p.Environment.Irradiance
	p.Environment.Irradiance = vol
	if err := r.prepareIrradiance(p); err != nil {
		p.Environment.Irradiance = prev
		return 0, err
	}
	compute := scene.Compute
	if scene == r.autoGI.scene {
		compute = scene.ComputeFiltered
		if a := r.adaptive; a != nil && a.measure {
			src.Submit = func(cmd *gfx.CommandList) (gfx.SubmissionIndex, error) { return a.submitProbes(r, cmd) }
		}
	}
	left, idx, err := compute(r.dev, r.gi.buf, p, src, budget, reset)
	if err != nil {
		p.Environment.Irradiance = prev
		return left, err
	}
	if idx != 0 {
		// The following render runs on the same queue. Cover a deferred
		// buffer replacement or Close even if that render is skipped.
		r.last = idx
	}
	return left, nil
}
