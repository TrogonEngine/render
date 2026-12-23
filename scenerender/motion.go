package scenerender

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Retain only the rest bounds of vertices influenced by each joint and
// the largest absolute position delta on each axis of each morph target.
type motionBounds struct {
	joints []jointBox
	morphs []mgl32.Vec3
}

type jointBox struct {
	lo, hi mgl32.Vec3
	used   bool
}

type displacement struct {
	radius  float32
	unknown bool
}

func meshBounds(data *gfx.MeshData, joints int) motionBounds {
	var b motionBounds
	stride := data.Format.Floats()
	if len(data.Skin) > 0 && joints <= gfx.MaxPaletteJoints && len(data.Skin) == len(data.Vertices)/stride {
		b.joints = make([]jointBox, joints)
		for i, inf := range data.Skin {
			v := mgl32.Vec3(data.Vertices[i*stride:][:3])
			for k, w := range inf.Weights {
				if w == 0 {
					continue
				}
				box := &b.joints[inf.Joints[k]]
				if !box.used {
					box.lo, box.hi, box.used = v, v, true
					continue
				}
				for a := range 3 {
					box.lo[a], box.hi[a] = min(box.lo[a], v[a]), max(box.hi[a], v[a])
				}
			}
		}
	}
	b.morphs = make([]mgl32.Vec3, len(data.Morphs))
	for i, t := range data.Morphs {
		var reach mgl32.Vec3
		for _, d := range t.Position {
			for a, x := range d {
				reach[a] = max(reach[a], x, -x)
			}
		}
		// The three components share a signed 16-bit scale. A page may
		// quantize a subset of these deltas, with at most this much error.
		rounding := max(reach[0], reach[1], reach[2]) / 65534
		for a := range 3 {
			if reach[a] != 0 {
				reach[a] += rounding
			}
		}
		b.morphs[i] = reach
	}
	return b
}

// Compute once per placement. A known zero (rest pose) can still use
// visibility feedback. Missing animation data requires complete coverage.
func (p *Plugin) motionFor(b *motionBounds, palette uint32, morphs gfx.MorphRange) displacement {
	if palette == 0 && morphs.Count == 0 {
		return displacement{}
	}
	if p.cfg.MotionRadius > 0 {
		return displacement{radius: p.cfg.MotionRadius}
	}
	var delta mgl32.Vec3
	if uint64(morphs.First)+uint64(morphs.Count) > uint64(len(p.packet.Morphs)) {
		return displacement{unknown: true}
	}
	for _, w := range p.packet.Morphs[morphs.First:][:morphs.Count] {
		if uint64(w.Target) >= uint64(len(b.morphs)) {
			return displacement{unknown: true}
		}
		delta = delta.Add(b.morphs[w.Target].Mul(max(w.Weight, -w.Weight)))
	}
	var radius float32
	if palette == 0 {
		radius = delta.Len()
	} else {
		if len(b.joints) == 0 || uint64(palette) > uint64(len(p.packet.Palettes)) {
			return displacement{unknown: true}
		}
		pal := p.packet.Palettes[palette-1]
		if int(pal.Count) < len(b.joints) || uint64(pal.First)+uint64(pal.Count) > uint64(len(p.packet.Joints)) {
			return displacement{unknown: true}
		}
		for i, box := range b.joints {
			if !box.used {
				continue
			}
			j := p.packet.Joints[int(pal.First)+i]
			if j[3] != 0 || j[7] != 0 || j[11] != 0 || j[15] != 1 {
				return displacement{unknown: true}
			}
			radius = max(radius, box.displacement(j, delta))
		}
	}
	if !finite(radius) {
		return displacement{unknown: true}
	}
	return displacement{radius: radius}
}

// For a joint with linear part A and translation t, the displacement
// is (A-I)*position + t + A*morph. Bound each term by interval arithmetic.
// Skinning is a convex blend, so the largest joint bound covers the blend.
func (b *jointBox) displacement(j mgl32.Mat4, morph mgl32.Vec3) float32 {
	var extent mgl32.Vec3
	for row := range 3 {
		lo, hi := j[12+row], j[12+row]
		for col := range 3 {
			a := j[4*col+row]
			m := max(a, -a) * morph[col]
			if row == col {
				a--
			}
			x, y := a*b.lo[col], a*b.hi[col]
			lo += min(x, y) - m
			hi += max(x, y) + m
		}
		extent[row] = max(-lo, hi)
	}
	return extent.Len()
}
