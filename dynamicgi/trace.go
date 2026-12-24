package dynamicgi

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
)

type face struct {
	Surface
	n, u, v mgl32.Vec3
}

// emitter is a light as the probes see it. An area light is a point at
// its centre whose light leaves by the cosine of its front (dir), on both
// sides when sides is 2, and whose falloff starts at its own size:
// spread is its area over pi, added to the squared distance, which makes
// a disc exact straight in front of it.
type emitter struct {
	gfx.Light
	range2, outerCos, invSpan float32
	spread, sides             float32 // sides is 3 for a tube, plus the share of its light that leaves its ends
	dir                       mgl32.Vec3
}

// lobe is how much of an emitter's light leaves towards -toLight.
func (l *emitter) lobe(toLight mgl32.Vec3) float32 {
	if l.sides >= 3 {
		// A tube along dir shows its side foreshortened, its ends always.
		c := toLight.Dot(l.dir)
		return l.sides - 3 + (4-l.sides)*float32(math.Sqrt(float64(max(0, 1-c*c))))
	}
	switch l.sides {
	case 1:
		return max(0, -toLight.Dot(l.dir))
	case 2:
		return abs(toLight.Dot(l.dir))
	}
	return photometry.Gain(photometry.Pack(&l.Light), toLight.Mul(-1), l.dir, l.outerCos)
}

func abs(v float32) float32 { return max(v, -v) }

func isArea(t gfx.LightType) bool {
	return t == gfx.LightRect || t == gfx.LightDisc || t == gfx.LightTube
}

// tubeAxis is the direction a tube lies in: a rectangle's right (render's
// areaFrame).
func tubeAxis(l *gfx.Light) mgl32.Vec3 {
	front, up := mgl32.Vec3{0, -1, 0}, l.Up
	if l.Direction.Len() > 0 {
		front = l.Direction.Normalize()
	}
	side := up.Cross(front)
	if side.Len() < 1e-6 {
		up = mgl32.Vec3{0, 1, 0}
		if abs(front[1]) > .99 {
			up = mgl32.Vec3{0, 0, 1}
		}
		side = up.Cross(front)
	}
	return side.Normalize()
}

func nonnegative(v mgl32.Vec3) bool {
	return valid(v) && min(v[0], v[1], v[2]) >= 0
}

func prepare(surfaces []Surface, lights []gfx.Light) ([]face, []emitter, error) {
	faces := make([]face, len(surfaces))
	for i, s := range surfaces {
		cross := s.U.Cross(s.V)
		area := cross.Len()
		if !valid(s.Center) || !finite(s.Radius*s.Radius) || s.Radius < 0 || !finite(area) || (s.Radius == 0 && area <= 0) || !nonnegative(s.Albedo) || max(s.Albedo[0], s.Albedo[1], s.Albedo[2]) > 1 || !nonnegative(s.Emission) {
			return nil, nil, fmt.Errorf("dynamicgi: invalid surface %d", i)
		}
		if s.Radius > 0 {
			if s.U != (mgl32.Vec3{}) || s.V != (mgl32.Vec3{}) {
				return nil, nil, fmt.Errorf("dynamicgi: ambiguous sphere %d", i)
			}
			faces[i].Surface = s
			continue
		}
		// Dual basis converts a hit on the plane to local coordinates.
		n := cross.Mul(1 / area)
		u, v := s.V.Cross(n).Mul(1/area), n.Cross(s.U).Mul(1/area)
		if !valid(u) || !valid(v) {
			return nil, nil, fmt.Errorf("dynamicgi: degenerate surface %d", i)
		}
		faces[i] = face{Surface: s, n: n, u: u, v: v}
	}
	lamps := make([]emitter, len(lights))
	for i, l := range lights {
		if !valid(l.Position) || !nonnegative(l.Color) || !finite(l.Intensity) || l.Intensity < 0 || !finite(l.Range) || l.Range < 0 ||
			(l.Type != gfx.LightPoint && l.Type != gfx.LightSpot && !isArea(l.Type)) {
			return nil, nil, fmt.Errorf("dynamicgi: invalid light %d", i)
		}
		m := emitter{Light: l, range2: l.Range * l.Range}
		if l.Range == 0 {
			m.range2 = max(l.Color[0], l.Color[1], l.Color[2]) * l.Intensity * 100
		}
		if isArea(l.Type) {
			if !finite(l.Direction.Len()) || !finite(l.Width) || !finite(l.Height) || l.Width < 0 || l.Height < 0 {
				return nil, nil, fmt.Errorf("dynamicgi: invalid area light %d", i)
			}
			m.dir = mgl32.Vec3{0, -1, 0}
			if l.Direction.Len() > 0 {
				m.dir = l.Direction.Normalize()
			}
			// The renderer's sizes (render's areaFrame): half sides of at
			// least half a millimetre, a disc's both its radius.
			w, h := max(l.Width, 1e-3)/2, max(l.Height, 1e-3)/2
			m.spread = 4 * w * h / math.Pi
			if l.Type == gfx.LightDisc {
				h, m.spread = w, w*w
			}
			// The range is measured from the light's edge.
			reach := float32(math.Sqrt(float64(m.range2))) + float32(math.Hypot(float64(w), float64(h)))
			m.range2 = reach * reach
			m.sides = 1
			if l.TwoSided {
				m.sides = 2
			}
			if l.Type == gfx.LightTube {
				ends := math.Pi * h * h
				area := 4*max(w-h, 0)*h + ends
				m.spread, m.sides, m.dir = area/math.Pi, 3+min(ends/area, .999), tubeAxis(&l)
			}
		}
		if l.Type == gfx.LightPoint && photometry.Pack(&l) != 0 {
			m.dir = mgl32.Vec3{0, -1, 0}
			if l.Direction.Len() > 0 {
				m.dir = l.Direction.Normalize()
			}
			m.outerCos = -1
		}
		if l.Type == gfx.LightSpot {
			if !finite(l.Direction.Len()) || !finite(l.Inner) || !finite(l.Outer) {
				return nil, nil, fmt.Errorf("dynamicgi: invalid spot light %d", i)
			}
			m.dir = mgl32.Vec3{0, -1, 0}
			if l.Direction.Len() > 0 {
				m.dir = l.Direction.Normalize()
			}
			m.outerCos, m.invSpan = photometry.SpotFalloff(&l)
		}
		lamps[i] = m
	}
	return faces, lamps, nil
}

// intersect finds the closest surface along a unit direction before limit. Secondary rays skip
// their source sheet so both sides are free of self-shadow artifacts.
func intersect(origin, dir mgl32.Vec3, limit float32, faces []face, skip int) (int, float32) {
	hit := -1
	for i := range faces {
		if i == skip {
			continue
		}
		s := &faces[i]
		if s.Radius > 0 {
			rel := s.Center.Sub(origin)
			along := rel.Dot(dir)
			if along <= 0 {
				continue
			}
			disc := s.Radius*s.Radius - (rel.Dot(rel) - along*along)
			if disc < 0 {
				continue
			}
			// Only entering hits count. Probes inside a solid still
			// sample the surrounding room, avoiding black borders.
			entry := along - float32(math.Sqrt(float64(disc)))
			if entry > 1e-5 && entry < limit {
				hit, limit = i, entry
			}
			continue
		}
		denom := s.n.Dot(dir)
		if denom == 0 {
			continue
		}
		rel := s.Center.Sub(origin)
		d := rel.Dot(s.n) / denom
		if !(d > 1e-5 && d < limit) {
			continue
		}
		p := dir.Mul(d).Sub(rel)
		u, v := s.u.Dot(p), s.v.Dot(p)
		if u >= -1 && u <= 1 && v >= -1 && v <= 1 {
			hit, limit = i, d
		}
	}
	return hit, limit
}

// radiance computes outgoing diffuse radiance at the first visible hit.
// It uses the same units (no 1/pi), smooth inverse-square window and spot cone
// as the PBR pass.
func radiance(at, dir mgl32.Vec3, faces []face, lamps []emitter) mgl32.Vec3 {
	i, dist := intersect(at, dir, math.MaxFloat32, faces, -1)
	if i < 0 {
		return mgl32.Vec3{}
	}
	s := &faces[i]
	if s.Albedo == (mgl32.Vec3{}) {
		return s.Emission
	}
	position := at.Add(dir.Mul(dist))
	n := s.n
	if s.Radius > 0 {
		n = position.Sub(s.Center).Mul(1 / s.Radius)
	}
	if n.Dot(dir) > 0 {
		n = n.Mul(-1)
	}
	out := s.Emission
	for j := range lamps {
		l := &lamps[j]
		d := l.Position.Sub(position)
		d2 := d.Dot(d)
		if d2 <= 0 || d2 >= l.range2 || n.Dot(d) <= 0 {
			continue
		}
		length := float32(math.Sqrt(float64(d2)))
		toLight := d.Mul(1 / length)
		f := d2 / l.range2
		window := 1 - f*f
		if l.Type == gfx.LightSpot {
			window *= max(0, min(1, (-toLight.Dot(l.dir)-l.outerCos)*l.invSpan))
		}
		lobe := l.lobe(toLight)
		if window <= 0 || lobe <= 0 {
			continue
		}
		if blocker, _ := intersect(position, toLight, length, faces, i); blocker >= 0 {
			continue
		}
		gain := n.Dot(toLight) * l.Intensity * window * window * lobe / max(1e-4, d2+l.spread)
		for k := range 3 {
			out[k] += gain * l.Color[k] * s.Albedo[k]
		}
	}
	return out
}

func project(at mgl32.Vec3, base coefficients, dirs []mgl32.Vec3, faces []face, lamps []emitter) coefficients {
	return projectRays(base, dirs, func(_ int, d mgl32.Vec3) mgl32.Vec3 { return radiance(at, d, faces, lamps) })
}

func projectRays(base coefficients, dirs []mgl32.Vec3, incoming func(int, mgl32.Vec3) mgl32.Vec3) coefficients {
	var sum [4][3]float64
	for i, d := range dirs {
		color := incoming(i, d)
		// L1 with the cosine kernel divided by pi: band zero is unchanged
		// and band one is multiplied by 2/3. Axis order matches pbr.wgsl.
		const y1 = 0.4886025119029199 * 2 / 3
		for k, w := range [4]float64{0.28209479177387814, y1 * float64(d[1]), y1 * float64(d[2]), y1 * float64(d[0])} {
			for c := range 3 {
				sum[k][c] += w * float64(color[c])
			}
		}
	}
	// A truncated L1 cosine lobe can become negative opposite a bright
	// patch. Bound its directional amplitude by its constant term for
	// each channel before adding the baked baseline. This leaves total
	// flux unchanged and preserves positivity under trilinear filtering.
	for c := range 3 {
		amplitude := math.Sqrt(3 * (sum[1][c]*sum[1][c] + sum[2][c]*sum[2][c] + sum[3][c]*sum[3][c]))
		if amplitude > sum[0][c] {
			scale := sum[0][c] / amplitude
			for k := 1; k <= 3; k++ {
				sum[k][c] *= scale
			}
		}
	}
	weight := 4 * math.Pi / float64(len(dirs))
	for k := range base {
		for c := range 3 {
			base[k][c] += float32(sum[k][c] * weight)
		}
	}
	return base
}
