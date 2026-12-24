package scenerender

import (
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// A viewport can redraw its front packet indefinitely. Captures are separate
// from that packet and from each other: each world owns the uploads from its
// most recent capture until the next extraction, restart or destruction.
type uploadUse struct {
	published uint64
	captures  map[*core.World]uint64
	idle      bool
}

func (u *uploadUse) touch(p *Plugin) {
	u.idle = false
	if p.capture == nil {
		u.published = p.publishing
		return
	}
	if u.captures == nil {
		u.captures = make(map[*core.World]uint64)
	}
	u.captures[p.capture] = p.capture.Epoch()
}

// Wait one extra frame before eviction so a one-frame switch or interrupted
// edit doesn't cancel a pending load or force another upload.
func (u *uploadUse) expired(published uint64) bool {
	for w, epoch := range u.captures {
		if !w.Alive() || w.Epoch() != epoch {
			delete(u.captures, w)
		}
	}
	idle := (published == 0 || u.published != published) && len(u.captures) == 0
	expired := idle && u.idle
	u.idle = idle
	return expired
}

// collect runs even if the last world was destroyed or the viewport skipped
// extraction. Destroy removes handles from the renderer; the renderer defers
// the actual GPU frees until the last submission using them has completed.
func (p *Plugin) collect(ctx *core.SystemCtx) {
	r, _ := ctx.Resource[gfx.Renderer]()
	if r == nil || r != p.r {
		return // handles belong to the old device
	}
	var published uint64
	if !p.cfg.OnDemand {
		published = ctx.MustResource[*gfx.Packets]().Published()
	}
	p.sweep(published)
	if published != 0 {
		p.scheduleMip()
	}
}

func (p *Plugin) release(h assets.Handle) {
	if h != 0 {
		if err := p.reg.Release(p.scope, h); err != nil {
			p.log.Error("scenerender: releasing asset", "handle", h, "err", err)
		}
	}
}

func (p *Plugin) sweep(published uint64) {
	p.sweepImpostors(published)
	p.sweepScreens()
	p.sweepFilms()
	p.sweepVolumes()
	for g, e := range p.meshes {
		if e.use.expired(published) {
			p.freeMesh(e)
			p.release(e.h)
			delete(p.meshes, g)
		}
	}
	clear(p.bound)
	for g, e := range p.materials {
		if e.use.expired(published) {
			p.freeMaterial(e)
			p.release(e.h)
			delete(p.materials, g)
			continue
		}
		// A failed material reload still draws the old bindings. Protect
		// both those IDs and the requested textures (including pending ones).
		for slot, guid := range e.wanted {
			if guid.IsZero() {
				continue
			}
			if t := p.textures[guid]; t != nil {
				if e.pages != nil && e.pages.owns(assets.TextureSlot(slot), guid) {
					t.paged = true
				} else {
					t.used = true
				}
			}
		}
		for _, id := range [...]gfx.TextureID{e.tex.BaseColor, e.tex.MetallicRoughness, e.tex.Normal, e.tex.Occlusion, e.tex.Emissive} {
			if id != 0 {
				p.bound[id] = true
			}
		}
	}
	for g, e := range p.textures {
		if e.paged && !e.used && e.id != 0 && !p.bound[e.id] {
			// A live switch to virtual textures can release the old full
			// upload only after every material has switched successfully.
			_ = p.r.DestroyTexture(e.id)
			e.id, e.rev, e.nextLevels, e.pagesOnly = 0, 0, 0, true
		}
		if e.used || e.paged || p.bound[e.id] {
			e.used, e.paged = false, false
			continue
		}
		if e.id != 0 {
			_ = p.r.DestroyTexture(e.id)
		}
		p.release(e.h)
		delete(p.textures, g)
	}
	kept := p.retired[:0]
	for _, id := range p.retired {
		if p.bound[id] {
			kept = append(kept, id)
		} else {
			_ = p.r.DestroyTexture(id)
		}
	}
	p.retired = kept
}
