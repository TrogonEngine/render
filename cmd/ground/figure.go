package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// bone is a limb of the jointed figure in its rest pose, facing +Z. A
// negative parent is the root.
type bone struct {
	parent int
	a, b   vec // from the joint to the tip
	ra, rb float32
	color  vec
}

var (
	skin     = vec{.62, .40, .29}
	shirt    = vec{.92, .92, .92} // takes the instance's colour best
	trousers = vec{.16, .18, .24}
	leather  = vec{.09, .07, .06}
)

const (
	trunk = iota
	head
	thighL
	shinL
	thighR
	shinR
	armL
	foreL
	armR
	foreR
	footL
	footR
	jointCount
)

var skeleton = [jointCount]bone{
	trunk:  {-1, vec{0, 1.02, 0}, vec{0, 1.40, .01}, .15, .165, shirt},
	head:   {trunk, vec{0, 1.60, .01}, vec{0, 1.70, .02}, .085, .1, skin},
	thighL: {trunk, vec{.095, .95, 0}, vec{.1, .53, 0}, .095, .066, trousers},
	shinL:  {thighL, vec{.1, .5, 0}, vec{.1, .11, -.01}, .062, .046, trousers},
	thighR: {trunk, vec{-.095, .95, 0}, vec{-.1, .53, 0}, .095, .066, trousers},
	shinR:  {thighR, vec{-.1, .5, 0}, vec{-.1, .11, -.01}, .062, .046, trousers},
	armL:   {trunk, vec{.205, 1.42, 0}, vec{.27, 1.16, 0}, .062, .046, shirt},
	foreL:  {armL, vec{.275, 1.13, 0}, vec{.295, .86, .02}, .043, .036, skin},
	armR:   {trunk, vec{-.205, 1.42, 0}, vec{-.27, 1.16, 0}, .062, .046, shirt},
	foreR:  {armR, vec{-.275, 1.13, 0}, vec{-.295, .86, .02}, .043, .036, skin},
	footL:  {shinL, vec{.1, .05, -.03}, vec{.105, .04, .15}, .05, .042, leather},
	footR:  {shinR, vec{-.1, .05, -.03}, vec{-.105, .04, .15}, .05, .042, leather},
}

// figureMesh is one skinned mesh with a round limb for every bone, and two
// coarser levels over the same vertices.
func figureMesh() *gfx.MeshData {
	const rings, around = 16, 24
	m := &gfx.MeshData{Label: "figure", Format: gfx.MeshPosNormalUVTangentUV1Color}
	stride := m.Format.Floats()
	limb := func(joint int, a, b vec, ra, rb float32, color vec) uint32 {
		first := uint32(len(m.Vertices) / stride)
		axis := b.Sub(a).Normalize()
		u := axis.Cross(vec{.3, .1, .9}).Normalize()
		v := axis.Cross(u)
		for i := range rings + 1 {
			// From one pole to the other, with the middle stretched.
			sin, cos := math.Sincos(math.Pi * float64(i) / rings)
			end, r := a, ra
			if i > rings/2 {
				end, r = b, rb
			}
			for k := range around + 1 {
				s, c := math.Sincos(2 * math.Pi * float64(k) / around)
				side := u.Mul(float32(c)).Add(v.Mul(float32(s)))
				n := axis.Mul(float32(-cos)).Add(side.Mul(float32(sin)))
				p, t := end.Add(n.Mul(r)), axis.Cross(side)
				m.Vertices = append(m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2], float32(k)/around, float32(i)/rings,
					t[0], t[1], t[2], 1, 0, 0, color[0], color[1], color[2], 1)
				m.Skin = append(m.Skin, gfx.Influence{Joints: [4]uint16{uint16(joint)}, Weights: [4]float32{1}})
			}
		}
		return first
	}
	var parts []uint32
	for j, b := range skeleton {
		parts = append(parts, limb(j, b.a, b.b, b.ra, b.rb, b.color))
	}
	parts = append(parts,
		limb(head, vec{0, 1.69, -.012}, vec{0, 1.735, -.005}, .102, .1, vec{.07, .045, .03}), // hair
		limb(head, vec{0, 1.50, .005}, vec{0, 1.58, .01}, .05, .05, skin),                    // neck
		limb(trunk, vec{0, .93, 0}, vec{0, 1.0, 0}, .145, .148, trousers),
		limb(trunk, vec{-.13, 1.4, 0}, vec{.13, 1.4, 0}, .085, .085, shirt), // shoulders
		limb(foreL, vec{.297, .83, .022}, vec{.3, .77, .035}, .038, .032, skin),
		limb(foreR, vec{-.297, .83, .022}, vec{-.3, .77, .035}, .038, .032, skin))
	level := func(step int) (out []uint32) {
		for _, first := range parts {
			for i := 0; i < rings; i += step {
				for k := 0; k < around; k += step {
					q, s, r := first+uint32(i*(around+1)+k), uint32(step), uint32(step*(around+1))
					out = append(out, q, q+s, q+r+s, q, q+r+s, q+r)
				}
			}
		}
		return out
	}
	m.Indices = level(1)
	m.LODs = []gfx.MeshLOD{{Indices: level(2), Error: .006}, {Indices: level(4), Error: .022}}
	return m
}

// posture is the turn of each joint about X, and about Z, and how the root
// moves.
type posture struct {
	x, z [jointCount]float32
	root vec
	yaw  float32
}

func (q *posture) matrices() [jointCount]mgl32.Mat4 {
	var out [jointCount]mgl32.Mat4
	for j, b := range skeleton {
		m := mgl32.Translate3D(b.a[0], b.a[1], b.a[2]).Mul4(mgl32.HomogRotate3DZ(q.z[j])).Mul4(mgl32.HomogRotate3DX(q.x[j])).
			Mul4(mgl32.Translate3D(-b.a[0], -b.a[1], -b.a[2]))
		if b.parent >= 0 {
			m = out[b.parent].Mul4(m)
		} else {
			m = mgl32.Translate3D(q.root[0], q.root[1], q.root[2]).Mul4(mgl32.HomogRotate3DY(q.yaw)).Mul4(m)
		}
		out[j] = m
	}
	return out
}

// walking is a step cycle, with phase from 0 to 1. Stride is how far the
// legs swing, in radians.
func walking(phase float64, stride float32) *posture {
	q := &posture{}
	for side, leg := range [2][5]int{{thighL, shinL, footL, armL, foreL}, {thighR, shinR, footR, armR, foreR}} {
		at := 2 * math.Pi * (phase + .5*float64(side))
		swing := float32(math.Sin(at))
		lift := float32(max(math.Cos(at), 0)) // while the leg comes forward
		q.x[leg[0]] = -stride*swing - .1*lift
		q.x[leg[1]] = .08 + 1.5*stride*lift*lift + .18*max(-swing, 0)
		q.x[leg[2]] = -.06 + .3*stride*(swing-lift) + .35*max(-swing, 0)*lift
		q.x[leg[3]] = .8 * stride * swing
		q.x[leg[4]] = -.25 - .5*max(-swing, 0)*stride
	}
	q.z[armL], q.z[armR] = .05, -.05
	q.x[trunk] = .04
	q.x[head] = -.03
	bob := float32(math.Cos(4 * math.Pi * phase))
	q.root = vec{.018 * float32(math.Sin(2*math.Pi*phase)), -.022 - .02*bob*stride/.5, 0}
	q.yaw = .07 * float32(math.Sin(2*math.Pi*phase))
	return q
}

// cheering jumps with the arms up.
func cheering(phase float64) *posture {
	q := &posture{}
	s, c := math.Sincos(2 * math.Pi * phase)
	up := float32(max(s, 0))
	q.root = vec{0, .16*up - .03*float32(max(-s, 0)), 0}
	for _, leg := range [2][3]int{{thighL, shinL, footL}, {thighR, shinR, footR}} {
		bend := .5 * float32(max(-s, 0))
		q.x[leg[0]], q.x[leg[1]], q.x[leg[2]] = -bend, 2*bend, -bend+.5*up
	}
	q.x[armL], q.x[armR] = -2.7-.2*float32(c), -2.7+.2*float32(c)
	q.x[foreL], q.x[foreR] = -.3-.2*up, -.3-.2*up
	q.z[armL], q.z[armR] = -.25, .25
	return q
}

// standing breathes and shifts its weight.
func standing(phase float64) *posture {
	q := &posture{}
	s, c := math.Sincos(2 * math.Pi * phase)
	q.root = vec{.012 * float32(s), -.004, 0}
	q.z[armL], q.z[armR] = .06, -.06
	q.x[armL], q.x[armR] = .03*float32(c), -.03*float32(s)
	q.x[foreL], q.x[foreR] = -.2, -.25
	q.x[trunk] = .015 * float32(s)
	q.yaw = .1 * float32(s)
	q.x[head] = .05 * float32(c)
	return q
}
