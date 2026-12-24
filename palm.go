package render

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// PalmCrown generates one reusable pinnate crown with its
// pivot at the trunk tip. A unit of scale is roughly one frond's reach.
// UV.x runs across the midrib and leaflets. UV.y controls wind flutter.
// Use a DoubleSided material. Keep the same seed and frond count across levels to preserve the outline.
func PalmCrown(seed uint64, fronds, pairs int) (*gfx.MeshData, error) {
	return palmMesh(seed, fronds, pairs, false)
}

// PalmCrownCards follows PalmCrown's midribs with a pair of curved
// strips per frond. Supply a masked frond texture for this distant mesh.
func PalmCrownCards(seed uint64, fronds, segments int) (*gfx.MeshData, error) {
	return palmMesh(seed, fronds, segments, true)
}

func palmMesh(seed uint64, fronds, pairs int, cards bool) (*gfx.MeshData, error) {
	if fronds < 3 || fronds > 48 || pairs < 3 || pairs > 64 {
		return nil, fmt.Errorf("render: expected 3–48 fronds and 3–64 segments per frond")
	}
	type vec = mgl32.Vec3
	mesh := &gfx.MeshData{Label: "pinnate palm", Format: gfx.MeshPosNormalUVTangent}
	vertex := func(p, n, t vec, u, v float32) uint32 {
		k := uint32(len(mesh.Vertices) / 12)
		mesh.Vertices = append(mesh.Vertices, p[0], p[1], p[2], n[0], n[1], n[2], u, v, t[0], t[1], t[2], 1)
		return k
	}
	face := func(a, b, c uint32) {
		mesh.Indices = append(mesh.Indices, a, b, c)
	}
	up := vec{0, 1, 0}
	for i := range fronds {
		// Give each frond its own stream so coarser meshes follow the
		// exact same arches even when they omit most of the leaflets.
		r := rand.New(rand.NewPCG(seed, uint64(i)+1))
		age := float32(i) / float32(fronds-1)
		angle := float64(i)*2.39996323 + .34*r.Float64()
		radial := vec{float32(math.Cos(angle)), 0, float32(math.Sin(angle))}
		side := radial.Cross(up)
		reach := (.86 + .33*r.Float32()) * (1 - .42*age*age*age)
		rise := -.82 + 1.54*age + .18*(r.Float32()-.5)
		arch := .23 + .15*r.Float32()
		width := .145 + .082*r.Float32()
		sweep := .32 * (r.Float32() - .5)
		roll := .96 * (r.Float32() - .5)
		var prev uint32
		var root vec
		for j := 0; j <= pairs; j++ {
			t := float32(j) / float32(pairs)
			curve := 4 * t * (1 - t)
			center := radial.Mul(t * reach).Add(up.Mul(t*rise + curve*arch)).Add(side.Mul(t * t * sweep))
			along := radial.Mul(reach).Add(up.Mul(rise + 4*arch*(1-2*t))).Add(side.Mul(2 * t * sweep)).Normalize()
			lateral := side.Add(up.Mul(roll * t))
			normal := lateral.Cross(along).Normalize()
			across := along.Cross(normal)
			if cards {
				k := uint32(len(mesh.Vertices) / 12)
				for l := -1; l <= 1; l++ {
					u := float32(l)
					span := width * (1.12 - .24*t)
					p := center.Add(across.Mul(u * span)).Sub(up.Mul(.51 * span * u * u))
					n := normal.Add(across.Mul(u * .62)).Normalize()
					vertex(p, n, along.Cross(n).Normalize(), .5+.5*u, t)
				}
				if j > 0 {
					for l := uint32(0); l < 2; l++ {
						face(prev+l, prev+l+1, k+l)
						face(k+l, prev+l+1, k+l+1)
					}
				}
				prev = k
				continue
			}
			rib := across.Mul(.012 - .009*t)
			k := vertex(center.Sub(rib), normal, across, .48, t)
			vertex(center.Add(rib), normal, across, .52, t)
			if j > 0 {
				face(prev, prev+1, k)
				face(k, prev+1, k+1)
				mid := t - .5/float32(pairs)
				spread := width * (.13 + .87*float32(math.Sin(math.Pi*float64(mid)))) * (1.32 - .49*mid)
				spine := center.Sub(root)
				ridge := spine.Normalize()
				for s := range 2 {
					sign := float32(s*2 - 1)
					span := spread * (.83 + .29*r.Float32())
					droop := .5 + .56*r.Float32() + .23*(1-age)
					delta := across.Mul(sign * span).Add(ridge.Mul(span * (.37 + .61*mid))).Sub(up.Mul(span * droop))
					base := root.Add(center).Mul(.5)
					end := base.Add(delta)
					// Differentiate the arched blade at its midsection and tip.
					// Both sides face up, including the mirrored row of pinnae.
					lift := up.Mul(span * (.145 + .09*mid))
					n := delta.Sub(lift.Mul(.4)).Cross(ridge).Mul(sign).Normalize()
					tan := ridge.Cross(n)
					endN := delta.Sub(lift.Mul(4)).Cross(ridge).Mul(sign).Normalize()
					tip := vertex(end, endN, ridge.Cross(endN), float32(s), min(1, mid+.48*span))
					bow := base.Add(delta.Mul(.6)).Add(lift.Mul(.96))
					half := spine.Mul(.305 + .15*r.Float32())
					u := .5 + .27*sign
					bend := min(1, mid+.21*span)
					left := vertex(bow.Sub(half), n, tan, u, bend)
					right := vertex(bow.Add(half), n, tan, u, bend)
					a, b := prev+uint32(s), k+uint32(s)
					if s == 1 {
						a, b = b, a
						left, right = right, left
					}
					face(a, b, left)
					face(left, b, right)
					face(left, right, tip)
				}
			}
			prev, root = k, center
		}
	}
	return mesh, nil
}
