package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
)

func TestSpotConeUniforms(t *testing.T) {
	for _, c := range []struct{ inner, outer, wantInner, wantOuter float32 }{
		{0, 0, math.Pi / 5, math.Pi / 4},
		{0, math.Pi / 4, 0, math.Pi / 4},
		{0, math.Pi / 2, 0, math.Pi / 2},
		{1.5, math.Pi / 2, 1.5, math.Pi / 2},
		{.6, .4, .32, .4},
	} {
		l := gfx.Light{Type: gfx.LightSpot, Direction: mgl32.Vec3{0, 0, -1}, Intensity: 4, Color: mgl32.Vec3{1, .5, 0}, Inner: c.inner, Outer: c.outer}
		inner, outer := photometry.SpotCone(&l)
		if math.Abs(float64(inner-c.wantInner)) > 1e-6 || outer != c.wantOuter {
			t.Fatalf("cone %+v became %g,%g", c, inner, outer)
		}
		var out gpuLight
		encodeLight(&out, &l, -1)
		co, inv := out.Cone[0], out.Cone[1]
		if co < 0 || math.Abs(float64(co)-math.Cos(float64(c.wantOuter))) > 1e-6 || math.Abs((math.Cos(float64(c.wantInner))-float64(co))*float64(inv)-1) > 1e-5 || out.PositionRange[3] != 20 {
			t.Fatalf("cone %+v uploaded %v with radius %v", c, out.Cone, out.PositionRange[3])
		}
	}
}

func TestWideSpotShadowCoverage(t *testing.T) {
	for _, direction := range []mgl32.Vec3{{.3, -1, .5}, {0, 1, 0}, {0, -1, 0}, {0, 0, -1}, {1, 1, 1}, {.14, .99, 0}, {}} {
		for _, angle := range []float32{45, 82, 83, 84, 89, 90} {
			l := gfx.Light{Type: gfx.LightSpot, Direction: direction, Range: 15, Outer: mgl32.DegToRad(angle)}
			var faces []mgl32.Mat4
			eachLightFace(&l, func(vp mgl32.Mat4, _ mgl32.Vec4) { faces = append(faces, vp) })
			want := 1
			if angle >= 83 {
				want = 5
			}
			if len(faces) != slotsOf(&l) || len(faces) != want {
				t.Fatal(angle, len(faces))
			}
			var light gpuLight
			encodeLight(&light, &l, 0)
			axis := light.DirectionType.Vec3()
			basis := mgl32.Vec3{0, 1, 0}
			if axis[1] > .99 || axis[1] < -.99 {
				basis = mgl32.Vec3{0, 0, 1}
			}
			right := axis.Cross(basis).Normalize()
			up := right.Cross(axis)
			// Exercise the rim, the axis, side seams and all four corners
			// where the front projection meets two side projections.
			for _, theta := range []float64{0, math.Pi / 4, math.Atan(math.Sqrt2), float64(l.Outer)} {
				if theta > float64(l.Outer) {
					continue
				}
				for i := range 144 {
					a := float64(i) * math.Pi / 72
					edge := right.Mul(float32(math.Cos(a))).Add(up.Mul(float32(math.Sin(a))))
					ray := axis.Mul(float32(math.Cos(theta))).Add(edge.Mul(float32(math.Sin(theta))))
					k := 0
					if light.Cone[0] < .125 {
						// local_shadow_face selects the largest local component.
						dots := [5]float32{right.Dot(ray), -right.Dot(ray), up.Dot(ray), -up.Dot(ray), axis.Dot(ray)}
						for j := range dots {
							if dots[j] > dots[k] {
								k = j
							}
						}
					}
					p := faces[k].Mul4x1(ray.Mul(4).Vec4(1))
					if !(p[2] > 0 && p[2] < p[3] && math.Abs(float64(p[0]/p[3])) < .95 && math.Abs(float64(p[1]/p[3])) < .95) {
						t.Fatal(direction, angle, theta, i, k, p)
					}
				}
			}
		}
	}
}
