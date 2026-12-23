package render

import "fmt"

// ToneCurve selects how scene light is compressed for display.
type ToneCurve string

const (
	// ToneACES is a contrasty filmic curve applied to each channel alone.
	ToneACES ToneCurve = "aces"
	// ToneAgX has softer contrast and fades bright saturated colours
	// towards white instead of shifting their hue.
	ToneAgX ToneCurve = "agx"
)

func (c ToneCurve) validate() error {
	switch c {
	case ToneACES, ToneAgX:
		return nil
	}
	return fmt.Errorf("render: invalid tone curve %q (aces, agx)", string(c))
}

// ToneCurve returns the curve in use.
func (r *Renderer) ToneCurve() ToneCurve { return r.cfg.ToneCurve }

// SetToneCurve changes the curve of every view between frames. It compiles
// no pipelines.
func (r *Renderer) SetToneCurve(c ToneCurve) error {
	if err := r.optionAllowed("tone curve"); err != nil {
		return err
	}
	if err := c.validate(); err != nil {
		return err
	}
	if c != r.cfg.ToneCurve {
		r.cfg.ToneCurve = c
		r.invalidate()
	}
	return nil
}
