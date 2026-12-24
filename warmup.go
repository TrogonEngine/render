package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// PrewarmSkinnedInstances builds skinning pipelines for the mesh layouts
// and materials paired in a scene. Call during loading, after uploading
// meshes. Rigid instances are skipped and no joint palettes are needed.
// Morph targets remain on demand.
func (r *Renderer) PrewarmSkinnedInstances(instances []gfx.Instance) error {
	if r.closed {
		return gfx.ErrClosed
	}
	var keys []gfx.PipelineKey
	seen := make(map[gfx.PipelineKey]bool)
	add := func(key gfx.PipelineKey) {
		for _, k := range [...]gfx.PipelineKey{key, mirrorKey(key)} {
			if !seen[k] {
				keys = append(keys, k)
				seen[k] = true
			}
		}
	}
	for _, in := range instances {
		m, ok := r.meshes.Get(meshHandle(in.Mesh))
		if !ok {
			return fmt.Errorf("%w: mesh %x", gfx.ErrInvalidHandle, in.Mesh)
		}
		if m.joints == 0 {
			continue
		}
		mat, ok := r.material(in.Material)
		if !ok {
			return fmt.Errorf("%w: material %x", gfx.ErrInvalidHandle, in.Material)
		}
		add(r.sceneKey(r.materialShape(m, mat.lit, batch{}), !mat.blend))
		add(r.materialShape(m, mat.capture, batch{}))
		for _, clip := range [...]bool{false, true} {
			add(r.meshKey(m, mat.depthKey(clip), batch{}))
			add(r.meshKey(m, mat.casterKey(clip), batch{}))
		}
		if r.temporal() {
			add(r.meshKey(m, motionKey(), batch{}))
		}
	}
	return r.cache.Prewarm(keys...)
}

// PrewarmFrame submits a representative offscreen frame and waits for its
// GPU work during loading. Some drivers defer compilation until first use.
// Prewarm the scene's materials first. Set Lens.Cut on the first live frame
// if its camera differs from the loading view.
func (r *Renderer) PrewarmFrame(p *gfx.FramePacket) error {
	if p == nil || len(p.Views) == 0 {
		return fmt.Errorf("render: prewarm needs an offscreen view")
	}
	for _, v := range p.Views {
		if v.Target != gfx.TargetOffscreen || v.Width == 0 || v.Height == 0 {
			return fmt.Errorf("render: prewarm needs nonempty offscreen views")
		}
	}
	if err := r.Render(p); err != nil {
		return err
	}
	if r.last != 0 {
		return r.dev.Wait(r.last)
	}
	return nil
}
