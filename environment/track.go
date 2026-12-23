package environment

import (
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Shot is a camera transform at a time in seconds. A cut holds the previous
// key until this one. Cameras look down local -Z and support roll.
type Shot struct {
	Seconds  float32
	Eye      mgl32.Vec3
	Rotation mgl32.Quat
	Cut      bool
}
type Track []Shot

func (t Track) Validate() error {
	if len(t) < 1 || len(t) > 4096 || t[0].Seconds != 0 {
		return fmt.Errorf("camera needs 1–4096 keys starting at zero")
	}
	for i, k := range t {
		if !(k.Seconds >= 0 && k.Seconds <= 86400 && k.Eye.LenSqr() <= 1e12 && mgl32.Abs(k.Rotation.Len()-1) < .0001) || i > 0 && k.Seconds <= t[i-1].Seconds {
			return fmt.Errorf("invalid camera key %d", i+1)
		}
	}
	return nil
}

// Sample clamps outside the authored span. Call Validate once on load.
func (t Track) Sample(seconds float32) Shot {
	i, _ := slices.BinarySearchFunc(t, seconds, func(k Shot, x float32) int {
		if k.Seconds <= x {
			return -1
		}
		return 1
	})
	if i == 0 {
		return t[0]
	}
	a := t[i-1]
	if i == len(t) || t[i].Cut {
		return a
	}
	b := t[i]
	u := ease((seconds - a.Seconds) / (b.Seconds - a.Seconds))
	return Shot{Seconds: seconds, Eye: blend(a.Eye, b.Eye, u), Rotation: mgl32.QuatSlerp(a.Rotation, b.Rotation, u).Normalize()}
}

func (k Shot) View() mgl32.Mat4 {
	return k.Rotation.Conjugate().Mat4().Mul4(mgl32.Translate3D(-k.Eye[0], -k.Eye[1], -k.Eye[2]))
}

// Weather layers art direction over the astronomical cycle. Angles are
// radians, wind speed is in metres per second. Storms wet the surface and
// attenuate direct sun even at noon.
type Weather struct {
	Sky                                                  string
	WindSpeed, WindAngle, FogScale, Exposure, SunAzimuth float32
}

func (w Weather) Validate() error {
	switch w.Sky {
	case "cycle", "clear", "overcast", "rain":
	default:
		return fmt.Errorf("unknown weather %q", w.Sky)
	}
	if !(w.WindSpeed >= 0 && w.WindSpeed <= 40 && mgl32.Abs(w.WindAngle) <= 2*math.Pi && w.FogScale >= 0 && w.FogScale <= 8 && w.Exposure >= .1 && w.Exposure <= 4 && mgl32.Abs(w.SunAzimuth) <= 2*math.Pi) {
		return fmt.Errorf("invalid weather parameters")
	}
	return nil
}

func (w Weather) Wind(seconds float32) gfx.Wind {
	sn, cs := math.Sincos(float64(w.WindAngle))
	return gfx.Wind{Velocity: mgl32.Vec2{float32(cs), float32(sn)}.Mul(w.WindSpeed), Gust: min(.86, .12*w.WindSpeed), Seconds: seconds}
}

func (w Weather) Apply(p *gfx.FramePacket, hour float64, clear float32) Daylight {
	d := Illuminate(p, hour, clear)
	e := &p.Environment
	p.Sun.Direction = mgl32.Rotate3DY(w.SunAzimuth).Mul3x1(p.Sun.Direction)
	switch w.Sky {
	case "clear":
		d.Rain, d.Wet = 0, 0
		e.Clouds.Coverage, e.Clouds.ShadowStrength = .16, .06*d.Sun
		e.Fog.Density *= .65
	case "overcast", "rain":
		d.Rain, d.Wet = 0, 0
		if w.Sky == "rain" {
			d.Rain, d.Wet = .86, 1
		}
		e.Clouds.Coverage, e.Clouds.Density, e.Clouds.ShadowStrength = .83, .009, .13
		e.Sky.Zenith = blend(e.Sky.Zenith, e.Sky.Horizon.Mul(.58), .65)
		e.Fog.Density *= 1.4 + .56*d.Rain
		p.Sun.Color = p.Sun.Color.Mul(.44 - .21*d.Rain)
	}
	e.Fog.Density *= w.FogScale
	e.Exposure *= w.Exposure
	d.Key, d.Sky, d.Exposure, d.Mist = p.Sun, e.Sky, e.Exposure, e.Fog.Density
	return d
}
