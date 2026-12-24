package scenerender

import (
	"encoding/binary"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

func (p *Plugin) drawGrass(e world.Entity) bool {
	f := p.grassFields.Get(e)
	if p.packet.Grass.Size == 0 && f.Size >= 1 && f.Size <= 1000 && f.Swing >= 0 && f.Swing <= 100 && f.Damping >= 0 && f.Damping <= 1 && f.Recovery >= 0 && f.Recovery <= 1e4 {
		p.packet.Grass = gfx.GrassField{Size: f.Size, Seconds: p.skies.seconds, Swing: f.Swing, Damping: f.Damping, Recovery: f.Recovery}
	}
	return true
}

func (p *Plugin) drawGrassPusher(e world.Entity) bool {
	b, g := p.grassPushers.Get(e), p.pose(e)
	if g == nil || b.Up || !finite3(g.Position) || !(b.Radius > 0 && b.Radius <= 100 && b.Strength > 0 && b.Strength <= 1) {
		return true
	}
	id := p.store.ID(e)
	p.packet.Grass.Pushers = append(p.packet.Grass.Pushers, gfx.GrassPusher{ID: binary.LittleEndian.Uint64(id[8:]), At: g.Position, Radius: b.Radius, Strength: b.Strength})
	return true
}

// emitGrass runs when the packet has its views, as the square lies around
// the first camera. In an edited world the plants stand.
func (p *Plugin) emitGrass(s world.Store) {
	if !p.play {
		return
	}
	s.Each(p.withGrass, p.visitGrass)
	if p.packet.Grass.Size == 0 {
		return
	}
	p.snapshot.transient = true
	if len(p.packet.Views) > 0 {
		p.packet.Grass.Center = p.packet.Views[0].View.Inv().Col(3).Vec3()
	}
	s.Each(p.withGrassPusher, p.visitGrassPusher)
}
