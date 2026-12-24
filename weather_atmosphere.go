package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Atmosphere is a reusable outdoor lighting profile. Fog.BaseHeight is
// ground-relative unless WorldFogHeight is set. Clouds always use world Y.
// The zero profile disables the atmospheric effects.
type Atmosphere struct {
	Sky            gfx.Sky
	Daylight       gfx.Daylight
	Fog            gfx.VolumetricFog
	Clouds         gfx.CloudLayer
	FogDrift       float32 // fraction of prevailing wind velocity
	WorldFogHeight bool    // keep the mist at a fixed elevation, e.g. sea level
}

// HumidAtmosphere provides daylight, low mist and a drifting cloud layer.
// Set cloudBase to the world-space elevation of the bottom of the bank.
func HumidAtmosphere(cloudBase float32) Atmosphere {
	return Atmosphere{
		Sky:      gfx.Sky{Zenith: mgl32.Vec3{.055, .28, .65}, Horizon: mgl32.Vec3{.17, .48, .64}, Ground: mgl32.Vec3{.055, .11, .087}},
		Daylight: gfx.Daylight{SunRadius: .033, Haze: .00076, Start: 48, Distance: 1740},
		Fog:      gfx.VolumetricFog{Density: .008, Color: mgl32.Vec3{.083, .213, .235}, BaseHeight: 10, Falloff: .052, Start: 5, Distance: 165, Sun: .047, Anisotropy: .58, NoiseScale: .032, Variation: .86, Steps: 14},
		Clouds:   gfx.CloudLayer{BaseHeight: cloudBase, Thickness: 113, Density: .005, Coverage: .31, Scale: 123, Distance: 1850, Steps: 16},
		FogDrift: .14,
	}
}

// CoastalAtmosphere places a thin drifting mist above a body of water.
// Both waterLevel and cloudBase are absolute elevations in metres.
// GroundHeight can change as the camera crosses the shoreline.
func CoastalAtmosphere(waterLevel, cloudBase float32) Atmosphere {
	a := HumidAtmosphere(cloudBase)
	a.WorldFogHeight = true
	a.FogDrift = .32
	a.Daylight.Haze = .00058
	a.Daylight.Start = 68
	a.Fog = gfx.VolumetricFog{
		BaseHeight: waterLevel + 1.6, Falloff: .24, Density: .009,
		Color: mgl32.Vec3{.21, .35, .41}, Start: 4.6, Distance: 195,
		NoiseScale: .047, Variation: .78, Sun: .054, Anisotropy: .51, Steps: 18,
		GroundBounce: mgl32.Vec3{.04, .115, .13},
		SunShafts:    mgl32.Vec3{1.65, 1.32, .92},
	}
	return a
}

// AtmosphereFrame contains the world inputs for one frame. Origin is
// the absolute XZ position corresponding to packet XZ (0,0).
type AtmosphereFrame struct {
	Origin                  [2]float64
	GroundHeight            float32
	Seconds                 float64
	NoFog, NoClouds, NoHaze bool
}

// Apply sets only atmospheric fields. Set Environment.Wind first. Compute
// drift from absolute time without accumulating frame-to-frame rounding.
func (a Atmosphere) Apply(env *gfx.Environment, frame AtmosphereFrame) {
	env.Sky, env.Daylight = a.Sky, a.Daylight
	env.Fog, env.Clouds = a.Fog, a.Clouds
	if frame.NoHaze {
		env.Daylight.Haze = 0
	}
	if frame.NoFog {
		env.Fog = gfx.VolumetricFog{}
	}
	if frame.NoClouds {
		env.Clouds = gfx.CloudLayer{}
	}
	fog, bank := &env.Fog, &env.Clouds
	scale := bank.Scale
	if scale <= 0 {
		scale = defaultCloudScale
	}
	if fog.Density > 0 && !a.WorldFogHeight {
		fog.BaseHeight += frame.GroundHeight
	}
	for axis, origin := range frame.Origin {
		travel := frame.Seconds * float64(env.Wind.Velocity[axis])
		if bank.Density > 0 && bank.Thickness > 0 {
			bank.Offset[axis] = float32(math.Remainder(origin-travel+float64(bank.Offset[axis]), 1024*float64(scale)))
		}
		if fog.Density > 0 && fog.NoiseScale > 0 && fog.Variation > 0 {
			k := 2 * axis
			fog.Offset[k] = float32(math.Remainder(origin-travel*float64(a.FogDrift)+float64(fog.Offset[k]), 1024/float64(fog.NoiseScale)))
		}
	}
}

func fillDaylight(f *gpuFrame, env *gfx.Environment) {
	d := env.Daylight
	f.Daylight = mgl32.Vec4{max(0, d.Haze), max(0, d.Start), max(0, d.Distance), min(.5, max(0, d.SunRadius))}
	if env.IBL != nil || env.Sky == (gfx.Sky{}) {
		f.Daylight[3] = 0
	}
	f.Horizon = env.Sky.Horizon.Vec4(0)
	f.Zenith = env.Sky.Zenith.Vec4(0)
	f.SkyGround = env.Sky.Ground.Vec4(0)
	if f.Daylight[3] > 0 && d.Night > 0 {
		f.Horizon[3] = min(d.Night, 1)
		f.Zenith[3] = d.StarAngle
	}
}
