package render

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// BroadleafModel uses the same ground pivot for both meshes. LeafLight is
// the estimated visibility of the sky at each leaf vertex, in [0,1].
// Apply it to vertex colours when the material supports them.
type BroadleafModel struct {
	// BranchTips holds the twig junctions for attaching flowers or vines.
	BranchTips   []mgl32.Vec3
	Wood, Leaves gfx.MeshData
	LeafLight    []float32
}

// BroadleafTree builds a roughly unit-height tree. Spread is the radius of
// the crown relative to tree height. Use the same arguments and switch
// detailed off to simplify the same tree. Use a double-sided masked branch
// texture on Leaves, with the stem at (0.5,0) and the tip at (0.5,1).
func BroadleafTree(seed uint64, boughs int, spread float32, detailed bool) (*BroadleafModel, error) {
	if boughs < 4 || boughs > 16 || !(spread >= .16 && spread <= .55) {
		return nil, fmt.Errorf("render: expected 4–16 boughs and spread in [0.16,0.55]")
	}
	tree := &BroadleafModel{}
	tree.Wood.Label, tree.Leaves.Label = "broadleaf branches", "broadleaf foliage"
	tree.Wood.Format, tree.Leaves.Format = gfx.MeshPosNormalUVTangent, gfx.MeshPosNormalUVTangent
	r := rand.New(rand.NewPCG(seed, 0x9de145))
	draw := func(lo, hi float32) float32 { return lo + (hi-lo)*r.Float32() }
	up := mgl32.Vec3{0, 1, 0}
	radial := func(angle, length float32) mgl32.Vec3 {
		s, c := math.Sincos(float64(angle))
		return mgl32.Vec3{float32(c) * length, 0, float32(s) * length}
	}
	// Keep every random choice that affects the skeleton independent
	// of tessellation and the number of leaf sprays.
	lean := radial(draw(0, 6.28), draw(.028, .105))
	bow := radial(draw(0, 6.28), draw(.026, .068))
	fork := draw(.28, .51)
	stem := []treeRing{{up.Mul(-.09), .061}, {mgl32.Vec3{}, .047}, {bow.Mul(.45).Add(up.Mul(.14)), .027}}
	for i := range boughs {
		t := float32(i) / float32(boughs-1)
		h := fork + (.89-fork)*t
		stem = append(stem, treeRing{up.Mul(h).Add(bow.Mul(1 - t)).Add(lean.Mul(t)), .021 - .016*t})
	}
	if detailed {
		tree.woodPath(12, stem...)
		for i := range 6 {
			a := float32(i)*2.4 + draw(-.25, .25)
			tree.woodPath(5, treeRing{stem[2].p, .016}, treeRing{radial(a, .053).Add(up.Mul(.055)), .022},
				treeRing{radial(a+.17, draw(.082, .13)).Sub(up.Mul(.006)), .016},
				treeRing{radial(a-.06, draw(.15, .2)).Sub(up.Mul(.047)), .004})
		}
	} else {
		tree.woodPath(5, stem[0], stem[2], stem[3], stem[len(stem)-1])
	}
	// Separate streams let the root detail change without moving a branch.
	r = rand.New(rand.NewPCG(seed, 0x320ab))
	var tips []leafTip
	for i := range boughs {
		t := float32(i) / float32(boughs-1)
		start := stem[i+3].p
		a := float32(i)*2.39996 + draw(-.38, .38)
		reach := spread * draw(.52, .83) * (1 - .83*t*t*t)
		end := lean.Mul(.75).Add(radial(a, reach)).Add(up.Mul(.61 + .39*t + draw(-.055, .05)))
		knee := start.Add(end.Sub(start).Mul(.42)).Add(radial(a+1.57, draw(-.054, .054))).Sub(up.Mul(draw(.01, .064)))
		elbow := knee.Add(end.Sub(knee).Mul(.57)).Add(radial(a-.48, .026))
		if detailed {
			// Pull the two rings around the knee towards its neighbours
			// to round the bend without changing the terminal attachment.
			thickness := .011 - .006*t
			tree.woodPath(6, treeRing{start, .014 - .008*t},
				treeRing{knee.Add(start.Sub(knee).Mul(.25)), thickness + .001},
				treeRing{knee, thickness},
				treeRing{knee.Add(elbow.Sub(knee).Mul(.33)), thickness * .9},
				treeRing{elbow, .005}, treeRing{end, .0018})
		} else {
			tree.woodPath(3, treeRing{start, .013 - .007*t}, treeRing{knee, .009 - .005*t}, treeRing{end, .003})
		}
		tips = append(tips, leafTip{end, a, spread * draw(.34, .49)})
		for j := range 3 {
			origin := elbow
			if j == 0 {
				origin = knee
			}
			side := a + draw(.63, 1.76)
			if j == 1 {
				side = 2*a - side
			}
			tip := origin.Add(radial(side, spread*draw(.25, .47)))
			tip[1] = end[1] + draw(-.118, .043)
			if j == 0 {
				tip[1] -= .065
			}
			bend := origin.Add(tip.Sub(origin).Mul(.51)).Add(radial(side+.67, .029)).Sub(up.Mul(.017))
			if detailed {
				tree.woodPath(4, treeRing{origin, .0055}, treeRing{bend, .0034}, treeRing{tip, .0012})
			} else {
				// Retain a connection for every terminal cluster even in
				// profile, where the leaves no longer hide the fork.
				if j != 0 {
					origin = knee.Add(end.Sub(knee).Mul(.57))
				}
				tree.woodPath(3, treeRing{origin, .0055}, treeRing{tip, .0015})
			}
			tips = append(tips, leafTip{tip, side, spread * draw(.27, .43)})
		}
	}
	for i, tip := range tips {
		tree.BranchTips = append(tree.BranchTips, tip.p)
		tree.sprays(tip, tips, seed, uint64(i), detailed)
	}
	return tree, nil
}

type treeRing struct {
	p      mgl32.Vec3
	radius float32
}
type leafTip struct {
	p           mgl32.Vec3
	angle, size float32
}

func treeVertex(m *gfx.MeshData, p, n, t mgl32.Vec3, u, v float32) {
	m.Vertices = append(m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2], u, v, t[0], t[1], t[2], 1)
}

func treeQuad(m *gfx.MeshData, i, row uint32) {
	m.Indices = append(m.Indices, i, i+1, i+row, i+row, i+1, i+row+1)
}

// Transport the ring frame along a limb so bends don't flip the bark seam.
func (tree *BroadleafModel) woodPath(sides int, path ...treeRing) {
	m := &tree.Wood
	u := mgl32.Vec3{1, 0, 0}
	var length float32
	for j, part := range path {
		if j > 0 {
			length += part.p.Sub(path[j-1].p).Len()
		}
		axis := path[min(j+1, len(path)-1)].p.Sub(path[max(0, j-1)].p).Normalize()
		if math.Abs(float64(u.Dot(axis))) > .99 {
			u = mgl32.Vec3{0, 1, 0}
			if math.Abs(float64(axis[1])) > .9 {
				u = mgl32.Vec3{1, 0, 0}
			}
		}
		v := axis.Cross(u).Normalize()
		u = v.Cross(axis)
		base := uint32(len(m.Vertices) / 12)
		for k := 0; k <= sides; k++ {
			t := float32(k) / float32(sides)
			s, c := math.Sincos(float64(t) * 2 * math.Pi)
			n := u.Mul(float32(c)).Add(v.Mul(float32(s)))
			treeVertex(m, part.p.Add(n.Mul(part.radius)), n, axis.Cross(n), t, length)
			if j > 0 && k < sides {
				treeQuad(m, base+uint32(k)-uint32(sides+1), uint32(sides+1))
			}
		}
	}
}

// Approximate sky occlusion from the projected area of nearby leaf
// clusters. Evaluate it when creating the shared mesh, never per instance.
func leafSky(p mgl32.Vec3, tips []leafTip) float32 {
	var cover float32
	for _, tip := range tips {
		d := tip.p.Sub(p)
		if d[1] <= 0 {
			continue
		}
		r2 := tip.size * tip.size
		cover += min(1, d[1]/tip.size) * r2 / (d.LenSqr() + r2)
	}
	return .26 + .74/(1+.58*cover)
}

func (tree *BroadleafModel) sprays(tip leafTip, tips []leafTip, seed, index uint64, detailed bool) {
	m := &tree.Leaves
	r := rand.New(rand.NewPCG(seed, index))
	count, steps := 4, 2
	if !detailed {
		count, steps = 1, 1
	}
	up := mgl32.Vec3{0, 1, 0}
	for i := range count {
		a := tip.angle + float32(i)*2.4 + .45*(r.Float32()-.5)
		s, c := math.Sincos(float64(a))
		out := mgl32.Vec3{float32(c), 0, float32(s)}
		side := out.Cross(up)
		roll := 1.46 * (r.Float32() - .5)
		rise := r.Float32()*1.36 - .53
		length := tip.size * (.81 + .35*r.Float32())
		width := length * .57
		root := tip.p
		fold := float32(.36)
		if !detailed {
			fold = .63
			// Centre the wider substitute over the same twig junction.
			root = root.Sub(out.Mul(tip.size * .72))
			length, width, rise = tip.size*1.8, tip.size*1.15, .27+roll
			root = root.Sub(up.Mul(length * .4 * rise))
		}
		for j := 0; j <= steps; j++ {
			t := float32(j) / float32(steps)
			center := root.Add(out.Mul(t * length)).Add(up.Mul(length * t * (rise + .94*(1-t))))
			base := uint32(len(m.Vertices) / 12)
			for k := -1; k <= 1; k++ {
				f := float32(k)
				p := center.Add(side.Mul(width * f)).Add(up.Mul(width * f * (roll - fold*f)))
				n := up.Add(side.Mul(.65*f - roll)).Add(out.Mul(.29 + t*.47 - rise*.55)).Normalize()
				tan := side.Sub(n.Mul(n.Dot(side))).Normalize()
				treeVertex(m, p, n, tan, .5+.5*f, t)
				tree.LeafLight = append(tree.LeafLight, leafSky(p, tips))
				if j > 0 && k < 1 {
					treeQuad(m, base+uint32(k+1)-3, 3)
				}
			}
		}
	}
}
