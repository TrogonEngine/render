package render

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// HangingVine grows trailing stems from a shared attachment at the origin.
// The longest stem drops one unit along -Y. Use a double-sided material.
// UV.x marks the midrib at 0.5. UV.y increases down the strand for wind.
func HangingVine(seed uint64, stems, leaves int) (*gfx.MeshData, error) {
	if stems < 1 || stems > 16 || leaves < 2 || leaves > 64 {
		return nil, fmt.Errorf("render: expected 1–16 stems and 2–64 leaves per stem")
	}
	type vec = mgl32.Vec3
	up := vec{0, 1, 0}
	radial := func(angle float32) vec {
		s, c := math.Sincos(float64(angle))
		return vec{float32(c), 0, float32(s)}
	}
	mesh := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Label: "trailing vine"}
	for i := range stems {
		r := rand.New(rand.NewPCG(seed, uint64(i)+1))
		phase := float32(i)*2.4 + r.Float32()
		out := radial(phase)
		across := out.Cross(up)
		length := 1 - (.4+.22*r.Float32())*float32(i)/float32(stems)
		reach := .06 + .13*r.Float32()
		n := max(2, int(float32(leaves)*length+.5))
		var prev uint32
		for j := 0; j <= n; j++ {
			t := float32(j) / float32(n)
			drop := length * t
			// A short outward arc from the fork turns into a vertical
			// strand. Both crossed ribbons taper towards the free end.
			arc := min(1, t*4)
			p := out.Mul(reach * arc * (2 - arc)).Add(across.Mul(.022 * float32(math.Sin(float64(14*drop))) * arc))
			p[1] = -drop
			k := uint32(len(mesh.Vertices) / 12)
			for axis, dir := range []vec{out, across} {
				width := dir.Mul(.003 - .0018*t)
				normal := up.Cross(dir)
				treeVertex(mesh, p.Sub(width), normal, dir, .48, drop)
				treeVertex(mesh, p.Add(width), normal, dir, .52, drop)
				if j != 0 {
					start := prev + 2*uint32(axis)
					treeQuad(mesh, start, k-prev)
				}
			}
			prev = k
			if j == 0 {
				continue
			}
			// Alternate the blades around the stem. The two shoulders
			// curl away from the vein and converge on a drooping tip.
			direction := radial(phase + float32(j)*2.4 + .6*r.Float32())
			side := direction.Cross(up)
			size := (.056 + .04*r.Float32()) * (1 - .39*t)
			width := size * (.24 + .14*r.Float32())
			sag := .46 + .61*r.Float32()
			base := k + 4
			vertex := func(u, v float32) {
				center := p.Add(direction.Mul(size * v)).Sub(up.Mul(size * sag * v * v))
				pos := center.Add(side.Mul(u * width)).Sub(up.Mul(.28 * width * u * u))
				normal := up.Add(direction.Mul(2 * v * sag)).Add(side.Mul(.67 * u)).Normalize()
				tangent := side.Sub(normal.Mul(side.Dot(normal))).Normalize()
				treeVertex(mesh, pos, normal, tangent, .5+.5*u, min(1, drop+size*v))
			}
			vertex(0, 0)
			for _, v := range []float32{.26, .64} {
				for u := -1; u <= 1; u++ {
					vertex(float32(u), v)
				}
			}
			vertex(0, 1)
			for a := base + 1; a <= base+2; a++ {
				mesh.Indices = append(mesh.Indices, base, a+1, a)
				treeQuad(mesh, a, 3)
				mesh.Indices = append(mesh.Indices, a+3, a+4, base+7)
			}
		}
	}
	return mesh, nil
}
