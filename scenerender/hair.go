package scenerender

import (
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

func (p *Plugin) drawHairVolume(e world.Entity) bool {
	v, g := p.hairVolumes.Get(e), p.pose(e)
	if g != nil && v.Radius > 0 && v.Radius <= 20 && finite3(g.Position) && finite4(g.Rotation.V.Vec4(g.Rotation.W)) && g.Rotation.Len() > 1e-3 {
		p.packet.HairVolumes = append(p.packet.HairVolumes, gfx.HairVolume{Center: g.Position, Rotation: g.Rotation, Radius: v.Radius})
	}
	return true
}
