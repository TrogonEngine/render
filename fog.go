package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/windfield"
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
	f.AirColor = fog.Color.Vec4(fog.Density)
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
	v := windfield.Pack(w)
	f.Wind, f.WindPhase = v[0], v[1]
	copy(f.WindPaths[:], v[2:6])
	copy(f.WindFlows[:], v[6:])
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

// inFog reports whether a light shines on fog.
func inFog(l *gfx.Light) bool {
	return l.Volumetric > 0 && (!isArea(l) || l.Type == gfx.LightTube)
}

// Lamps farther than reach, or than the global fog, light no fog.
// Return packet indices for matching the ranked beams to shadow maps.
// Indices stay on the CPU. Equal scores retain packet order.
func fillFogLamps(f *gpuFrame, lights []gfx.Light, limit int, reach float32) (sources [MaxVolumetricLights]int) {
	if f.AirColor[3] > 0 {
		reach = max(reach, f.FogLayer[3])
	}
	if reach <= 0 {
		return
	}
	var scores [MaxVolumetricLights]float32
	for i := range lights {
		l := &lights[i]
		if !inFog(l) {
			continue
		}
		distance := l.Position.Sub(f.CameraPos.Vec3()).Len()
		if distance > reach+effectiveRange(l) {
			continue
		}
		gain := min(l.Volumetric, 16)
		score := max(l.Color[0], l.Color[1], l.Color[2]) * l.Intensity * gain / (1 + distance*distance)
		if !(score > scores[limit-1]) {
			continue
		}
		at := limit - 1
		for at > 0 && score > scores[at-1] {
			scores[at] = scores[at-1]
			f.FogLamps[at] = f.FogLamps[at-1]
			sources[at] = sources[at-1]
			at--
		}
		scores[at] = score
		sources[at] = i
		encodeLight(&f.FogLamps[at], l, 0)
		f.FogLamps[at].ColorShadow[3] = gain
		f.FogLamps[at].DirectionType[3] = float32(math.Trunc(float64(f.FogLamps[at].DirectionType[3])))
		if l.Type == gfx.LightTube {
			f.FogLamps[at].DirectionType[3] = -1 // tube_fog, with the shadow faces of a point
			color := l.Color.Mul(l.Intensity)
			copy(f.FogLamps[at].ColorShadow[:3], color[:])
		} else if l.Image > 0 {
			f.FogLamps[at].DirectionType[3] = f.FogLamps[at].DirectionType[3] + float32(l.Image)/256
		}
		f.FogLampCount = min(uint32(limit), f.FogLampCount+1)
	}
	return sources
}
