package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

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
