package geometrypages

import (
	"cmp"
	"slices"

	"github.com/go-gl/mathgl/mgl64"
)

type star struct {
	incident []int

	pinned, busy bool
}

type edge struct {
	from, to uint32
	length   float64
}

func (b *builder) xyz(i uint32) mgl64.Vec3 {
	p := b.pos(i)
	return mgl64.Vec3{float64(p[0]), float64(p[1]), float64(p[2])}
}

// simplify performs disjoint, short edge collapses. Accumulating the
// longest displacement per pass bounds how far even a repeatedly merged
// vertex can travel. An empty result means the children must remain roots.
func (b *builder) simplify(tris []triangle) ([]triangle, float32) {
	var displacement float64
	for range 32 {
		stars := make(map[uint32]*star)
		incidence := make(map[[2]uint32]int)
		for k, t := range tris {
			for j, v := range t {
				s := stars[v]
				if s == nil {
					s = &star{pinned: b.locked[v]}
					stars[v] = s
				}
				s.incident = append(s.incident, k)
				a, c := v, t[(j+1)%3]
				incidence[[2]uint32{a, c}]++
			}
		}
		if fits(len(stars), len(tris), b.limit, uploadStride(b.src)) {
			return tris, float32(displacement)
		}
		var edges []edge
		for key, count := range incidence {
			a, c := key[0], key[1]
			if a == c || count != 1 || incidence[[2]uint32{c, a}] != 1 {
				stars[a].pinned, stars[c].pinned = true, true
				continue
			}
			edges = append(edges, edge{a, c, b.xyz(a).Sub(b.xyz(c)).Len()})
		}
		slices.SortFunc(edges, func(a, c edge) int {
			return cmp.Or(cmp.Compare(a.length, c.length), cmp.Compare(a.from, c.from), cmp.Compare(a.to, c.to))
		})
		removed := 0
		var maxMove float64
		for _, e := range edges {
			from, to := stars[e.from], stars[e.to]
			if from.pinned || from.busy || to.busy || !b.validCollapse(tris, e, from, to, incidence) {
				continue
			}
			for _, k := range from.incident {
				t := &tris[k]
				for j, v := range t {
					stars[v].busy = true
					if v == e.from {
						t[j] = e.to
					}
				}
			}
			removed++
			maxMove = e.length
			if fits(len(stars)-removed, len(tris)-2*removed, b.limit, uploadStride(b.src)) {
				break
			}
		}
		if removed == 0 {
			return nil, 0
		}
		displacement += maxMove
		tris = slices.DeleteFunc(tris, func(t triangle) bool { return t[0] == t[1] || t[1] == t[2] || t[2] == t[0] })
	}
	return nil, 0
}

// Require the two triangles along the edge to be its only shared link.
// Test all surviving faces in 3D and in texture space.
func (b *builder) validCollapse(tris []triangle, e edge, from, to *star, incidence map[[2]uint32]int) bool {
	if len(from.incident) < 3 || e.length == 0 {
		return false
	}
	var shared [2]uint32
	n := 0
	for _, k := range from.incident {
		t := tris[k]
		j := slices.Index(t[:], e.from)
		v := t[(j+1)%3]
		if incidence[[2]uint32{e.to, v}] != 0 || incidence[[2]uint32{v, e.to}] != 0 {
			if n == 2 {
				return false
			}
			shared[n] = v
			n++
		}
	}
	if n != 2 {
		return false
	}
	if len(from.incident) == 3 {
		// The fourth face of a tetrahedron would become a duplicate.
		for _, k := range to.incident {
			t := tris[k]
			if slices.Contains(t[:], shared[0]) && slices.Contains(t[:], shared[1]) {
				return false
			}
		}
	}
	for _, k := range from.incident {
		t := tris[k]
		if slices.Contains(t[:], e.to) {
			continue
		}
		j := slices.Index(t[:], e.from)
		a, c := t[(j+1)%3], t[(j+2)%3]
		p := b.xyz(a)
		side := b.xyz(c).Sub(p)
		before := side.Cross(b.xyz(e.from).Sub(p))
		after := side.Cross(b.xyz(e.to).Sub(p))
		if before.Dot(after) <= 0.2*before.Len()*after.Len() {
			return false
		}
		for offset := 6; offset < b.stride && offset <= 12; offset += 6 {
			old, newUV := b.uvArea(a, c, e.from, offset), b.uvArea(a, c, e.to, offset)
			if (old != 0 || newUV != 0) && old*newUV <= 0 {
				return false
			}
		}
	}
	return true
}

func (b *builder) uvArea(a, c, i uint32, offset int) float64 {
	uv := func(v uint32) mgl64.Vec2 {
		f := b.src.Vertices[int(v)*b.stride+offset:]
		return mgl64.Vec2{float64(f[0]), float64(f[1])}
	}
	x, y := uv(c).Sub(uv(a)), uv(i).Sub(uv(a))
	return x[0]*y[1] - x[1]*y[0]
}
