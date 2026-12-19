package scenerender

import (
	"slices"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// Limit promotions to one level of one texture every eight viewport frames.
// Rotate by GUID so large textures cannot starve smaller ones when memory
// is tight. The cache owns the only queue, never a second copy of mip data.
type mipSchedule struct {
	frames        uint8
	last, pending assets.GUID
}

func (p *Plugin) nextLevels(levels int, data *gfx.TextureData) int {
	if levels == 0 || levels >= len(data.Mips) {
		return 0
	}
	// A permanent device limit is not relieved by evicting other textures.
	w, h := gfx.MipSize(data.Width, data.Height, uint32(len(data.Mips)-levels-1))
	if limit := p.r.Caps().Limits.MaxTextureDimension2D; limit != 0 && uint64(max(w, h)) > limit {
		return 0
	}
	return levels + 1
}

func (p *Plugin) scheduleMip() {
	p.mips.frames++
	if p.mips.frames < 8 {
		return
	}
	p.mips.frames = 0
	var next, first assets.GUID
	for g, e := range p.textures {
		if e.nextLevels == 0 || !p.bound[e.id] {
			continue
		}
		if first.IsZero() || g.Compare(first) < 0 {
			first = g
		}
		if g.Compare(p.mips.last) > 0 && (next.IsZero() || g.Compare(next) < 0) {
			next = g
		}
	}
	if next.IsZero() {
		next = first
	}
	p.mips.last, p.mips.pending = next, next
}

// Only the normal viewport refresh may replace a texture: it rebinds every
// dependent material before publishing the new packet. A live capture can
// still borrow an older material, so defer a shared upgrade until it expires.
func (p *Plugin) promoteMip() bool {
	g := p.mips.pending
	p.mips.pending = assets.GUID{}
	e := p.textures[g]
	if e == nil || e.nextLevels == 0 {
		return false
	}
	visible := false
	for _, mat := range p.materials {
		if !slices.Contains(mat.wanted[:], g) {
			continue
		}
		if len(mat.use.captures) > 0 {
			return false
		}
		visible = visible || !mat.use.idle
	}
	if !visible || e.promotionRetry.wait(e.rev) {
		return false
	}
	status := p.reg.Status(e.h)
	if status.State != assets.StateReady || status.Revision != e.rev || status.Err != nil {
		return false
	}
	t, ok := p.reg.Texture(e.h)
	if !ok {
		return false
	}
	data := t.TextureData()
	r, ok := p.r.(mipUploader)
	if !ok {
		return false
	}
	id, levels, err := r.UploadTextureLevels(&data, e.nextLevels)
	if err != nil {
		if e.promotionRetry.fail() {
			p.log.Warn("scenerender: keeping lower mip levels", "guid", g, "err", err)
		}
		return false
	}
	if id == 0 {
		// Insufficient budget. The current ID and all its bindings are intact.
		return false
	}
	p.retired = append(p.retired, e.id)
	e.id = id
	e.nextLevels = p.nextLevels(levels, &data)
	e.promotionRetry = uploadRetry{}
	return true
}
