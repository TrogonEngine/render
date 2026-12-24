package scenerender

import (
	"errors"
	"time"
	"uuid"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render/video"
)

// filmEntry is the film of an entity's gfx.video. The player outlives the
// renderer's device; the texture and the material do not.
type filmEntry struct {
	name       uuid.UUID
	player     *video.Player // nil if the film did not open
	screen     *video.Screen
	mat        gfx.MaterialID
	brightness float32
	image      uint8
	start      float32
	playing    bool
	seen       uint64 // the extraction that last had it, plus one
	failed     bool   // on this renderer
}

// Film is the player of an entity's gfx.video, or nil before its first
// frame. A game uses it to follow the film's sound, or to know when it has
// ended. The component stays in charge of the fields it has: they apply
// when they change.
func (p *Plugin) Film(entity uuid.UUID) *video.Player {
	if f := p.films[entity]; f != nil {
		return f.player
	}
	return nil
}

// playFilm moves the film of an entity on, whether or not it is in sight.
func (p *Plugin) playFilm(e world.Entity) bool {
	c := p.videos.Get(e)
	if p.capture != nil || p.cfg.Video == nil || c.Video == (uuid.UUID{}) {
		return true
	}
	p.snapshot.transient = true
	id := p.store.ID(e)
	f := p.films[id]
	if f != nil && f.name != c.Video {
		p.closeFilm(id)
		f = nil
	}
	if f == nil {
		f = &filmEntry{name: c.Video, playing: c.Playing}
		if p.films == nil {
			p.films = map[uuid.UUID]*filmEntry{}
		}
		p.films[id] = f
		film, err := p.cfg.Video(c.Video)
		if err == nil && film == nil {
			err = errors.New("no such film")
		}
		if err == nil {
			f.player, err = video.NewPlayer(film, video.Options{Paused: !c.Playing})
		}
		if err != nil {
			p.log.Error("scenerender: a gfx.video does not play", "entity", id, "video", c.Video, "err", err)
		}
	}
	if f.seen == p.extracted+1 {
		return true // drawn twice in one frame
	}
	f.seen = p.extracted + 1
	if f.player == nil {
		return true
	}
	f.player.SetLoop(c.Loop)
	f.player.SetSpeed(float64(c.Speed))
	if f.start != c.Start {
		f.start = c.Start
		f.player.Seek(time.Duration(float64(c.Start) * float64(time.Second)))
	}
	if f.playing != c.Playing {
		if f.playing = c.Playing; c.Playing {
			f.player.Play()
		} else {
			f.player.Pause()
		}
	}
	if f.failed {
		return true
	}
	if err := p.showFilm(f, c); err != nil {
		p.log.Error("scenerender: a gfx.video does not show", "entity", id, "err", err)
		f.failed = true
	}
	return true
}

func (p *Plugin) showFilm(f *filmEntry, c *gfx.SceneVideo) (err error) {
	if f.screen == nil {
		if f.screen, err = video.NewScreen(p.r, "film", f.player); err != nil {
			return err
		}
		f.image = 0
	}
	if f.image != c.Image {
		f.image = c.Image
		if err := f.screen.Light(int(c.Image)); err != nil {
			p.log.Error("scenerender: a gfx.video gives no light", "image", c.Image, "err", err)
		}
	}
	if f.mat == 0 || f.brightness != c.Brightness {
		mat, err := p.r.CreateMaterial(glowing(f.screen.Texture, c.Brightness))
		if err != nil {
			return err
		}
		if f.mat != 0 {
			_ = p.r.DestroyMaterial(f.mat)
		}
		f.mat, f.brightness = mat, c.Brightness
	}
	return f.screen.Update(p.filmStep)
}

// filmFor returns the material that shows an entity's film, or zero.
func (p *Plugin) filmFor(e world.Entity) gfx.MaterialID {
	if p.videos.Get(e) != nil {
		if f := p.films[p.store.ID(e)]; f != nil {
			return f.mat
		}
	}
	return 0
}

func (p *Plugin) closeFilm(id uuid.UUID) {
	f := p.films[id]
	delete(p.films, id)
	if f.mat != 0 {
		_ = p.r.DestroyMaterial(f.mat)
	}
	if f.screen != nil {
		_ = p.r.DestroyTexture(f.screen.Texture)
	}
	if f.player != nil {
		go f.player.Close() // it may be in the middle of a frame
	}
}

// sweepFilms closes the films whose entities are gone.
func (p *Plugin) sweepFilms() {
	for id, f := range p.films {
		if f.seen+2 < p.extracted {
			p.closeFilm(id)
		}
	}
}
