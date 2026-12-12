package scenerender

import (
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// vramCategory maps the renderer's memory tags onto the asset VRAM
// account's categories.
func vramCategory(t gfx.MemoryTag) assets.VRAMCategory {
	switch t {
	case gfx.MemTexture:
		return assets.VRAMTexture
	case gfx.MemMesh:
		return assets.VRAMMesh
	case gfx.MemRenderTarget, gfx.MemShadow, gfx.MemProbe:
		return assets.VRAMRenderTarget
	case gfx.MemUniform, gfx.MemInstance:
		return assets.VRAMBuffer
	}
	return assets.VRAMOther
}

// reportVRAM brings the asset plugin's VRAM account up to the renderer's
// live GPU memory: it reports what each tag grew or shrank by since the
// last report as one allocation or free. The asset loader reads the
// account's headroom to decide how many top mips of a texture to leave
// out (§6 VRAM accounting), so without this it would see none of what the
// renderer holds. The account's byte totals, peak and over-budget count
// follow the renderer's; its allocation count counts these reports. A nil
// renderer reports everything freed (at shutdown, or while the renderer
// is rebuilt).
func (p *Plugin) reportVRAM(r gfx.Renderer) {
	if p.vram == nil {
		return
	}
	var live gfx.MemoryBytes
	if r != nil {
		live = r.Stats().Memory.Live
	}
	// Frees first, so a tag that grew while another shrank does not
	// count as going over the budget when the total did not.
	for t, n := range live {
		if old := p.vramLive[t]; n < old {
			p.vram.Free(vramCategory(gfx.MemoryTag(t)), int64(old-n))
		}
	}
	for t, n := range live {
		if old := p.vramLive[t]; n > old {
			p.vram.Alloc(vramCategory(gfx.MemoryTag(t)), int64(n-old))
		}
	}
	p.vramLive = live
}
