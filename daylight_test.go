package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestAtmosphereFrame(t *testing.T) {
	profile := HumidAtmosphere(700)
	original := profile
	w := gfx.Wind{Velocity: mgl32.Vec2{-3, 7}}
	env := gfx.Environment{Wind: w, NoAO: true, Exposure: 1.5}
	f := AtmosphereFrame{Origin: [2]float64{180, -520}, GroundHeight: 256, Seconds: 4}
	profile.Apply(&env, f)
	if env.Wind != w || !env.NoAO || env.Exposure != 1.5 || env.Clouds.BaseHeight != 700 || env.Fog.BaseHeight != 266 {
		t.Fatal("unrelated fields or layer heights changed")
	}
	if env.Clouds.Offset != (mgl32.Vec2{192, -548}) || env.Fog.Offset != (mgl32.Vec3{181.68, 0, -523.92}) {
		t.Fatal("incorrect drift", env.Clouds.Offset, env.Fog.Offset)
	}
	first := env
	profile.Apply(&env, f)
	if profile != original || env != first {
		t.Fatal("repeated application accumulated displacement")
	}
	f.NoFog = true
	profile.Apply(&env, f)
	if env.Fog != (gfx.VolumetricFog{}) || env.Clouds != first.Clouds {
		t.Fatal("fog toggle affected clouds")
	}
	f.NoFog, f.NoClouds = false, true
	profile.Apply(&env, f)
	if env.Fog != first.Fog || env.Clouds != (gfx.CloudLayer{}) {
		t.Fatal("cloud toggle affected fog")
	}
	Atmosphere{}.Apply(&env, f)
	if env != (gfx.Environment{Wind: w, NoAO: true, Exposure: 1.5}) {
		t.Fatal("stale atmosphere")
	}
}

func TestAtmosphereOrigin(t *testing.T) {
	a := HumidAtmosphere(800)
	a.Fog.NoiseScale = 1.0 / 32
	a.Clouds.Scale = 128
	var env gfx.Environment
	for _, axis := range []int{0, 1} {
		f := AtmosphereFrame{}
		f.Origin[axis] = math.Ldexp(1, 33) + .625
		a.Apply(&env, f)
		if env.Clouds.Offset[axis] != .625 || env.Fog.Offset[axis*2] != .625 {
			t.Fatal("lost sub-metre detail", axis)
		}
		f.Origin[axis] -= 64
		a.Apply(&env, f)
		if env.Clouds.Offset[axis]+64 != .625 || env.Fog.Offset[axis*2]+64 != .625 {
			t.Fatal("rebase moved weather", axis)
		}
	}
}

func TestCoastalAtmosphere(t *testing.T) {
	profile := CoastalAtmosphere(15, 1100)
	var e gfx.Environment
	profile.Apply(&e, AtmosphereFrame{GroundHeight: -20})
	ref := e
	profile.Apply(&e, AtmosphereFrame{GroundHeight: 53})
	if ref != e || e.Fog.BaseHeight != 16.6 || e.Fog.Density <= 0 || e.Daylight.Haze <= 0 {
		t.Fatal("sea mist followed terrain or disappeared", e.Fog)
	}
	profile.Apply(&e, AtmosphereFrame{NoHaze: true})
	if e.Fog != ref.Fog || e.Clouds != ref.Clouds || e.Daylight.Haze != 0 || e.Daylight.SunRadius != ref.Daylight.SunRadius {
		t.Fatal("haze toggle affected local atmosphere")
	}
	profile.Apply(&e, AtmosphereFrame{NoFog: true})
	if e.Fog != (gfx.VolumetricFog{}) || e.Daylight != ref.Daylight {
		t.Fatal("local mist toggle changed daylight")
	}
}

func TestProceduralNight(t *testing.T) {
	var f gpuFrame
	e := gfx.Environment{Sky: gfx.Sky{Zenith: mgl32.Vec3{.01, .02, .05}}, Daylight: gfx.Daylight{SunRadius: .02, Night: 1.34, StarAngle: 1.87}}
	fillDaylight(&f, &e)
	if f.Horizon[3] != 1 || f.Zenith != e.Sky.Zenith.Vec4(1.87) {
		t.Fatal("moon and stars", f.Horizon, f.Zenith)
	}
	e.Daylight.Night = .37
	fillDaylight(&f, &e)
	if f.Horizon[3] != .37 {
		t.Fatal("lost twilight blend")
	}
	e.Sky = gfx.Sky{}
	fillDaylight(&f, &e)
	if f.Horizon[3] != 0 || f.Zenith[3] != 0 || f.Daylight[3] != 0 {
		t.Fatal("stale night on a nonprocedural sky")
	}
}
