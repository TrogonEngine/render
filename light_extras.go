package render

import (
	"github.com/trogonengine/core/contracts/gfx"
)

// Light channels, tube lights, light images and the second directional
// light need code that few scenes use. It is in one variant of the
// programs with the built-in lighting (gfx.PipelineKey.Lighting 1), built
// in the background by the first frame that needs it. Until it is ready,
// and in every other frame, the ordinary variant draws.
const (
	lightSwitch           = "TROGON_LIGHT_EXTRAS"
	lightModule moduleKey = 1 << 34
)

// lightExtras is what the current frame's lights need.
type lightExtras struct {
	on    bool // the variant
	skips bool // a light with shadows leaves some instances out
	fog   bool // a light in the fog has a picture or is a tube, or there is a moon or a fog volume or painted clouds or lightning
	media bool // transparent things have air or fog volumes in front
}

// unshared returns the channels a light or an instance is not in. Every
// record and uniform holds this, so ordinary ones stay zero.
func unshared(channels uint8) uint8 {
	if channels == 0 {
		return 0
	}
	return ^channels
}

// probeWord packs an instance's room probe and the channels it is not in,
// which byte 3 keeps for the shaders and for the shadow passes.
func probeWord(probe uint32, in *gfx.Instance) uint32 {
	return probe | uint32(unshared(in.Channels))<<24
}

const channelByte = 83

func (r *Renderer) prepareLightExtras(p *gfx.FramePacket) {
	x := lightExtras{media: r.air.on || r.fogVolumes.on, on: r.fogVolumes.on || r.clouds.on || r.strikes.armed, fog: r.fogVolumes.on || r.clouds.on || r.strikes.armed}
	if r.builtins {
		split := unshared(p.Sun.Channels) != 0
		x.on = x.on || split
		x.skips = split && r.sunShadows(p)
		if moonLit(p) {
			x.on, x.fog = true, true
			x.skips = x.skips || unshared(p.Moon.Channels) != 0 && r.moonShadows(p)
		}
		for i := range p.Lights {
			l := &p.Lights[i]
			x.on = x.on || l.Type == gfx.LightTube || l.Image != 0
			x.fog = x.fog || l.Volumetric > 0 && (l.Type == gfx.LightTube || l.Image != 0 && !isArea(l))
			if unshared(l.Channels) != 0 {
				x.on = true
				x.skips = x.skips || l.Shadows
			}
		}
	}
	r.lightExtras = x
}

// lightKey picks the variant with the extra lighting in frames that need
// it, for a program that has one.
func (r *Renderer) lightKey(k gfx.PipelineKey) gfx.PipelineKey {
	if r.lightExtras.on && r.cache.hasLightExtras(k.Shader) {
		k.Lighting = 1
	}
	return k
}

// fogLightKey is the same for the programs that march through the fog.
func (r *Renderer) fogLightKey(k gfx.PipelineKey) gfx.PipelineKey {
	if r.lightExtras.fog {
		return r.lightKey(k)
	}
	return k
}

// readyLight returns the key to draw with: k itself, or the ordinary
// variant while k is being built or if it cannot be.
func (r *Renderer) readyLight(k gfx.PipelineKey) (key gfx.PipelineKey, pending bool) {
	if k.Lighting == 0 {
		return k, false
	}
	_, st := r.cache.state(k)
	if st == pipeReady {
		return k, false
	}
	if st == pipeMissing {
		r.cache.Request(k)
	}
	if st != pipeFailed {
		r.incomplete, pending = true, true
	}
	k.Lighting = 0
	return k, pending
}

func (c *pipelineCache) hasLightExtras(shader string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.programs[shader]
	return p != nil && p.lightExtras
}
