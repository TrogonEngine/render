package render

import (
	"fmt"
	"time"
)

const scaleCooldown = 30

// DynamicResolution trades scene resolution for frame time. The presentation
// size is unchanged. Call its methods on the render thread between frames.
type DynamicResolution struct {
	r                    *Renderer
	budget               time.Duration
	ceiling, applied     float32 // zero follows the active preset
	preset               string
	cost                 float64 // smoothed fraction of the frame budget
	slow, fast, cooldown int
}

// NewDynamicResolution starts at the renderer's current scale. An explicit
// scale limits the maximum quality. Automatic scale follows the preset.
// Use one controller per renderer and call [DynamicResolution.Update] after
// each measured frame. Construction does not change any render settings.
func NewDynamicResolution(r *Renderer, budget time.Duration) (*DynamicResolution, error) {
	if r == nil || budget <= 0 {
		return nil, fmt.Errorf("render: dynamic resolution needs a renderer and positive frame budget")
	}
	if err := r.optionAllowed("dynamic resolution"); err != nil {
		return nil, err
	}
	if err := r.scalable(); err != nil {
		return nil, err
	}
	d := &DynamicResolution{r: r, budget: budget}
	d.reset(r.scaleOption(), 0)
	return d, nil
}

func (r *Renderer) scaleOption() float32 {
	if r.autoScale {
		return 0
	}
	return r.cfg.ResolutionScale
}

func (d *DynamicResolution) reset(ceiling float32, cooldown int) {
	d.ceiling, d.applied, d.preset = ceiling, d.r.scaleOption(), d.r.Preset()
	d.cost, d.slow, d.fast, d.cooldown = 1, 0, 0, cooldown
}

func (d *DynamicResolution) maxScale() float32 {
	if d.ceiling == 0 {
		return d.r.presetScale()
	}
	return d.ceiling
}

// Scale reports the scene scale that will apply on the next frame.
func (d *DynamicResolution) Scale() float32 { return d.r.sceneScale() }

// Update accepts the rendering cost of one frame, excluding sleeps and
// presentation waits. It returns true when the effective scale changes.
// A different manual scale becomes the new ceiling.
func (d *DynamicResolution) Update(elapsed time.Duration) (bool, error) {
	if err := d.r.optionAllowed("dynamic resolution"); err != nil {
		return false, err
	}
	if elapsed <= 0 {
		return false, fmt.Errorf("render: frame duration must be positive")
	}
	if option := d.r.scaleOption(); option != d.applied {
		d.reset(option, 0)
	} else if d.preset != d.r.Preset() {
		d.reset(d.ceiling, 0)
		// A reduced scale may now match the new preset. Hand control back
		// so a later preset switch can raise it automatically.
		if d.Scale() >= d.maxScale() && d.applied != d.ceiling {
			return d.apply(d.maxScale())
		}
	}
	if d.cooldown > 0 {
		d.cooldown--
		return false, nil
	}
	// Cap stalls at twice the budget and smooth over several frames. A
	// single loading hitch should not force a resize.
	ratio := min(float64(elapsed)/float64(d.budget), 2)
	d.cost += (ratio - d.cost) / 8
	current := d.Scale()
	next := current + .25
	// Require headroom for the extra pixels before raising resolution.
	// For example, .5 to .75 can cost 2.25x as much fragment work.
	fraction := float64(current) / float64(next)
	switch {
	case current > .5 && d.cost > 1.1:
		d.fast = 0
		d.slow++
		if d.slow >= 8 {
			return d.apply(current - .25)
		}
	case next <= d.maxScale() && d.cost < .95*fraction*fraction:
		d.slow = 0
		d.fast++
		if d.fast >= 30 {
			return d.apply(next)
		}
	default:
		d.slow, d.fast = 0, 0
	}
	return false, nil
}

// Restore releases the temporary scale and clears the timing history. Stop
// calling Update to leave the renderer at its original resolution policy.
func (d *DynamicResolution) Restore() error {
	if err := d.r.optionAllowed("dynamic resolution"); err != nil {
		return err
	}
	if option := d.r.scaleOption(); option != d.applied {
		d.reset(option, 0)
		return nil
	}
	_, err := d.apply(d.maxScale())
	if err == nil {
		d.cooldown = 0
	}
	return err
}

func (d *DynamicResolution) apply(scale float32) (bool, error) {
	current := d.Scale()
	// Avoid discarding valid render targets when an upscale would exceed
	// compute limits at the current viewport sizes. The normal target planner
	// checks again on the next frame, including any new or resized views.
	if scale > current {
		for i := range d.r.views {
			v := &d.r.views[i]
			if v.nativeW == 0 || v.nativeH == 0 {
				continue
			}
			if err := d.r.checkViewLimitsAtScale(i, v.nativeW, v.nativeH, scale); err != nil {
				d.reset(d.ceiling, scaleCooldown)
				return false, err
			}
		}
	}
	option := scale
	if scale == d.maxScale() {
		option = d.ceiling
	}
	err := d.r.SetResolutionScale(option)
	// Ignore transient costs while targets are recreated. Also space out
	// retries if a newly registered pass prevents scaling.
	d.reset(d.ceiling, scaleCooldown)
	return err == nil && current != scale, err
}
