package scenerender

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"uuid"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// clipEntry is a baked .vdb. Its frames are shared by the entities that show
// them at the same time.
type clipEntry struct {
	h      assets.Handle
	rev    uint32
	logged bool
	clip   *gfx.VolumeClip
	frames map[int]*clipFrame
	seen   uint64 // the extraction that last showed it, plus one
}

// clipFrame is a frame that a worker unpacks, then one the renderer holds.
type clipFrame struct {
	data   *gfx.VolumeData
	err    error
	done   atomic.Bool
	id     gfx.VolumeID
	failed bool
	seen   uint64
}

// clipPlayer is where an entity is in its clip.
type clipPlayer struct {
	name  uuid.UUID
	time  float64
	start float32
	shown int // the last frame that was ready
	seen  uint64
}

// drawVolume adds the smoke, fire or cloud of an entity's gfx.volume.
func (p *Plugin) drawVolume(e world.Entity) bool {
	c := p.volumes.Get(e)
	if c.Volume == (uuid.UUID{}) {
		return true
	}
	p.snapshot.transient = true // it plays, and frames arrive from workers
	maker, ok := p.r.(gfx.Volumes)
	if !ok {
		return true
	}
	now := p.extracted + 1
	entry := p.clipFor(c.Volume)
	entry.seen = now
	if entry.clip == nil {
		if p.loading(entry.h) {
			p.pending++
		}
		return true
	}
	id := p.store.ID(e)
	play := p.clipPlayers[id]
	if play == nil || play.name != c.Volume {
		play = &clipPlayer{name: c.Volume, time: float64(c.Start), start: c.Start, shown: -1}
		if p.capture == nil {
			if p.clipPlayers == nil {
				p.clipPlayers = map[uuid.UUID]*clipPlayer{}
			}
			p.clipPlayers[id] = play
		}
	}
	if play.start != c.Start {
		play.start, play.time = c.Start, float64(c.Start)
	}
	if p.capture == nil && play.seen != now {
		if play.seen != 0 && c.Playing {
			play.time += p.filmStep.Seconds() * float64(c.Speed)
		}
		play.seen = now
	}
	frames := entry.clip.Frames()
	want, next := clipTime(play.time, float64(entry.clip.Rate()), frames, c.Loop)
	f := p.clipFrame(c.Volume, entry, want, maker)
	if f.id == 0 && !f.failed && p.capture != nil {
		p.pending++
	}
	if f.id == 0 {
		if p.capture == nil && !f.failed && play.shown < 0 {
			p.pending++
		}
		// The worker is late: the last frame stays a little longer.
		if f = entry.frames[play.shown]; f == nil || f.id == 0 {
			return true
		}
		f.seen = now
	} else {
		play.shown = want
	}
	if c.Playing && next != want {
		p.clipFrame(c.Volume, entry, next, maker)
	}
	g := p.pose(e)
	if g == nil {
		return true
	}
	at, ok := modelMatrix(g)
	if !ok {
		return true
	}
	p.packet.Volumes = append(p.packet.Volumes, gfx.Volume{Volume: f.id, Transform: at, Density: c.Density, Albedo: c.Albedo,
		Anisotropy: c.Anisotropy, Emission: c.Emission, Kelvin: c.Kelvin, Glow: c.Glow})
	return true
}

// clipTime returns the frame at a time, and the one after it.
func clipTime(t, rate float64, frames int, loop bool) (int, int) {
	k := math.Floor(max(t, 0)*rate + 1e-6)
	if !loop {
		i := int(min(k, float64(frames-1)))
		return i, min(i+1, frames-1)
	}
	i := int(math.Mod(k, float64(frames)))
	return i, (i + 1) % frames
}

func (p *Plugin) clipFor(name uuid.UUID) *clipEntry {
	e := p.clips[name]
	if e == nil {
		e = &clipEntry{frames: map[int]*clipFrame{}}
		if p.clips == nil {
			p.clips = map[uuid.UUID]*clipEntry{}
		}
		p.clips[name] = e
		h, err := p.reg.Request(p.scope, assets.GUID(name), assets.KindBlob)
		if err != nil {
			e.logged = true
			p.log.Error("scenerender: requesting volume", "guid", name, "err", err)
			return e
		}
		e.h = h
	}
	rev, changed := p.ready(e.h, e.rev, &e.logged, "volume", name)
	if !changed {
		return e
	}
	e.rev = rev
	a, _ := p.reg.Get(e.h)
	if b, ok := a.(*assets.Blob); ok {
		clip, err := gfx.OpenVolumeClip(b.Data)
		if err != nil {
			p.log.Error("scenerender: a gfx.volume does not open", "guid", name, "err", err)
			return e
		}
		p.dropFrames(e)
		e.clip = clip
	}
	return e
}

// clipFrame returns a frame, which a worker first unpacks.
func (p *Plugin) clipFrame(name uuid.UUID, e *clipEntry, i int, maker gfx.Volumes) *clipFrame {
	f := e.frames[i]
	if f == nil {
		f = &clipFrame{}
		e.frames[i] = f
		clip := e.clip
		work := func(context.Context) error {
			f.data, f.err = clip.Frame(i, nil)
			f.done.Store(true)
			return nil
		}
		if p.tasks == nil {
			_ = work(context.Background())
		} else if err := p.tasks.Go("volume", work); err != nil {
			f.err = err
			f.done.Store(true)
		}
	}
	f.seen = p.extracted + 1
	if f.id != 0 || f.failed || !f.done.Load() {
		return f
	}
	err := f.err
	if err == nil {
		f.id, err = maker.CreateVolume(f.data)
	}
	f.data = nil
	if err != nil {
		f.failed = true
		if !e.logged {
			e.logged = true
			p.log.Error("scenerender: a gfx.volume does not show", "guid", name, "frame", i, "err", err)
		}
	}
	return f
}

func (p *Plugin) dropFrames(e *clipEntry) {
	for i, f := range e.frames {
		p.dropFrame(f)
		delete(e.frames, i)
	}
}

func (p *Plugin) dropFrame(f *clipFrame) {
	if maker, ok := p.r.(gfx.Volumes); ok && f.id != 0 {
		if err := maker.DestroyVolume(f.id); err != nil && !errors.Is(err, gfx.ErrInvalidHandle) {
			p.log.Error("scenerender: releasing a volume", "err", err)
		}
	}
	f.id = 0
}

// sweepVolumes lets go of the frames that have passed and the clips that no
// entity shows.
func (p *Plugin) sweepVolumes() {
	for name, e := range p.clips {
		if e.seen+2 < p.extracted {
			p.dropFrames(e)
			p.release(e.h)
			delete(p.clips, name)
			continue
		}
		for i, f := range e.frames {
			if f.seen+2 < p.extracted {
				p.dropFrame(f)
				delete(e.frames, i)
			}
		}
	}
	for id, play := range p.clipPlayers {
		if play.seen+2 < p.extracted {
			delete(p.clipPlayers, id)
		}
	}
}
