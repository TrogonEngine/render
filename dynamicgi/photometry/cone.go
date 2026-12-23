package photometry

import (
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// SpotCone returns the inner and outer half-angles in radians. With no cone
// specified use the engine's 36° / 45° default. When Outer is set, a zero
// Inner starts the falloff at the axis, as in glTF punctual lights.
func SpotCone(l *gfx.Light) (inner, outer float32) {
	inner, outer = l.Inner, l.Outer
	if outer <= 0 {
		outer = math.Pi / 4
		if inner == 0 {
			inner = .8 * outer
		}
	}
	outer = min(outer, math.Pi/2)
	if inner < 0 || inner >= outer {
		inner = .8 * outer
	}
	return inner, outer
}

// SpotFalloff gives the cosine cutoff and reciprocal transition width for
// direct shading and indirect illumination. Clamp the float32 hemisphere's
// slightly negative cosine to zero.
func SpotFalloff(l *gfx.Light) (cutoff, invSpan float32) {
	inner, outer := SpotCone(l)
	cutoff = max(0, float32(math.Cos(float64(outer))))
	return cutoff, 1 / max(float32(math.Cos(float64(inner)))-cutoff, 1e-4)
}
