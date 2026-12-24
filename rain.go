package render

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// RainField is local, replayable precipitation for a bounded area. Use it
// with a manually supplied Climate in place of a camera's GPU rain emitter.
// Count is the drop budget at full intensity. Units are metres.
type RainField struct {
	Min, Max mgl32.Vec3
	Count    int
	Seed     uint64
}

// Append adds wind-aligned streaks and short-lived impact spray. Surface
// returns the top exposed elevation at packet coordinates (x,z), or nil
// selects the bottom of the field. This is a vertical shelter approximation,
// not swept collision. It can include moving surfaces such as umbrellas.
func (r RainField) Append(p *gfx.FramePacket, surface func(x, z float32) float32) error {
	return r.AppendStorms(p, surface, nil)
}

// AppendStorms draws sheltered rain and snow at each local intensity.
// Count is the budget per precipitation type. The packet rain rate is
// the background, and the packet snow value is accumulated ground cover.
func (r RainField) AppendStorms(p *gfx.FramePacket, surface func(x, z float32) float32, storms []Storm) error {
	if err := checkStorms(storms); err != nil {
		return err
	}
	if p == nil || r.Count < 0 || r.Count > 1<<20 {
		return fmt.Errorf("render: invalid rain packet or drop count")
	}
	c, wind := p.Environment.Climate, p.Environment.Wind.Velocity
	size := r.Max.Sub(r.Min)
	if !finite(size[0], size[1], size[2], c.Seconds, c.Rain, wind[0], wind[1]) ||
		min(size[0], size[1], size[2]) <= 0 || c.Rain < 0 || c.Rain > 1 {
		return fmt.Errorf("render: invalid rain bounds, intensity, clock or wind")
	}
	rate, flakes := c.Rain, float32(0)
	for _, s := range storms {
		rate = max(rate, s.Rain)
		flakes = max(flakes, s.Snow)
	}
	budget := int(float32(r.Count) * rate)
	start := len(p.Billboards)
	if flakes > 0 {
		rng := rand.New(rand.NewPCG(r.Seed, 83))
		for i := range int(float32(r.Count) * flakes) {
			speed := 1.1 + rng.Float32()*.8
			t := float64(c.Seconds)
			wrap := func(axis int, v float32) float32 {
				u := rng.Float64() + t*float64(v)/float64(size[axis])
				return r.Min[axis] + float32(u-math.Floor(u))*size[axis]
			}
			x, y, z := wrap(0, wind[0]*.4), wrap(1, -speed), wrap(2, wind[1]*.4)
			if (Forecast{}).At(x, z, storms).Snow*float32(r.Count) <= float32(i) {
				continue
			}
			if surface != nil {
				floor := surface(x, z)
				if !finite(floor) {
					p.Billboards = p.Billboards[:start]
					return fmt.Errorf("render: non-finite snow surface height")
				}
				if y <= floor {
					continue
				}
			}
			pos := mgl32.Vec3{x, y, z}
			p.Billboards = append(p.Billboards, gfx.Billboard{Position: pos, Center: pos, HalfSize: mgl32.Vec2{.024, .024}, Color: mgl32.Vec4{.94, .97, 1, .85}})
		}
	}
	if budget == 0 {
		return nil
	}
	const spray = .085
	rng := rand.New(rand.NewPCG(r.Seed, 73))
	for i := range budget {
		// Sampling in the same order on every frame keeps the first drops
		// stable when the rain gets heavier. The phase includes time below
		// the floor for the splash, independent of the shelter height.
		x, z := rng.Float32(), rng.Float32()
		speed := 5.8 + 3.1*rng.Float32()
		period := float64(size[1])/float64(speed) + spray
		phase := float64(c.Seconds)/period + float64(rng.Float32())
		lap := math.Floor(phase)
		y := r.Max[1] - float32((phase-lap)*period)*speed
		seed := rng.Float32()
		// Shift the start of each subsequent fall, including in still air.
		wrap := func(offset float64, span float32) float32 {
			return float32(offset-math.Floor(offset)) * span
		}
		travel := float64((r.Max[1] - y) * .48 / speed)
		px := r.Min[0] + wrap(float64(x)+.618034*lap+travel*float64(wind[0])/float64(size[0]), size[0])
		pz := r.Min[2] + wrap(float64(z)+.414214*lap+travel*float64(wind[1])/float64(size[2]), size[2])
		if len(storms) > 0 && (Forecast{Rain: c.Rain}).At(px, pz, storms).Rain*float32(r.Count) <= float32(i) {
			continue
		}
		floor := r.Min[1]
		if surface != nil {
			h := surface(px, pz)
			if !finite(h) {
				p.Billboards = p.Billboards[:start]
				return fmt.Errorf("render: non-finite rain surface height")
			}
			floor = max(floor, h)
		}
		if floor >= r.Max[1] {
			continue
		}
		b := gfx.Billboard{Seed: seed, Color: mgl32.Vec4{.61, .753, .91, .16 + .19*seed}}
		if y > floor {
			b.Up = mgl32.Vec3{-.48 * wind[0], speed, -.48 * wind[1]}.Normalize()
			half := min(.012*speed, (y-floor)/b.Up[1], (r.Max[1]-y)/b.Up[1])
			if half < .001 {
				continue
			}
			b.Position = mgl32.Vec3{px, y, pz}
			b.HalfSize = mgl32.Vec2{.003 + .003*seed, half}
		} else {
			t := (floor - y) / (speed * spray)
			if t >= 1 {
				continue
			}
			b.Color[3] *= 1 - t
			b.Up = mgl32.Vec3{seed*2 - 1, 1, x*2 - 1}.Normalize()
			b.Position = mgl32.Vec3{px, floor + .012 + .104*t*(1-t), pz}
			b.HalfSize = mgl32.Vec2{.006, .012}
		}
		b.Center = b.Position
		p.Billboards = append(p.Billboards, b)
	}
	return nil
}
