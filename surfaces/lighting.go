package surfaces

import "github.com/trogonengine/core/contracts/gfx"

// Lighting is a starting point for a look. The scene retains ownership of
// local lights, probes, fog volumes and grading.
type Lighting struct {
	Name        string
	Sun         gfx.DirectionalLight
	Environment gfx.Environment
}

func LightingPresets() []Lighting {
	makeLook := func(name string, dir, sun, top, sky, ground vec, gain float32) Lighting {
		return Lighting{name, gfx.DirectionalLight{Direction: dir.Normalize(), Color: sun, Shadows: true}, gfx.Environment{Sky: gfx.Sky{Zenith: top, Horizon: sky, Ground: ground}, Exposure: gain, AO: gfx.AmbientOcclusion{Horizon: true, Strength: .75}, Bloom: .035}}
	}
	return []Lighting{
		makeLook("Overcast", vec{.35, -1, -.5}, vec{.8, .86, .97}, vec{.42, .56, .78}, vec{.7, .78, .86}, vec{.14, .13, .12}, 1),
		makeLook("Clear noon", vec{.58, -1, -.32}, vec{4.2, 3.9, 3.55}, vec{.09, .27, .71}, vec{.64, .78, .96}, vec{.18, .14, .08}, .76),
		makeLook("Sunset", vec{1, -.21, -.67}, vec{3.2, 1.22, .48}, vec{.065, .16, .44}, vec{1.2, .39, .18}, vec{.07, .05, .052}, .88),
		makeLook("Blue hour", vec{-.74, -.45, -.7}, vec{.17, .26, .5}, vec{.016, .049, .19}, vec{.36, .21, .24}, vec{.03, .03, .055}, 1.6),
		makeLook("Lamplight", vec{-.3, -.6, -1}, vec{1.65, .66, .22}, vec{.035, .059, .117}, vec{.12, .076, .05}, vec{.02, .01, .006}, 1.3),
	}
}
