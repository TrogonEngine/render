package render

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// A caller revision covers the bulk scene arrays. Keep the cheap, per-view
// inputs separately so that moving a camera can reuse the same instance data.
type residentViewKey struct {
	revision, world, reloads, irradiance, grain uint64
	sun                                         gfx.DirectionalLight
	fog                                         gfx.Fog
	environment                                 gfx.Environment
	gi                                          GIConfig
	passes                                      int
	hardware, geometry, virtual                 bool
}

type residentViewCache struct {
	valid  bool
	key    residentViewKey
	views  []gfx.View
	stable int
}

// Preserve the last rendered pixels for ReadView until the next submission.
func (r *Renderer) invalidateResident() {
	r.viewCache.valid = false
	r.resident.invalidate()
}

// InvalidateViewCache forces RenderIfChanged to rebuild the scene and redraw
// all views. Call between frames after changes outside the packet, such as
// editing a texture in place or changing a custom pass's inputs.
func (r *Renderer) InvalidateViewCache() {
	r.invalidate()
}

// RenderIfChanged submits a frame unless the renderer can reuse its offscreen
// outputs. The result reports whether a frame was submitted. A zero revision
// behaves like Render. Render itself always breaks view reuse.
//
// Use the same nonzero revision only while all scene slices other than Views,
// their resources and any custom pass inputs are unchanged. This includes
// changes due to interpolation or animation. Views, packet Revision, sun,
// fog and environment are compared separately. Frame numbers alone do not
// cause a redraw unless film grain is active.
//
// Window targets always follow Render. Pending captures, pipelines and GI
// keep drawing. Static temporal effects get a full sampling cycle before
// holding their output. Use Settled to check for GPU completion as usual.
func (r *Renderer) RenderIfChanged(p *gfx.FramePacket, revision uint64) (bool, error) {
	c := &r.viewCache
	var key residentViewKey
	stable := 0
	if revision != 0 && !r.closed && len(p.Views) != 0 {
		key = r.viewKey(p, revision)
		if c.valid && key == c.key && slices.Equal(c.views, p.Views) && r.reusableOutputs(p) {
			stable = c.stable
			if stable >= r.stableFrames(p) {
				// Picking and resource destruction can enqueue releases
				// between frames even if the image stays unchanged.
				if r.deletion.pending() != 0 {
					r.deletion.collect(r.dev.Completed(), r.release, r.releaseFailed)
					if err := r.boundDeferred(); err != nil {
						c.valid = false
						return false, err
					}
				}
				// Pooled packets can change address. Picking uses the last
				// packet's identity to validate its instance order.
				r.ctx.Packet = p
				r.ctx.View = &p.Views[len(p.Views)-1]
				r.resident.stats = GPUInstanceStats{ReusedViews: uint32(len(p.Views))}
				return false, nil
			}
		}
	}
	before := r.stats.Frames
	if err := r.renderPacket(p, revision); err != nil {
		return false, err
	}
	if r.stats.Frames == before {
		return false, nil
	}
	if key.revision != 0 && r.reusableOutputs(p) {
		// A background shader reload can commit during renderPacket.
		if key.reloads != r.stats.Shaders.Reloads {
			key.reloads = r.stats.Shaders.Reloads
			stable = 0
		}
		c.key = key
		c.views = append(c.views[:0], p.Views...)
		c.stable = stable + 1
		c.valid = true
	}
	return true, nil
}

func (r *Renderer) viewKey(p *gfx.FramePacket, revision uint64) residentViewKey {
	k := residentViewKey{
		revision: revision, world: p.Revision, reloads: r.stats.Shaders.Reloads,
		sun: p.Sun, fog: p.Fog, environment: p.Environment,
		gi: r.DynamicGI(), passes: r.passes.seq,
	}
	k.hardware, k.geometry, k.virtual = r.GraphicsFeatures()
	if v := p.Environment.Irradiance; v != nil {
		k.irradiance = v.Version
	}
	for i := range p.Views {
		if p.Views[i].Lens.Grain > 0 {
			k.grain = p.Frame
			break
		}
	}
	return k
}

func (r *Renderer) reusableOutputs(p *gfx.FramePacket) bool {
	// An in-flight submission is already sufficient. Waiting for GPU idle
	// here would repeatedly submit the same image while the queue is busy.
	if !r.drawn || r.lastIncomp || r.inFrame || len(r.views) < len(p.Views) ||
		r.cache.pendingCount() != 0 || r.pendingProbes() != 0 {
		return false
	}
	if remaining, active := r.GIProgress(); active && remaining != 0 {
		return false
	}
	for _, probe := range p.Probes {
		if probe.RefreshFrames != 0 {
			return false
		}
	}
	for i := range p.Views {
		v, t := &p.Views[i], &r.views[i]
		if v.Target != gfx.TargetOffscreen || v.Width == 0 || v.Height == 0 ||
			t.surface || t.out == 0 || t.nativeW != v.Width || t.nativeH != v.Height ||
			v.Lens.AutoExposure && p.Elapsed > 0 {
			return false
		}
	}
	return true
}

func (r *Renderer) stableFrames(p *gfx.FramePacket) int {
	// The first frame can use a centered sample or motion from a previous
	// camera. Give temporal reconstruction its eight subsequent samples.
	if r.temporal() {
		return 1 + len(temporalOffsets)
	}
	n := 1
	for i := range p.Views {
		if h := r.views[i].volume.filter; h != nil && h.pipe != 0 {
			return 1 + len(temporalOffsets)
		}
		if p.Views[i].Lens.MotionBlur > 0 {
			n = 2
		}
	}
	return n
}
