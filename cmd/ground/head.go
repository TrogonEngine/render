package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// heads is a plain head with long hair, with the sun behind it.
type heads struct {
	head, hair gfx.MeshID
	skin       gfx.MaterialID
	fair, dark [2]gfx.MaterialID // without and with a shadow of its own
}

// headField is about how far a point is from the head, which looks at +Z and
// has its middle between the ears.
func headField(p vec) float32 {
	ball := func(at, half vec) float32 {
		q := p.Sub(at)
		k := vec{q[0] / half[0], q[1] / half[1], q[2] / half[2]}
		l := k.Len()
		g := vec{k[0] / half[0], k[1] / half[1], k[2] / half[2]}.Len()
		return l * (l - 1) / max(g, 1e-4)
	}
	join := func(a, b, k float32) float32 {
		h := max(k-mgl32.Abs(a-b), 0) / k
		return min(a, b) - h*h*k*.25
	}
	p[0] = mgl32.Abs(p[0])
	d := ball(vec{0, .03, -.012}, vec{.074, .088, .094})
	d = join(d, ball(vec{0, -.045, .022}, vec{.053, .062, .062}), .06)
	d = join(d, ball(vec{0, -.092, .056}, vec{.02, .016, .02}), .03)
	d = join(d, ball(vec{.036, -.022, .052}, vec{.022, .018, .02}), .03)
	d = join(d, ball(vec{.024, .02, .072}, vec{.024, .007, .012}), .018)
	d = join(d, ball(vec{0, -.004, .084}, vec{.006, .026, .012}), .012)
	d = join(d, ball(vec{0, -.024, .094}, vec{.010, .009, .011}), .01)
	d = join(d, ball(vec{.009, -.028, .086}, vec{.007, .006, .008}), .008)
	d = join(d, ball(vec{0, -.054, .077}, vec{.021, .0065, .010}), .009)
	d = join(d, ball(vec{0, -.066, .075}, vec{.017, .007, .010}), .009)
	d = join(d, ball(vec{.078, -.004, -.008}, vec{.008, .031, .018}), .008)
	d = join(d, ball(vec{0, -.19, -.03}, vec{.047, .16, .05}), .03)
	hollow := ball(vec{.033, .004, .092}, vec{.017, .010, .017})
	h := max(.016-mgl32.Abs(d+hollow), 0) / .016
	d = max(d, -hollow) + h*h*.016*.25
	return join(d, ball(vec{.031, .000, .068}, vec{.0145, .0105, .0135}), .004) // closed lids
}

func headNormal(p vec) vec {
	const e = .0012
	var n vec
	for i := range n {
		a, b := p, p
		a[i] += e
		b[i] -= e
		n[i] = headField(a) - headField(b)
	}
	return n.Normalize()
}

// headMesh follows straight ways out of the middle of the head.
func headMesh() *gfx.MeshData {
	m := &gfx.MeshData{Label: "head", Format: gfx.MeshPosNormalUVTangent}
	const rows, turns = 260, 300
	for y := range rows + 1 {
		for x := range turns + 1 {
			sp, cp := math.Sincos(math.Pi * float64(y) / rows)
			st, ct := math.Sincos(2 * math.Pi * float64(x) / turns)
			dir := vec{float32(-st * sp), float32(cp), float32(-ct * sp)}
			middle := vec{0, -.01, .01}
			// The field is not exact, so look for the last way out.
			lo, hi := float32(0), float32(.4)
			for t := float32(.4); t > 0; t -= .003 {
				if headField(middle.Add(dir.Mul(t))) < 0 {
					lo, hi = t, t+.003
					break
				}
			}
			for range 12 {
				if mid := (lo + hi) / 2; headField(middle.Add(dir.Mul(mid))) < 0 {
					lo = mid
				} else {
					hi = mid
				}
			}
			at := middle.Add(dir.Mul(lo))
			n := headNormal(at)
			m.Vertices = append(m.Vertices, at[0], at[1], at[2], n[0], n[1], n[2], float32(x)/turns, float32(y)/rows, float32(-ct), 0, float32(st), 1)
			if y > 0 && x > 0 {
				k := uint32(len(m.Vertices)/12 - 1)
				up := k - turns - 1
				m.Indices = append(m.Indices, up-1, k-1, k, up-1, k, up)
			}
		}
	}
	return m
}

// hairMesh is long hair with a parting. Each tube stands for some hairs.
func hairMesh(strands int) *gfx.MeshData {
	m := &gfx.MeshData{Label: "hair", Format: gfx.MeshPosNormalUVTangent}
	const parts = 16
	for i := range strands {
		h := func(k int) float32 { return float32(hash(i, k)) }
		// A root on the scalp: above a line from the brow to the neck.
		y := 1 - 1.25*h(1)
		s, c := math.Sincos(2 * math.Pi * float64(h(2)))
		w := float32(math.Sqrt(float64(max(0, 1-y*y))))
		dir := vec{w * float32(s), y, w * float32(c)}
		if dir[2] > .25 && dir[1] < .62+.2*dir[2] {
			continue
		}
		p := vec{0, .03, -.012}.Add(vec{dir[0] * .073, dir[1] * .087, dir[2] * .093})
		for range 4 {
			p = p.Sub(headNormal(p).Mul(headField(p)))
		}
		clump := int(h(1)*9)*40 + int(h(2)*40)
		wave, phase := .010+.012*float32(hash(clump, 11)), 6.28*float32(hash(clump, 12))
		length := .27 + .09*float32(hash(clump, 13)) + .05*h(5)
		part := mgl32.Clamp(dir[0]*6, -1, 1)
		if mgl32.Abs(part) < .5 {
			part = float32(math.Copysign(.5, float64(part)))
		}
		way := headNormal(p).Mul(.12 + .12*h(10)).Add(vec{part, -.15, -.35})
		first, step := uint32(len(m.Vertices)/12), length/parts
		cover := .004 + .016*h(6)
		radius := .00026 + .00014*h(7)
		for k := range parts + 1 {
			t := float32(k) / parts
			way = way.Normalize().Add(vec{0, -.30 - .2*t, 0}).Add(vec{(h(8) - .5) * .06, 0, (h(9) - .5) * .06}).Normalize()
			axis := way
			side := axis.Cross(vec{0, 0, 1}).Normalize()
			up := axis.Cross(side)
			at := p.Add(vec{side[0], side[1], side[2]}.Mul(wave * t * float32(math.Sqrt(float64(t))) * float32(math.Sin(float64(15*t+phase))))).Add(up.Mul(wave * t * float32(math.Cos(float64(13*t+phase)))))
			r := radius * (1 - .7*t*t)
			for j := range 4 {
				js, jc := math.Sincos(float64(j) * math.Pi / 2)
				n := side.Mul(float32(jc)).Add(up.Mul(float32(js)))
				v := at.Add(n.Mul(r))
				m.Vertices = append(m.Vertices, v[0], v[1], v[2], n[0], n[1], n[2], t, float32(j)/4, axis[0], axis[1], axis[2], 1)
				if k > 0 {
					a, b := first+uint32(4*k+j), first+uint32(4*k+(j+1)%4)
					m.Indices = append(m.Indices, a-4, b-4, b, a-4, b, a)
				}
			}
			p = p.Add(way.Mul(step))
			if d := headField(p); d < cover*min(1, 4*t) {
				p = p.Add(headNormal(p).Mul(cover*min(1, 4*t) - d))
			}
		}
	}
	return m
}

func (s *set) style() (err error) {
	c := &s.heads
	for _, m := range []struct {
		to   *gfx.MeshID
		data *gfx.MeshData
	}{{&c.head, headMesh()}, {&c.hair, hairMesh(15000)}} {
		if *m.to, err = s.r.CreateMesh(m.data); err != nil {
			return err
		}
	}
	skin := gfx.MaterialParams{BaseColor: mgl32.Vec4{.56, .33, .23, 1}, Roughness: .5, Scatter: vec{.3, .12, .06}}
	if c.skin, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "skin", Params: skin}); err != nil {
		return err
	}
	for i := range 2 {
		for _, m := range []struct {
			to    *gfx.MaterialID
			color vec
		}{{&c.fair[i], vec{.50, .29, .12}}, {&c.dark[i], vec{.10, .042, .02}}} {
			d := gfx.MaterialDesc{Label: "hair", DoubleSided: true, Params: gfx.MaterialParams{BaseColor: m.color.Vec4(1), Roughness: .36}}
			d.Params.Optics.Strand = true
			d.Params.Optics.StrandShadow = float32(i)
			if *m.to, err = s.r.CreateMaterial(&d); err != nil {
				return err
			}
		}
	}
	return nil
}

func headStage(s *set, p *gfx.FramePacket, on bool) {
	c := &s.heads
	s.eye, s.at, s.fov = vec{.05, -.01, 1.02}, vec{0, -.055, 0}, .42
	daylight(p, 24, 27, 8)
	p.Sun.Color = vec{4.4, 3.9, 3.2}
	p.Environment.Exposure = .62
	add(p, s.m.Cube, s.ground, vec{.16, .17, .15}, vec{0, -1.6, 0}, vec{60, .1, 60})
	which := 0
	if on {
		which = 1
	}
	for i, x := range [2]float32{-.19, .19} {
		turn := mgl32.HomogRotate3DY([2]float32{.45, -.55}[i] + .15*float32(math.Sin(2*s.seconds)))
		where := mgl32.Translate3D(x, 0, 0).Mul4(turn)
		hair := [2]gfx.MaterialID{c.fair[which], c.dark[which]}[i]
		for k, in := range []gfx.Instance{{Mesh: c.head, Material: c.skin}, {Mesh: c.hair, Material: hair}} {
			in.Transform, in.Color, in.MotionID = where, mgl32.Vec4{1, 1, 1, 1}, uint64(10*i+k+1)
			p.Instances = append(p.Instances, in)
		}
		if on {
			p.HairVolumes = append(p.HairVolumes, gfx.HairVolume{Center: where.Mul4x1(mgl32.Vec4{0, -.08, -.02, 1}).Vec3(), Rotation: mgl32.Mat4ToQuat(turn), Radius: .26})
		}
	}
}
