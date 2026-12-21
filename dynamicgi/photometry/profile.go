// Package photometry shares angular light curves and spot projections
// between surface, atmosphere, reflected and indirect illumination.
package photometry

import (
	_ "embed"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"math"
)

//go:embed profile.wgsl
var WGSL string

// Pack stores four 4-bit samples and the 4 by 4 aperture in one word.
func Pack(l *gfx.Light) uint32 {
	var word uint32
	for i, v := range l.Profile {
		if v > 0 {
			word |= uint32(min(v, 1)*15+.5) << (4 * i)
		}
	}
	if l.Type == gfx.LightSpot {
		word |= l.Pattern << 16
	}
	return word
}

// Gain matches the shader. Beam and axis point away from the light.
// Pass -1 for the cosine limit of an omnidirectional light.
func Gain(word uint32, beam, axis mgl32.Vec3, outer float32) float32 {
	if word == 0 {
		return 1
	}
	c := beam.Dot(axis)
	if word>>16 != 0 {
		if c <= 0 {
			return 0
		}
		up := mgl32.Vec3{0, 1, 0}
		if math.Abs(float64(axis[1])) > .99 {
			up = mgl32.Vec3{0, 0, 1}
		}
		right := axis.Cross(up).Normalize()
		scale := 2 * outer / (max(c, 1e-5) * float32(math.Sqrt(float64(max(1e-6, 1-outer*outer)))))
		col := uint32(min(3, max(0, 2+scale*beam.Dot(right))))
		row := uint32(min(3, max(0, 2-scale*beam.Dot(right.Cross(axis)))))
		if word&(1<<(16+4*row+col)) == 0 {
			return 0
		}
	}
	if word&65535 == 0 {
		return 1
	}
	t := min(3, max(0, 3*(1-c)/max(1e-5, 1-outer)))
	k := min(uint32(t), 2)
	a, b := float32((word>>(4*k))&15), float32((word>>(4*k+4))&15)
	return (a + (b-a)*(t-float32(k))) / 15
}
