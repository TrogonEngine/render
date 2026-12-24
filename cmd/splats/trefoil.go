package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/render"
)

func curve(t float64) vec {
	return vec{float32(math.Sin(t) + 2*math.Sin(2*t)), float32(2*math.Cos(2*t) - math.Cos(t)), float32(-math.Sin(3 * t))}
}

func trefoil() []render.Gaussian {
	const steps, rings = 720, 64
	cloud := make([]render.Gaussian, steps*rings)
	lobes := make([][4]vec, len(cloud))
	light := vec{-.56, .8, .34}.Normalize()
	for i := range steps {
		t := 2 * math.Pi * float64(i) / steps
		center := curve(t)
		tangent := curve(t + .001).Sub(curve(t - .001)).Normalize()
		side := tangent.Cross(vec{0, 0, 1}).Normalize()
		up := side.Cross(tangent)
		for j := range rings {
			k := i*rings + j
			angle := 2*math.Pi*float64(j)/rings + 3*t
			normal := side.Mul(float32(math.Cos(angle))).Add(up.Mul(float32(math.Sin(angle))))
			stripe := j % 32
			tint := vec{.07, .54, .57}
			if stripe < 12 {
				tint = vec{.87, .41, .14}
			}
			if stripe == 12 || stripe == 31 {
				tint = vec{1, .77, .43}
			}
			if j%4 == 0 {
				tint = tint.Mul(.75)
			}
			shade := .4 + .62*max(0, normal.Dot(light))
			glint := vec{.23, .26, .29}.Mul(.6 + .4*shade)
			base := tint.Mul(shade).Add(glint)
			// Brighter grazing angles, encoded in the first SH band.
			lobes[k] = [4]vec{base.Sub(vec{.5, .5, .5}).Mul(3.544908), glint.Mul(-normal[1] * 2.046653), glint.Mul(normal[2] * 2.046653), glint.Mul(-normal[0] * 2.046653)}
			axes := mgl32.Mat4FromCols(tangent.Vec4(0), normal.Vec4(0), tangent.Cross(normal).Vec4(0), mgl32.Vec4{0, 0, 0, 1})
			cloud[k] = render.Gaussian{Position: center.Add(normal.Mul(.44)), Scale: vec{.041, .012, .024}, Rotation: mgl32.Mat4ToQuat(axes), Color: mgl32.Vec4{1, 1, 1, .96}, SH: lobes[k][:]}
		}
	}
	return cloud
}
