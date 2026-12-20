package dynamicgi

import (
	"cmp"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Depth-first order and escape indices permit stackless traversal in WGSL.
func (w *world) build(first, end, parent int) {
	k := len(w.nodes)
	n := node{parent: parent, first: first, count: end - first}
	n.bounds(w.tris[first:end])
	w.area += n.area()
	w.nodes = append(w.nodes, n)
	if end-first > 4 {
		w.nodes[k].count = 0
		extent := n.hi.Sub(n.lo)
		axis := 0
		for j := 1; j < 3; j++ {
			if extent[j] > extent[axis] {
				axis = j
			}
		}
		center := func(t triangle) float32 { return 3*t.a[axis] + t.e1[axis] + t.e2[axis] }
		slices.SortFunc(w.tris[first:end], func(a, b triangle) int { return cmp.Compare(center(a), center(b)) })
		mid := first + (end-first)/2
		w.build(first, mid, k)
		w.build(mid, end, k)
	} else {
		for i := first; i < end; i++ {
			w.slots[w.tris[i].source] = slot{tri: i, leaf: k}
		}
	}
	w.nodes[k].escape = len(w.nodes)
}

func (n *node) intersects(o, d mgl32.Vec3, far float32) bool {
	near := float32(0)
	for i := range 3 {
		if d[i] == 0 {
			if o[i] < n.lo[i] || o[i] > n.hi[i] {
				return false
			}
			continue
		}
		a, b := (n.lo[i]-o[i])/d[i], (n.hi[i]-o[i])/d[i]
		near = max(near, min(a, b))
		far = min(far, max(a, b))
	}
	return near <= far
}

func (w *world) hit(o, d mgl32.Vec3, limit float32, skip int) (int, float32) {
	found := -1
	for i := 0; i < len(w.nodes); {
		n := &w.nodes[i]
		if !n.intersects(o, d, limit) {
			i = n.escape
			continue
		}
		i++
		for j := n.first; j < n.first+n.count; j++ {
			if j == skip {
				continue
			}
			t := &w.tris[j]
			h := d.Cross(t.e2)
			det := t.e1.Dot(h)
			if det == 0 {
				continue
			}
			p := o.Sub(t.a)
			u := p.Dot(h) / det
			q := p.Cross(t.e1)
			v := d.Dot(q) / det
			dist := t.e2.Dot(q) / det
			// Equal hits follow packet order, independent of the tree's history.
			if u >= 0 && v >= 0 && u+v <= 1 && dist > 1e-5 &&
				(dist < limit || (dist == limit && found >= 0 && t.source < w.tris[found].source)) {
				found, limit = j, dist
			}
		}
	}
	return found, limit
}

func product(a, b mgl32.Vec3) mgl32.Vec3 { return mgl32.Vec3{a[0] * b[0], a[1] * b[1], a[2] * b[2]} }

// Next-event estimation samples every lamp. Each subsequent ray uses a
// cosine-weighted hemisphere, so the Lambertian BRDF and PDF cancel.
func (s *Scene) trace(o, d mgl32.Vec3, ray uint32) mgl32.Vec3 {
	w := &s.world
	var sum mgl32.Vec3
	throughput := mgl32.Vec3{1, 1, 1}
	skip := -1
	for depth := range s.bounces {
		i, dist := w.hit(o, d, math.MaxFloat32, skip)
		if i < 0 {
			break
		}
		t := &w.tris[i]
		sum = sum.Add(product(throughput, t.emission))
		throughput = product(throughput, t.albedo)
		if throughput == (mgl32.Vec3{}) {
			break
		}
		pos := o.Add(d.Mul(dist))
		n := t.e1.Cross(t.e2).Normalize()
		if n.Dot(d) > 0 {
			n = n.Mul(-1)
		}
		light := w.sun.Direction.Mul(-1)
		if n.Dot(light) > 0 && w.sun.Color != (mgl32.Vec3{}) {
			if hit, _ := w.hit(pos, light, math.MaxFloat32, i); hit < 0 {
				sum = sum.Add(product(throughput, w.sun.Color).Mul(n.Dot(light) / math.Pi))
			}
		}
		for _, l := range w.lamps {
			delta := l.Position.Sub(pos)
			d2 := delta.LenSqr()
			if d2 <= 0 || d2 >= l.range2 || n.Dot(delta) <= 0 {
				continue
			}
			distance := float32(math.Sqrt(float64(d2)))
			dir := delta.Mul(1 / distance)
			f := d2 / l.range2
			window := 1 - f*f
			if l.Type == gfx.LightSpot {
				window *= min(1, max(0, (-dir.Dot(l.dir)-l.outerCos)*l.invSpan))
			}
			if window <= 0 {
				continue
			}
			if hit, _ := w.hit(pos, dir, distance, i); hit >= 0 {
				continue
			}
			gain := n.Dot(dir) * l.Intensity * window * window / (math.Pi * max(float32(1e-4), d2))
			sum = sum.Add(product(throughput, l.Color).Mul(gain))
		}
		if depth+1 == s.bounces {
			break
		}
		ray = ray*1664525 + 1013904223
		bounce := n.Add(s.grid.dirs[(ray>>8)%uint32(len(s.grid.dirs))])
		if bounce.LenSqr() < 1e-10 {
			break
		}
		o, d, skip = pos, bounce.Normalize(), i
	}
	return sum
}
