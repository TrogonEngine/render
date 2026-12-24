package surfaces

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Sweep describes a moving actor in packet XZ over one tick. Only include
// actors on the same floor as the plant.
type Sweep struct {
	From, To mgl32.Vec2
	Radius   float32
}

// Plant keeps the contact response of one leaf spray or grass tuft.
// Seed controls leaf drop order. Evergreen retains all leaves in winter.
type Plant struct {
	Rest      gfx.Instance
	Seed      uint32
	Evergreen bool
	Bend      StemBend
}

// Step resolves the closest point on each swept path so fast actors
// cannot jump through a plant between ticks.
func (p *Plant) Step(dt float32, actors []Sweep) {
	p.StepWithCurrent(dt, actors, mgl32.Vec2{}, 0)
}

// StepWithCurrent adds drag to the same spring as swept contact. Supply
// horizontal velocity in metres per second and the submerged fraction
// of the stem. A fully submerged stem reaches half load at 1 m/s.
func (p *Plant) StepWithCurrent(dt float32, actors []Sweep, velocity mgl32.Vec2, submerged float32) {
	root := mgl32.Vec2{p.Rest.Transform[12], p.Rest.Transform[14]}
	var target mgl32.Vec2
	var best float32
	for _, a := range actors {
		d := a.To.Sub(a.From)
		u := min(1, max(0, root.Sub(a.From).Dot(d)/max(1e-12, d.LenSqr())))
		away, w := footBend(root, []mgl32.Vec2{a.From.Add(d.Mul(u))}, a.Radius)
		if w > best {
			if w == 1 && d.LenSqr() > 1e-10 {
				away = d.Normalize()
			}
			best, target = w, away
		}
	}
	if speed2 := velocity.LenSqr(); speed2 > 0 && speed2 < math.MaxFloat32 && submerged > 0 {
		drag := speed2 * min(1, submerged)
		target = target.Add(velocity.Normalize().Mul((1 - best) * drag / (1 + drag)))
	}
	p.Bend.advance(dt, target)
}

// Append adds a bent, seasonally tinted copy. Year wraps at one, with
// spring, summer, autumn and winter starting at 0, .25, .5 and .75.
// Use separate instances for woody branches which should remain visible.
func (p *Plant) Append(packet *gfx.FramePacket, year float64, limit float32) {
	t := year - math.Floor(year)
	inst := p.Rest
	if !p.Evergreen {
		rank := hash(int(p.Seed), 37)
		if t < .14*rank || t >= .64+.14*rank {
			return
		}
		spring := float32(1 - smooth(t/.24))
		fall := float32(smooth((t - .44 - .06*rank) / .17))
		inst.Color[0] *= 1 + .42*spring + 1.6*fall
		inst.Color[1] *= 1 + .15*spring - .56*fall
		inst.Color[2] *= 1 - .35*spring - .82*fall
	} else {
		winter := float32(smooth((t-.6)/.18) * (1 - smooth((t-.87)/.13)))
		inst.Color[0] *= 1 - .17*winter
		inst.Color[1] *= 1 - .20*winter
	}
	inst.Transform = p.Bend.Transform(inst.Transform, limit)
	packet.Instances = append(packet.Instances, inst)
}
