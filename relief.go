package render

import "math"

// RidgeField adds deterministic, multi-scale relief to a height field.
// Sample in absolute world coordinates so that adjacent tiles agree.
// Scale is the approximate spacing of the broad ridges in world units.
// Amplitude zero disables the field.
type RidgeField struct {
	Seed             uint64
	Scale, Amplitude float64
}

func (r RidgeField) noise(x, z float64) float64 {
	fx, fz := math.Floor(x), math.Floor(z)
	i, j := uint64(int64(fx)), uint64(int64(fz))
	sample := func(a, b uint64) float64 {
		h := r.Seed + a*0x9e3779b97f4a7c15 + b*0xd1b54a32d192ed03
		h = (h ^ (h >> 30)) * 0xbf58476d1ce4e5b9
		h = (h ^ (h >> 27)) * 0x94d049bb133111eb
		h ^= h >> 31
		return float64(h>>11)*(2.0/(1<<53)) - 1
	}
	u, v := x-fx, z-fz
	u, v = u*u*(3-2*u), v*v*(3-2*v)
	return (sample(i, j)*(1-u)+sample(i+1, j)*u)*(1-v) + (sample(i, j+1)*(1-u)+sample(i+1, j+1)*u)*v
}

// Height returns a vertical offset. Warping bends the ridgelines, while
// rotating successive bands avoids repeated axis-aligned crests.
func (r RidgeField) Height(x, z float64) float32 {
	if r.Amplitude == 0 || !(r.Scale > 0) {
		return 0
	}
	x, z = x/r.Scale, z/r.Scale
	x, z = x+.28*r.noise(x*1.8, z*1.8), z+.28*r.noise(z*1.8+9, x*1.8)
	envelope := .67 + .33*r.noise(x*.78+4, z*.78-3)
	h, w := 0.0, .61
	for range 5 {
		signal := 1 - math.Abs(r.noise(x, z))
		h += w * signal * signal
		x, z = 1.68*x-1.26*z+7, 1.26*x+1.68*z-4
		w *= .48
	}
	return float32(r.Amplitude * envelope * h)
}
