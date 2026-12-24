package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
)

// clothSolver does the work of cloth_compute.wgsl on the processor, step by
// step. It serves devices without compute shaders and
// ClothDesc.Processor.
type clothSolver struct {
	t                  *clothTopology
	x, prior, v        []mgl32.Vec3
	push, begin, apart []mgl32.Vec3
	soft               float32 // one over the square of a step
	cells              map[[3]int32][]uint32
	shown, normals     []mgl32.Vec3
	from, now          [clothBodies]clothPose
}

// clothSlack is how much softer a thread is when it is pushed together. It
// buckles between two points, where the mesh can not show it, instead of
// folding the mesh at every row (Choi and Ko, "Stable but Responsive Cloth",
// 2002).
const clothSlack = 400

type clothPose struct {
	at   mgl32.Vec3
	turn mgl32.Quat
}

func newClothSolver(t *clothTopology, h float32) *clothSolver {
	n := len(t.particles)
	s := &clothSolver{t: t, soft: 1 / (h * h)}
	for _, p := range []*[]mgl32.Vec3{&s.x, &s.prior, &s.v, &s.push, &s.begin, &s.apart, &s.shown, &s.normals} {
		*p = make([]mgl32.Vec3, n)
	}
	return s
}

func (s *clothSolver) reset(start mgl32.Mat4) {
	for i, p := range s.t.particles {
		x := start.Mul4x1(p.rest.Vec4(1)).Vec3()
		s.x[i], s.prior[i], s.begin[i], s.v[i], s.push[i] = x, x, x, mgl32.Vec3{}, mgl32.Vec3{}
	}
}

func mixVec(a, b mgl32.Vec3, t float32) mgl32.Vec3 { return a.Mul(1 - t).Add(b.Mul(t)) }

func (s *clothSolver) held(c *gpuClothParams, i int, t float32) mgl32.Vec3 {
	p, h := s.t.particles[i].rest.Vec4(1), &c.Holds[s.t.particles[i].hold]
	a := mgl32.Vec3{h.Rows[0].Dot(p), h.Rows[1].Dot(p), h.Rows[2].Dot(p)}
	b := mgl32.Vec3{h.RowsNow[0].Dot(p), h.RowsNow[1].Dot(p), h.RowsNow[2].Dot(p)}
	return mixVec(a, b, t)
}

func sin32(x float32) float32 { return float32(math.Sin(float64(x))) }

func clothAir(c *gpuClothParams, p mgl32.Vec3, t float32) mgl32.Vec3 {
	phase := c.Phase.Mul(1 - t).Add(c.PhaseNow.Mul(t))
	k := sin32(p.Dot(mgl32.Vec3{1.3, .7, 1.1}) - phase[0])
	l := sin32(p.Dot(mgl32.Vec3{-2.9, 2.3, 3.7}) - phase[1])
	m := sin32(p.Dot(mgl32.Vec3{7.1, 5.3, -6.1}) - phase[2])
	w, gust := c.Wind.Vec3(), c.Air[2]
	side := w.Cross(mgl32.Vec3{0, 1, 0})
	v := w.Mul(1 + gust*(.55*k+.3*l)).Add(side.Mul((.1 + .45*gust) * (.5*l + .35*m + .3*k)))
	v[1] += w.Len() * (.06 + .25*gust) * (.6*m + .4*l)
	return v
}

func decay(x float32) float32 { return 1 - float32(math.Exp(float64(-x))) }

func (s *clothSolver) normal(x []mgl32.Vec3, i int) mgl32.Vec3 {
	p := &s.t.particles[i]
	var n mgl32.Vec3
	for _, r := range s.t.ring[p.first : p.first+p.ring] {
		n = n.Add(x[r[0]].Sub(x[i]).Cross(x[r[1]].Sub(x[i])))
	}
	if l := n.Len(); l > 1e-15 {
		return n.Mul(1 / l)
	}
	return mgl32.Vec3{}
}

func (s *clothSolver) tick(c *gpuClothParams, steps []gpuClothStep, folds bool) {
	dt, h := c.Wind[3], c.Gravity[3]
	copy(s.begin, s.x)
	for i := range s.x {
		n := s.normal(s.x, i)
		rel := clothAir(c, s.x[i], steps[0].ToTime).Sub(s.v[i])
		across := rel.Dot(n)
		along := rel.Sub(n.Mul(across))
		s.push[i] = n.Mul(across * decay(c.Air[0]*mgl32.Abs(across)*dt)).Add(along.Mul(decay(c.Air[1] * rel.Len() * dt))).Mul(1 / c.Contact[3])
	}
	for _, step := range steps {
		copy(s.prior, s.x)
		for i := range s.x {
			if s.t.particles[i].hold != noParticle {
				s.x[i] = s.held(c, i, step.ToTime)
				continue
			}
			move := s.v[i].Add(c.Gravity.Vec3()).Add(s.push[i]).Mul(c.Air[3] * h)
			s.x[i] = s.x[i].Add(move.Mul(min(1, c.Contact[2]/max(move.Len(), 1e-20))))
		}
		for _, k := range s.t.constraints {
			d := s.x[k.b].Sub(s.x[k.a])
			l, wa, wb := d.Len(), s.t.particles[k.a].inverseMass, s.t.particles[k.b].inverseMass
			if l < 1e-9 {
				continue
			}
			soft := k.soft * s.soft
			if l < k.rest {
				soft *= clothSlack
			}
			d = d.Mul((l - k.rest) / ((wa + wb + soft) * l))
			s.x[k.a] = s.x[k.a].Add(d.Mul(wa))
			s.x[k.b] = s.x[k.b].Sub(d.Mul(wb))
		}
		for k := range s.t.bends {
			b := &s.t.bends[k]
			var sum mgl32.Vec3
			var w float32
			for i, p := range b.corner {
				sum = sum.Add(s.x[p].Mul(b.weight[i]))
				w += s.t.particles[p].inverseMass * b.weight[i] * b.weight[i]
			}
			l := sum.Len()
			if l < 1e-9 {
				continue
			}
			sum = sum.Mul((l - b.rest) / ((w + b.soft*s.soft) * l))
			for i, p := range b.corner {
				s.x[p] = s.x[p].Sub(sum.Mul(s.t.particles[p].inverseMass * b.weight[i]))
			}
		}
		if folds {
			s.part(c)
		}
		s.finish(c, step)
	}
}

func bodyPose(b *gpuClothCollider, t float32) clothPose {
	q := b.Turn.Mul(1 - t).Add(b.TurnNow.Mul(t))
	return clothPose{mixVec(b.At.Vec3(), b.AtNow.Vec3(), t), mgl32.Quat{W: q[3], V: q.Vec3()}.Normalize()}
}

func (s *clothSolver) finish(c *gpuClothParams, step gpuClothStep) {
	bodies := c.Colliders[:c.Counts[2]]
	for k := range bodies {
		s.from[k], s.now[k] = bodyPose(&bodies[k], step.FromTime), bodyPose(&bodies[k], step.ToTime)
	}
	for i := range s.x {
		q := &s.t.particles[i]
		p := s.x[i]
		if q.inverseMass > 0 {
			if q.pin != noParticle {
				o := s.x[q.pin]
				d := p.Sub(o)
				p = o.Add(d.Mul(min(1, q.leash/max(d.Len(), 1e-20))))
			}
			for k := range bodies {
				p = s.collide(p, s.prior[i], &bodies[k], &s.from[k], &s.now[k], c.Contact[0])
			}
			s.x[i] = p
		}
		s.v[i] = p.Sub(s.prior[i]).Mul(1 / c.Gravity[3])
	}
}

func (s *clothSolver) collide(p, prior mgl32.Vec3, b *gpuClothCollider, from, now *clothPose, thick float32) mgl32.Vec3 {
	reach := b.At[3] + thick
	q := now.turn.Conjugate().Rotate(p.Sub(now.at))
	var out mgl32.Vec3
	for k := range q {
		out[k] = q[k] - min(max(q[k], -b.Half[k]), b.Half[k])
	}
	var depth float32
	if l := out.Len(); l > 0 {
		if l >= reach {
			return p
		}
		out, depth = out.Mul(1/l), reach-l
	} else {
		side, least := 0, float32(math.MaxFloat32)
		for k := range q {
			if gap := b.Half[k] - mgl32.Abs(q[k]); gap < least {
				side, least = k, gap
			}
		}
		out[side] = 1
		if q[side] < 0 {
			out[side] = -1
		}
		depth = least + reach
	}
	n := now.turn.Rotate(out)
	p = p.Add(n.Mul(depth))
	slip := p.Sub(prior).Sub(now.at.Add(now.turn.Rotate(q)).Sub(from.at).Sub(from.turn.Rotate(q)))
	slip = slip.Sub(n.Mul(slip.Dot(n)))
	return p.Sub(slip.Mul(min(1, b.Half[3]*depth/max(slip.Len(), 1e-20))))
}

func (s *clothSolver) part(c *gpuClothParams) {
	d := c.Contact[1]
	cell := func(p mgl32.Vec3) (k [3]int32) {
		for i := range k {
			k[i] = int32(math.Floor(float64(p[i] / d)))
		}
		return k
	}
	if s.cells == nil {
		s.cells = make(map[[3]int32][]uint32)
	}
	clear(s.cells)
	for i, p := range s.x {
		k := cell(p)
		s.cells[k] = append(s.cells[k], uint32(i))
	}
	for i, p := range s.x {
		var sum mgl32.Vec3
		var hits float32
		q := &s.t.particles[i]
		home := cell(p)
		for n := int32(0); q.inverseMass > 0 && n < 27; n++ {
			for _, j := range s.cells[[3]int32{home[0] + n%3 - 1, home[1] + n/3%3 - 1, home[2] + n/9 - 1}] {
				if int(j) == i {
					continue
				}
				o := &s.t.particles[j]
				way := p.Sub(s.x[j])
				l := way.Len()
				if l >= d || l < 1e-9 {
					continue
				}
				gap := min(d, q.rest.Sub(o.rest).Len()) - l
				if gap <= 0 {
					continue
				}
				way = way.Mul(1 / l)
				slip := p.Sub(s.prior[i]).Sub(s.x[j].Sub(s.prior[j]))
				slip = slip.Sub(way.Mul(slip.Dot(way)))
				sum = sum.Add(way.Mul(gap).Sub(slip.Mul(min(.5, .3*gap/max(slip.Len(), 1e-20)))).Mul(q.inverseMass / (q.inverseMass + o.inverseMass)))
				hits++
			}
		}
		s.apart[i] = sum.Mul(1 / max(1, hits))
	}
	for i := range s.x {
		s.x[i] = s.x[i].Add(s.apart[i])
	}
}

// shape writes the drawn vertices over data, keeping the texture coordinates.
func (s *clothSolver) shape(c *gpuClothParams, data []byte) {
	anchor, ahead := c.Anchor.Vec3(), c.Anchor[3]
	for i, p := range s.x {
		if s.t.particles[i].hold != noParticle {
			p = s.held(c, i, 1)
		} else {
			p = p.Add(p.Sub(s.begin[i]).Mul(ahead))
		}
		s.shown[i] = p.Sub(anchor)
	}
	for i := range s.shown {
		if s.normals[i] = s.normal(s.shown, i); s.normals[i] == (mgl32.Vec3{}) {
			s.normals[i] = mgl32.Vec3{0, 1, 0}
		}
	}
	for k, v := range s.t.vertices {
		p, n := s.shown[v.particle], s.normals[v.particle]
		t := s.shown[v.b].Sub(p).Mul(v.u).Add(s.shown[v.c].Sub(p).Mul(v.v))
		t = t.Sub(n.Mul(n.Dot(t)))
		if t.LenSqr() <= 1e-20 {
			t = n.Cross(mgl32.Vec3{1, 0, 0})
			if mgl32.Abs(n[0]) > .7 {
				t = n.Cross(mgl32.Vec3{0, 0, 1})
			}
		}
		t = t.Normalize()
		out := data[k*meshVertexStride:]
		putFloats(out, p[:])
		putFloats(out[12:], n[:])
		putFloats(out[32:], []float32{t[0], t[1], t[2], v.hand})
	}
}
