// Package environment samples daylight, weather and camera tracks independently
// of the renderer and the game clock. Inputs are local hours and elapsed seconds.
package environment

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type vec = mgl32.Vec3

func WrapHour(h float64) float64    { return h - 24*math.Floor(h/24) }
func blend(a, b vec, t float32) vec { return a.Add(b.Sub(a).Mul(t)) }
func ease(t float32) float32        { t = max(0, min(1, t)); return t * t * (3 - 2*t) }

type Daylight struct {
	Key                                                   gfx.DirectionalLight
	Sky                                                   gfx.Sky
	Night, Lamps, Mist, Rain, Wet, Sun, Exposure, Ambient float32
	Clouds                                                mgl32.Vec2
}

// At models a west-facing view. The sun crosses the scene
// from behind the camera and sets over the water. At the horizon the
// directional source fades to zero before the moon takes over.
func At(hour float64) Daylight {
	angle := (WrapHour(hour) - 6) * math.Pi / 12
	ss, cc := math.Sincos(angle)
	s, c := float32(ss), float32(cc)
	day := ease((s + .18) / .61)
	twilight := ease((s+.24)/.32) * (1 - ease((s-.08)/.39))
	night := 1 - ease((s+.19)/.32)
	lamps := 1 - ease((s-.155)/.235)
	high := ease((s - .04) / .68)
	dawn := ease(.5 + .65*c)
	// Keep the first light cool and bring back the amber sunset.
	rose := blend(vec{.95, .395, .202}, vec{1, .502, .368}, dawn)
	sky := gfx.Sky{
		Zenith:  blend(vec{.005, .014, .044}, vec{.061, .247, .632}, day).Add(vec{.015, .022, .045}.Mul(twilight)),
		Horizon: blend(vec{.033, .066, .133}, vec{.646, .81, 1.02}, day).Add(rose.Mul(.69 * twilight)),
		Ground:  blend(vec{.012, .019, .035}, vec{.169, .19, .194}, day),
	}
	source := vec{.16*c + .48*s, .875 * s, .987*c - .078*s}.Normalize()
	lux := ease(s / .16)
	key := blend(vec{1.74, .652, .257}, vec{3.62, 3.38, 2.94}, high).Mul(lux)
	if s < 0 {
		source = vec{.19*c - .25*s, -.78 * s, .98*c - .14*s}.Normalize()
		key = vec{.083, .129, .247}.Mul(ease(-s / .32))
	}
	// A short evening shower and a lighter shower before dawn. Water
	// remains on the cobbles after the last drops have stopped.
	rain := ease((.38-s)/.22) * ease((s+.29)/.25) * (.86 - .42*dawn)
	// Dry over several hours after sunrise, accumulate only once
	// the evening shower starts, and drain slowly through the night.
	wet := dawn*(1-ease((s-.18)/.43)) + (1-dawn)*ease((.38-s)/.23)
	wet *= 1 - .28*ease((-s-.27)/.67)
	return Daylight{
		Key: gfx.DirectionalLight{Direction: source.Mul(-1), Color: key, Angle: .017 + .012*(1-high), Shadows: true, ShadowDistance: 56},
		Sky: sky, Night: night, Lamps: lamps, Sun: high,
		Mist: .00135 + .0042*twilight + .0019*night + .0018*twilight*dawn,
		Rain: rain, Wet: wet, Exposure: .616 + .151*(1-high) + .228*night, Ambient: .69 + .20*high,
		Clouds: mgl32.Vec2{632 * s, 295 * c},
	}
}

// Illuminate writes the celestial lighting, fog and cloud state. Clear is a
// transition from the local weather (0) to a bright clearing (1).
func Illuminate(p *gfx.FramePacket, hour float64, clear float32) Daylight {
	d := At(hour)
	e := &p.Environment
	p.Sun = d.Key
	p.Sun.Color = p.Sun.Color.Mul(1 + .18*clear*d.Sun)
	e.Intensity, e.Exposure, e.Sky = d.Ambient, d.Exposure, d.Sky
	e.Daylight = gfx.Daylight{SunRadius: .017 + .003*d.Night, Haze: .00124 + .00093*(1-d.Sun), Start: 20, Night: d.Night, StarAngle: float32(hour * math.Pi / 12)}
	e.Fog.Color = blend(d.Sky.Horizon.Mul(.51), vec{.029, .055, .124}, d.Night)
	e.Fog.Density = d.Mist * (1 - .33*clear)
	e.Fog.GroundBounce = vec{.055, .047, .039}
	e.Fog.Sun = .041
	e.Bloom = .032 + .028*d.Lamps
	e.Clouds.Offset = d.Clouds
	e.Clouds.Coverage = .277 + .123*d.Rain + .043*d.Sun - .087*d.Night
	e.Clouds.Density = .0028 + .0038*d.Rain
	e.Clouds.ShadowStrength = .37 * d.Sun
	return d
}
