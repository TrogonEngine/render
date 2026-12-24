package render

import (
	"fmt"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"math"
)

func fillClimate(f *gpuFrame, c gfx.Climate) {
	f.Climate = mgl32.Vec4{c.Wetness, c.Snow, c.Puddles, c.Seconds}
	f.Immersion = c.Absorption.Vec4(c.Submerged)
	f.WaterTint = c.Inscatter.Vec4(c.WaterLevel)
	f.WaterLight = mgl32.Vec4{c.Caustics, min(1, max(0, c.Rain))}
	if c.Puddles > 0 && c.Submerged == 0 && c.PuddleReflections > 0 {
		f.WaterLight[2] = min(1, c.PuddleReflections)
	}
}

// WeatherCycle is persistent simulation state. One Advance applies a
// piecewise-constant forecast. Apply once to each fresh view packet.
type WeatherCycle struct{ Wetness, Snow, Puddles float32 }
type Forecast struct {
	Hour, Storm, Rain, Snow, Temperature float32
	Wind                                 mgl32.Vec2
	Seconds                              float64
}

func (w *WeatherCycle) Advance(dt float32, x Forecast) error {
	if !(dt >= 0 && dt <= 3600 && x.Hour >= 0 && x.Hour <= 24 && min(x.Storm, x.Rain, x.Snow) >= 0 && max(x.Storm, x.Rain, x.Snow) <= 1 && math.Abs(x.Seconds) < 1e15 && finite(x.Temperature, x.Wind[0], x.Wind[1])) {
		return fmt.Errorf("render: invalid forecast")
	}
	melt := min(w.Snow, max(0, x.Temperature)*dt*.0015)
	w.Snow = min(1, w.Snow-melt+dt*x.Snow*.06)
	dry := (.003 + .0004*max(0, x.Temperature) + .001*x.Wind.Len()) * (1 - x.Rain)
	w.Wetness = min(1, max(0, w.Wetness+dt*(.23*x.Rain-dry)+melt))
	w.Puddles = min(1, max(0, w.Puddles+dt*(max(0, w.Wetness-.55)*.18*x.Rain-.5*dry)+melt*.5))
	return nil
}
func (w WeatherCycle) Apply(p *gfx.FramePacket, x Forecast, origin [2]float64, sea float32) {
	a := float64(x.Hour-6) * math.Pi / 12
	s, c := math.Sincos(a)
	daylight := max(float32(0), min(1, float32(s)*3+.12))
	light := daylight * (1 - .85*x.Storm)
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{float32(c), -float32(s), .32}.Normalize(), Color: mgl32.Vec3{1, .33 + .63*daylight, .17 + .72*daylight}.Mul(3 * light), Shadows: light > 0, Angle: .009 + .08*x.Storm}
	env := &p.Environment
	env.Wind = gfx.Wind{Velocity: x.Wind, Gust: x.Storm, Seconds: float32(math.Remainder(x.Seconds, 4096)), Offset: mgl32.Vec2{float32(origin[0]), float32(origin[1])}}
	sky := CoastalAtmosphere(sea, 100)
	sky.Sky.Zenith = sky.Sky.Zenith.Mul(light + .014)
	sky.Sky.Horizon = sky.Sky.Horizon.Mul(light + .025).Add(mgl32.Vec3{.62, .15, .035}.Mul((1 - daylight) * daylight * 3))
	sky.Sky.Ground = sky.Sky.Ground.Mul(light + .012)
	sky.Clouds.Coverage = .18 + .78*x.Storm
	sky.Clouds.Density = .003 + .025*x.Storm
	sky.Clouds.ShadowStrength = .23 + .72*x.Storm
	sky.Fog.Density = .002 + .034*x.Storm
	sky.Fog.Color = sky.Sky.Horizon
	sky.Apply(env, AtmosphereFrame{Origin: origin, Seconds: x.Seconds})
	env.Exposure = 1 / (.32 + light)
	env.Climate = gfx.Climate{Rain: x.Rain, Snow: w.Snow, Wetness: w.Wetness, Puddles: w.Puddles, Seconds: env.Wind.Seconds}
	if x.Rain+x.Snow == 0 || len(p.Views) == 0 {
		return
	}
	eye := p.Views[0].View.Inv().Col(3).Vec3()
	for i, strength := range []float32{x.Rain, x.Snow} {
		if strength <= 0 {
			continue
		}
		e := gfx.GPUEmitter{Count: 256, Lifetime: 60, Seed: 137 + uint32(i)*41, Significance: strength, Origin: eye.Add(mgl32.Vec3{0, 4, 0}), Spread: mgl32.Vec3{5, .1, 5}, Velocity: mgl32.Vec3{x.Wind[0] * .18, -8, x.Wind[1] * .18}, Start: mgl32.Vec2{.008, .008}, Color: mgl32.Vec4{.52, .69, .85, .7}, DepthCollision: true, TrailSeconds: .016}
		if i == 1 {
			e.Start = mgl32.Vec2{.035, .035}
			e.TrailSeconds = 0
			e.Velocity[1] = -2
			e.Lifetime = 240
			e.Jitter = mgl32.Vec3{.3, .15, .3}
			e.Color = mgl32.Vec4{1, 1, 1, 1}
		}
		e.End = e.Start
		p.GPUEmitters = append(p.GPUEmitters, e)
	}
}
