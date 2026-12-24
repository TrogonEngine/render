package scenerender

import (
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// meshClips are the clips of an uploaded mesh's baked motion, by name.
type meshClips struct {
	index map[core.Text]uint32
	count int
}

func (s *meshClips) load(m *assets.Mesh) {
	*s = meshClips{}
	if m.Baked == nil {
		return
	}
	s.index, s.count = make(map[core.Text]uint32, len(m.Baked.Clips)), len(m.Baked.Clips)
	for i := range m.Baked.Clips {
		if name, err := core.NewText(m.Baked.Clips[i].Name); err == nil {
			if _, ok := s.index[name]; !ok {
				s.index[name] = uint32(i)
			}
		}
	}
}

func (s *meshClips) find(name core.Text) (uint32, bool) {
	if name == 0 {
		return 0, s.count > 0
	}
	i, ok := s.index[name]
	return i, ok
}

// playFor adds what the entity's gfx.clip_play does to the packet.
func (p *Plugin) playFor(e world.Entity, s *meshClips) uint32 {
	if s.count == 0 {
		return 0
	}
	c := p.plays.Get(e)
	if c == nil {
		return 0
	}
	play := gfx.ClipPlay{Start: c.Offset, Speed: c.Speed}
	clip, ok := s.find(c.Clip)
	if !ok || !finite(c.Offset) || !finite(c.Speed) || !finite(c.Blend) || !finite(c.NextOffset) || !finite(c.NextSpeed) {
		return 0
	}
	play.Clip = clip
	moves := c.Speed != 0
	if next, ok := s.find(c.Next); ok && c.Blend > 0 {
		play.Next, play.Blend, play.NextStart, play.NextSpeed = next, c.Blend, c.NextOffset, c.NextSpeed
		moves = moves || c.NextSpeed != 0
	}
	// The kept snapshot has no plays, and the time in them goes on.
	p.snapshot.transient = true
	p.moving = p.moving || p.play && moves
	if p.play {
		p.packet.PlaySeconds = p.skies.seconds
	}
	return p.packet.AddPlay(play)
}
