package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// fillCamera starts with a cleared frame. A zero density skips the march
// without a pipeline change, including on a live fog toggle.
func fillFog(f *gpuFrame, fog gfx.VolumetricFog) {
	if !(fog.Density > 0) {
		return
	}
	end := fog.Distance
	if end == 0 {
		end = 200
	}
	start := max(fog.Start, 0)
	if !(end > start) {
		return
	}
	steps := fog.Steps
	if steps == 0 {
		steps = 12
	}
	f.FogColor = fog.Color.Vec4(fog.Density)
	f.FogLayer = mgl32.Vec4{fog.BaseHeight, max(0, fog.Falloff), start, end}
	f.FogLight = mgl32.Vec4{max(0, fog.Sun), max(-.9, min(.9, fog.Anisotropy)), max(0, min(1, fog.Variation)), float32(max(1, min(48, steps)))}
	f.FogNoise = fog.Offset.Vec4(max(0, fog.NoiseScale))
	f.FogBounce = fogRGB(fog.GroundBounce).Vec4(0)
}

func fogRGB(c mgl32.Vec3) mgl32.Vec3 {
	for i := range c {
		c[i] = max(0, c[i])
	}
	return c
}

func fillWeather(f *gpuFrame, w gfx.Wind, clouds gfx.CloudLayer) {
	paths := 0
	for _, tunnel := range w.Tunnels {
		axis := tunnel.End.Sub(tunnel.Start)
		length2 := axis.LenSqr()
		if !(length2 > 1e-5 && tunnel.Radius > 0) || tunnel.Speed == 0 {
			continue
		}
		flow := axis.Normalize().Mul(tunnel.Speed)
		f.WindPaths[paths] = mgl32.Vec4{tunnel.Start[0], tunnel.Start[1], tunnel.End[0], tunnel.End[1]}
		f.WindFlows[paths] = mgl32.Vec4{flow[0], flow[1], 1 / length2, 1 / (tunnel.Radius * tunnel.Radius)}
		paths++
	}
	if paths > 0 || w.Velocity.LenSqr() > 0 {
		f.Wind = mgl32.Vec4{w.Velocity[0], w.Velocity[1], min(1, max(0, w.Gust)), float32(paths)}
		f.WindPhase = mgl32.Vec4{w.Offset[0], w.Offset[1], w.Seconds, 1}
	}
	if clouds.Density > 0 && clouds.Thickness > 0 {
		steps := clouds.Steps
		if steps == 0 {
			steps = 12
		}
		scale, distance := clouds.Scale, clouds.Distance
		if scale <= 0 {
			scale = defaultCloudScale
		}
		if distance <= 0 {
			distance = 1800
		}
		f.CloudLayer = mgl32.Vec4{clouds.BaseHeight, clouds.Thickness, clouds.Density, min(1, max(0, clouds.Coverage))}
		f.CloudFlow = mgl32.Vec4{clouds.Offset[0], clouds.Offset[1], 1 / scale, distance}
		f.CloudSteps[0] = float32(max(1, min(48, steps)))
		if clouds.Coverage > 0 && clouds.ShadowStrength > 0 {
			f.CloudSteps[3] = min(1, clouds.ShadowStrength)
		}
	}
}

const defaultCloudScale = 180
