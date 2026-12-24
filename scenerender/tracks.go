package scenerender

import (
	"encoding/binary"
	"math"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
)

// sceneTracks records what the sources of the scene pressed.
type sceneTracks struct {
	rec  render.TrailRecorder
	on   bool // the frame has a field
	warn map[uuid.UUID]bool
}

func (p *Plugin) drawTracks(e world.Entity) bool {
	f := p.trackFields.Get(e)
	if p.tracks.on || !finite(f.Size) || !finite(f.Fill) || !finite(f.Level) || f.Size < 1 || f.Size > 1000 || f.Fill < 0 || f.Level < 0 {
		return true
	}
	p.tracks.on = true
	p.packet.Trails = gfx.TrailField{Size: f.Size, Seconds: p.skies.seconds, Fill: f.Fill / 60000, Level: f.Level / 60}
	return true
}

func (p *Plugin) drawTrackSource(e world.Entity) bool {
	s, g := p.trackSources.Get(e), p.pose(e)
	if g == nil || !finite3(g.Position) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) {
		return true
	}
	id := p.store.ID(e)
	shape, ok := map[string]gfx.TrailShape{"round": gfx.TrailRound, "box": gfx.TrailBox, "foot": gfx.TrailFoot}[s.Shape.String()]
	if !ok || !(s.Width > 0 && s.Width <= 40 && s.Length > 0 && s.Length <= 40 && s.Depth > 0 && s.Depth <= 2 && s.Rim >= 0 && s.Rim <= 1 &&
		s.Wall >= 0 && s.Wall <= 1000 && s.Tread >= 0 && s.Tread <= 100) {
		if !p.tracks.warn[id] {
			if p.tracks.warn == nil {
				p.tracks.warn = make(map[uuid.UUID]bool)
			}
			p.tracks.warn[id] = true
			p.log.Error("scenerender: invalid gfx.track_source", "entity", id, "shape", s.Shape.String())
		}
		return true
	}
	ahead := g.Rotation.Rotate(mgl32.Vec3{0, 0, -1})
	p.tracks.rec.Move(&render.TrailSource{ID: binary.LittleEndian.Uint64(id[8:]), Shape: shape, At: g.Position,
		Heading: float32(math.Atan2(-float64(ahead[0]), -float64(ahead[2]))), Half: mgl32.Vec2{s.Width / 2, s.Length / 2},
		Depth: s.Depth, Rim: s.Rim, Wall: s.Wall, Tread: s.Tread, Up: s.Up}, p.skies.seconds)
	return true
}

// emitTracks runs when the packet has its views, as the square lies around
// the first camera. An edited world keeps no tracks.
func (p *Plugin) emitTracks(s world.Store) {
	p.tracks.on = false
	if !p.play {
		return
	}
	s.Each(p.withTracks, p.visitTracks)
	if !p.tracks.on {
		return
	}
	p.snapshot.transient = true
	if len(p.packet.Views) > 0 {
		p.packet.Trails.Center = p.packet.Views[0].View.Inv().Col(3).Vec3()
	}
	if p.capture == nil {
		s.Each(p.withTrackSource, p.visitTrackSource)
	}
	p.tracks.rec.Fill(p.packet)
}
