package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func splatLinear(s float32) float32 {
	if s <= .04045 {
		return max(0, s) / 12.92
	}
	return float32(math.Pow((float64(s)+.055)/1.055, 2.4))
}

func completeSH(n int) bool { return n == 1 || n == 4 || n == 9 || n == 16 }

func validateSH(coeff []mgl32.Vec3) error {
	if !completeSH(len(coeff)) {
		return fmt.Errorf("incomplete spherical harmonics")
	}
	for _, v := range coeff {
		if !finite(v[0], v[1], v[2]) {
			return fmt.Errorf("non-finite spherical harmonics")
		}
	}
	return nil
}

// Real orthonormal spherical harmonics, ordered by l and then m=-l..l.
// The trained basis uses the direction from the eye to the Gaussian.
func splatBasis(d mgl32.Vec3, n int) [16]float32 {
	var ylm [16]float32
	ylm[0] = .2820947918
	if n == 1 || d.LenSqr() == 0 {
		return ylm
	}
	d = d.Normalize()
	x, y, z := d[0], d[1], d[2]
	const k = .4886025119
	ylm[1], ylm[2], ylm[3] = -k*y, k*z, -k*x
	if n == 4 {
		return ylm
	}
	xx, yy, zz := x*x, y*y, z*z
	ylm[4] = 1.092548431 * x * y
	ylm[5] = -1.092548431 * y * z
	ylm[6] = .3153915653 * (3*zz - 1)
	ylm[7] = -1.092548431 * x * z
	ylm[8] = .5462742153 * (xx - yy)
	if n == 9 {
		return ylm
	}
	ylm[9] = -.5900435899 * y * (3*xx - yy)
	ylm[10] = 2.890611443 * x * y * z
	ylm[11] = -.4570457995 * y * (5*zz - 1)
	ylm[12] = .3731763326 * z * (5*zz - 3)
	ylm[13] = -.4570457995 * x * (5*zz - 1)
	ylm[14] = 1.445305721 * z * (xx - yy)
	ylm[15] = -.5900435899 * x * (xx - 3*yy)
	return ylm
}

func gaussianColor(q *gfx.Billboard, pool []mgl32.Vec3, d mgl32.Vec3) mgl32.Vec3 {
	r := q.GaussianSH
	rgb := q.Color.Vec3()
	if !completeSH(int(r.Count)) || uint64(r.First)+uint64(r.Count) > uint64(len(pool)) {
		return rgb
	}
	basis := splatBasis(d, int(r.Count))
	sum := mgl32.Vec3{.5, .5, .5}
	for i, coeff := range pool[r.First:][:r.Count] {
		sum = sum.Add(coeff.Mul(basis[i]))
	}
	for i, v := range sum {
		rgb[i] *= splatLinear(v)
	}
	return rgb
}
