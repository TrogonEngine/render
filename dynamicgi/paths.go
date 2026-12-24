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
	h := w.closest(o, d, 1e-5, limit, skip, false)
	return h.index, h.distance
}

const (
	noShadow uint32 = 1 << 31
	// twoSided marks surfaces drawn from behind too. Only the GPU's search
	// for probes buried in solids reads it.
	twoSided  uint32 = 1 << 30
	flags            = noShadow | twoSided
	maxLayers        = 16
)

type surfaceHit struct {
	index                   int
	distance, alpha         float32
	albedo, emission        mgl32.Vec3
	metal, rough, coat, ior float32
}

// The two high bits of material are flags. The low bits
// point to texture headers and material factors in the shared table.
func (w *world) shade(t *triangle, u, v float32, shadow bool) surfaceHit {
	h := surfaceHit{rough: -1, alpha: t.opacity, albedo: t.albedo, emission: t.emission}
	if m := t.material &^ flags; m != 0 && (!shadow || t.cutoff != 0) {
		table := w.textures
		x, y := table.coords(t.uv, u, v)
		base := table.sample(table[m], x, y)
		if t.cutoff != 0 {
			h.alpha *= base[3]
		}
		if !shadow {
			mr := table.sample(table[m+2], x, y)
			h.metal = math.Float32frombits(table[m+3]) * mr[2]
			h.rough = math.Float32frombits(table[m+4])
			h.albedo = product(h.albedo, base.Vec3())
			if h.rough >= 0 {
				h.rough *= mr[1]
				h.coat = math.Float32frombits(table[m+5])
				h.ior = math.Float32frombits(table[m+6])
			} else {
				h.albedo = h.albedo.Mul(1 - h.metal)
			}
			h.emission = product(t.emission, table.sample(table[m+1], x, y).Vec3())
		}
	}
	if t.cutoff > 0 {
		if h.alpha < t.cutoff {
			h.alpha = 0
		} else {
			h.alpha = 1
		}
	}
	h.alpha = min(1, h.alpha)
	return h
}

func (w *world) closest(o, d mgl32.Vec3, near, limit float32, skip int, shadow bool) surfaceHit {
	found := surfaceHit{index: -1, distance: limit}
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
			if shadow && t.material&noShadow != 0 {
				continue
			}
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
			// Match the GPU's tolerance at triangle seams.
			if u >= -1e-6 && v >= -1e-6 && u+v <= 1.000001 && dist > near &&
				(dist < limit || (dist == limit && found.index >= 0 && t.source < w.tris[found.index].source)) {
				tu := min(max(u, 0), 1)
				h := w.shade(t, tu, min(max(v, 0), 1-tu), shadow)
				if h.alpha > 0 {
					h.index, h.distance = j, dist
					found, limit = h, dist
				}
			}
		}
	}
	return found
}

func product(a, b mgl32.Vec3) mgl32.Vec3 { return mgl32.Vec3{a[0] * b[0], a[1] * b[1], a[2] * b[2]} }

// Keep the origin fixed while advancing the near distance. A shared
// triangle edge must not attenuate a shadow twice.
func (w *world) visibility(o, d mgl32.Vec3, limit float32, skip int) float32 {
	visibility, near := float32(1), float32(1e-5)
	for range maxLayers {
		h := w.closest(o, d, near, limit, skip, true)
		if h.index < 0 {
			return visibility
		}
		if h.alpha >= 1 {
			return 0
		}
		visibility *= 1 - h.alpha
		near = h.distance
	}
	return 0
}

// direct adds the light the sun and lamps reflect off a surface. Like the
// raster passes it leaves 1/pi out: a white surface facing a light of
// intensity 1 from a metre away has radiance 1.
func (w *world) direct(sum, pos, n, throughput mgl32.Vec3, i int) mgl32.Vec3 {
	light := w.sun.Direction.Mul(-1)
	if n.Dot(light) > 0 && w.sun.Color != (mgl32.Vec3{}) {
		if tr := w.visibility(pos, light, math.MaxFloat32, i); tr > 0 {
			sum = sum.Add(product(throughput, w.sun.Color).Mul(tr * n.Dot(light)))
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
		lobe := l.lobe(dir)
		if window <= 0 || lobe <= 0 {
			continue
		}
		tr := w.visibility(pos, dir, distance, i)
		if tr == 0 {
			continue
		}
		gain := tr * n.Dot(dir) * l.Intensity * window * window * lobe / max(float32(1e-4), d2+l.spread)
		sum = sum.Add(product(throughput, l.Color).Mul(gain))
	}
	return sum
}

// A continuation follows one lobe. Sampling in proportion to its weight
// keeps the cost bounded even when an interface both reflects and transmits.
type continuation struct {
	tint, axis mgl32.Vec3
	rough      float32
	transmits  bool
}

// The ray stack stores material offsets so both the refractive index and
// the RGB absorption coefficients follow the most recently entered volume.
// Offset zero denotes air.
func (t textureTable) ior(m uint32) float32 {
	if m == 0 {
		return 1
	}
	return math.Float32frombits(t[m+6])
}

func (t textureTable) attenuate(light mgl32.Vec3, m uint32, distance float32) mgl32.Vec3 {
	if m != 0 {
		for j := range light {
			sigma := math.Float32frombits(t[m+7+uint32(j)])
			if sigma != 0 {
				light[j] *= float32(math.Exp(float64(-distance * sigma)))
			}
		}
	}
	return light
}

func fresnel(cosine, f0 float32) float32 {
	x := 1 - cosine
	return f0 + (1-f0)*x*x*x*x*x
}

// scatter returns the diffuse share for direct lighting and one secondary
// direction. A zero axis selects the existing cosine-weighted diffuse path.
func (h surfaceHit) scatter(d, n mgl32.Vec3, from, to float32, seed uint32) (float32, continuation) {
	cosine := min(float32(1), -n.Dot(d))
	mirror := d.Add(n.Mul(2 * cosine))
	white := mgl32.Vec3{1, 1, 1}
	// Draw independently of the alpha coverage and diffuse direction.
	x := seed*2246822519 + 3266489917
	x = (x ^ (x >> 16)) * 2246822519
	draw := float32(x>>8) * (1.0 / 16777216)
	f := fresnel(cosine, .04)
	coat := h.coat * f
	if h.ior != 0 {
		eta := from / to
		k := 1 - eta*eta*(1-cosine*cosine)
		r := (to - from) / (to + from)
		glass := fresnel(cosine, r*r)
		if from == to {
			glass = 0
		}
		if k < 0 || draw < coat+(1-coat)*glass {
			return 0, continuation{tint: white, axis: mirror, rough: h.rough}
		}
		refracted := d.Mul(eta).Add(n.Mul(eta*cosine - float32(math.Sqrt(float64(k)))))
		return 0, continuation{tint: h.albedo, axis: refracted, rough: h.rough, transmits: true}
	}
	diffuse := (1 - coat) * (1 - h.metal) * (1 - f)
	if draw < coat {
		return diffuse, continuation{tint: white, axis: mirror}
	}
	if draw < coat+(1-coat)*h.metal {
		return diffuse, continuation{tint: h.albedo, axis: mirror, rough: h.rough}
	}
	if draw < 1-diffuse {
		return diffuse, continuation{tint: white, axis: mirror, rough: h.rough}
	}
	return diffuse, continuation{tint: h.albedo}
}

// Resolve direct and emitted light front to back. Select one
// continuation in proportion to coverage to avoid an exponential ray tree.
// Passing through uncovered alpha never consumes a bounce.
func (s *Scene) trace(o, d mgl32.Vec3, ray uint32) mgl32.Vec3 {
	w := &s.world
	var sum mgl32.Vec3
	throughput := mgl32.Vec3{1, 1, 1}
	skip := -1
	// One implicit air layer and at most one transition per hit.
	var media [9]uint32
	level := 0
	for depth := range s.bounces {
		current := media[level]
		nextLevel := level
		near, remaining := float32(1e-5), float32(1)
		choice := float32((ray*2654435769+1013904223)>>8) * (1.0 / 16777216)
		var next, pos, n mgl32.Vec3
		var selected continuation
		i := -1
		for range maxLayers {
			h := w.closest(o, d, near, math.MaxFloat32, skip, false)
			if h.index < 0 {
				if w.sky.gain != 0 {
					sum = sum.Add(product(throughput, w.sky.radiance(d)).Mul(remaining))
				}
				break
			}
			t := &w.tris[h.index]
			at := o.Add(d.Mul(h.distance))
			normal := t.e1.Cross(t.e2).Normalize()
			exiting := normal.Dot(d) > 0
			if exiting {
				normal = normal.Mul(-1)
			}
			medium, target := current, h.ior
			if h.ior != 0 && exiting {
				// A probe can start inside a volume and encounter its back face first.
				if level == 0 {
					medium = t.material &^ flags
				}
				target = w.textures.ior(media[max(0, level-1)])
			}
			diffuse, bounce := float32(1), continuation{tint: h.albedo}
			if h.rough >= 0 {
				diffuse, bounce = h.scatter(d, normal, w.textures.ior(medium), target, ray)
			}
			incident := w.textures.attenuate(throughput, medium, h.distance)
			reflected := product(incident, h.albedo).Mul(diffuse)
			weight := remaining * h.alpha
			sum = sum.Add(product(incident, h.emission).Mul(weight))
			if reflected != (mgl32.Vec3{}) {
				sum = w.direct(sum, at, normal, reflected.Mul(weight), h.index)
			}
			remaining *= 1 - h.alpha
			if i < 0 && choice >= remaining {
				selected = bounce
				next, pos, n, i = product(incident, bounce.tint), at, normal, h.index
				// Only the selected continuation can change media. Reflection
				// retains its incident volume, including an inferred interior.
				if h.ior != 0 {
					switch {
					case exiting && bounce.transmits:
						nextLevel = max(0, level-1)
					case !exiting && bounce.transmits, exiting && level == 0 && !bounce.transmits:
						nextLevel++
						media[nextLevel] = t.material &^ flags
					}
				}
			}
			if remaining == 0 {
				break
			}
			near = h.distance
		}
		if i < 0 || next == (mgl32.Vec3{}) || depth+1 == s.bounces {
			break
		}
		throughput, level = next, nextLevel
		ray = ray*1664525 + 1013904223
		// Roughness broadens the ideal ray toward a cosine sample on
		// the same side of the interface. Smooth mirrors remain exact.
		if selected.axis.Dot(n) < 0 {
			n = n.Mul(-1)
		}
		bounce := n.Add(s.grid.dirs[(ray>>8)%uint32(len(s.grid.dirs))])
		if selected.axis != (mgl32.Vec3{}) {
			r := selected.rough * selected.rough
			bounce = selected.axis.Mul(1 - r).Add(bounce.Mul(r))
		}
		if bounce.LenSqr() < 1e-10 {
			break
		}
		o, d, skip = pos, bounce.Normalize(), i
	}
	return sum
}
