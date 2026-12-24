package render

import (
	"fmt"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"math"
)

// WaterNode defines the centre, half width and still-water elevation of
// a river cross section. Repeat a wide section at one level to form a lake.
// The last cross section meets the ocean at OceanFrame.Center.Y.
type WaterNode struct {
	Center       mgl32.Vec2
	Width, Level float32
}

// Wake is a moving source of a Kelvin-like wedge, or an expanding ring
// for a stationary impact. Position is the object's current packet XZ.
type Wake struct {
	Position, Velocity     mgl32.Vec2
	Radius, Amplitude, Age float32
}

const maxWakes = 32

func (f OceanFrame) validate() error {
	if !(f.Calm >= 0 && f.Calm <= 1) || len(f.Channel) == 1 || len(f.Channel) > 256 || len(f.Wakes) > maxWakes || !(math.Abs(f.Seconds) < 1e15) || !finite(f.Center[:]...) {
		return fmt.Errorf("render: invalid ocean frame")
	}
	for i, n := range f.Channel {
		if !finite(n.Center[0], n.Center[1], n.Width, n.Level) || n.Width < .01 || i > 0 && n.Center.Sub(f.Channel[i-1].Center).Len() < .01 {
			return fmt.Errorf("render: invalid water section %d", i)
		}
	}
	if len(f.Channel) > 0 && f.Channel[len(f.Channel)-1].Level != f.Center[1] {
		return fmt.Errorf("render: channel must meet sea level")
	}
	for _, w := range f.Wakes {
		if !finite(w.Position[0], w.Position[1], w.Velocity[0], w.Velocity[1], w.Radius, w.Amplitude, w.Age) || w.Radius < .01 || w.Age < 0 || w.Age > 3600 || mgl32.Abs(w.Amplitude) > 5 {
			return fmt.Errorf("render: invalid wake")
		}
	}
	return nil
}

// Surface returns the continuous channel level including local interactions,
// excluding wind swell. Use it for object buoyancy and water entry.
func (f OceanFrame) Surface(x, z float32) float32 {
	height, _ := f.surface(x, z)
	return height
}

// Preserve the wave envelope as a measure of local turbulence. Opposite
// displacements can cancel in height while leaving churn behind the hull.
func (f OceanFrame) surface(x, z float32) (float32, float32) {
	pos := mgl32.Vec2{x, z}
	y := f.Center[1]
	var sum, weight, inside, churn float32
	for i := 1; i < len(f.Channel); i++ {
		a, b := f.Channel[i-1], f.Channel[i]
		axis := b.Center.Sub(a.Center)
		t := min(1, max(0, pos.Sub(a.Center).Dot(axis)/axis.LenSqr()))
		d := pos.Sub(a.Center.Add(axis.Mul(t))).Len() / (a.Width + t*(b.Width-a.Width))
		if d >= 1 {
			continue
		}
		h := min(1, (1-d)*3)
		h = h * h * (3 - 2*h)
		influence := h / (.001 + d*d)
		sum += influence * (a.Level + t*(b.Level-a.Level))
		weight += influence
		inside = max(inside, h)
	}
	if weight > 0 {
		y += (sum/weight - y) * inside
	}
	if f.Water != nil {
		if top, depth, _, ok := f.Water.Sample(x, z); ok {
			y = top
			if depth == 0 {
				y -= .02
			}
		}
	}
	for _, w := range f.Wakes {
		v := pos.Sub(w.Position)
		speed := w.Velocity.Len()
		var offset float32
		fade := w.Age * .9
		if speed > .1 {
			behind := -v.Dot(w.Velocity) / speed
			if behind < 0 || behind > speed*w.Age+2*w.Radius {
				continue
			}
			offset = float32(math.Sqrt(float64(max(0, v.LenSqr()-behind*behind)))) - .35*behind
			fade = behind / (4*w.Radius + speed)
		} else {
			offset = v.Len() - 1.4*w.Age
		}
		q := offset / w.Radius
		if mgl32.Abs(q) < 4 {
			envelope := math.Exp(float64(-q*q - fade))
			y += w.Amplitude * float32(math.Cos(float64(4*q))*envelope)
			steepness := w.Amplitude * float32(envelope) / w.Radius
			churn += steepness * steepness
		}
	}
	return y, churn
}

// Immerse blends through the local waterline over 20 cm. Call after
// WeatherCycle.Apply for the primary view. The seabed masks dry banks.
func (f OceanFrame) Immerse(p *gfx.FramePacket, eye mgl32.Vec3) {
	f.immerse(p, eye, f.Surface(eye[0], eye[2]))
}

func (f OceanFrame) immerse(p *gfx.FramePacket, eye mgl32.Vec3, level float32) {
	a := max(0, min(1, .5+(level-eye[1])*5))
	dry := f.Bed != nil && f.Bed(eye[0], eye[2]) >= level
	if f.Water != nil {
		if _, depth, _, ok := f.Water.Sample(eye[0], eye[2]); ok {
			dry = depth == 0
		}
	}
	if dry {
		a = 0
	}
	c := &p.Environment.Climate
	c.Submerged = a * a * (3 - 2*a)
	c.WaterLevel = level
	c.Seconds = float32(math.Remainder(f.Seconds, 4096))
	c.Absorption = mgl32.Vec3{.38, .12, .062}
	c.Inscatter = mgl32.Vec3{.007, .085, .12}
	c.Caustics = .55
}
