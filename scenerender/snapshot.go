package scenerender

import (
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// Own only the ranges appended by this extractor. Neither side of the
// double-buffered handoff is immutable across publications. Other systems
// can also edit the appended values before the packet reaches the GPU.
type viewportSnapshot struct {
	transformSnapshot
	packet            gfx.FramePacket
	published, reused uint64
	valid, sun, fog   bool
	transient         bool // outstanding placement or view-dependent page selection
	morphBase         uint32
}

// Release the potentially large packet when switching worlds or
// disabling reuse. Keep the cumulative counter for profiling.
func (c *viewportSnapshot) drop() {
	*c = viewportSnapshot{reused: c.reused}
}

// ReusedExtractions counts publications that reused the viewport without
// traversing the mesh query. It excludes frames where all extractors were idle.
func (p *Plugin) ReusedExtractions() uint64 { return p.snapshot.reused }

func (p *Plugin) viewport(ctx *core.SystemCtx, r gfx.Renderer, s world.Store, dst *gfx.FramePacket, w *core.World, changes uint64) {
	p.prepare(r)
	c, l := &p.snapshot, &p.last
	policy, ok := r.(interface{ RedrawOnChange() bool })
	if !ok || !policy.RedrawOnChange() {
		if c.published != 0 {
			c.drop()
		}
		p.emit(ctx, s, dst, true)
		return
	}
	journal, _ := s.(world.TransformChanges)
	c.follow = journal != nil
	defer func() { c.follow = false }()
	c.patched = c.patched[:0]
	p.pending, p.streaming, p.moving = 0, false, false
	if c.valid && c.published+1 == p.publishing && l.w == w && l.epoch == w.Epoch() &&
		l.play == p.play && l.viewRect == p.viewRect &&
		(l.changes == changes && !l.moving || p.patchTransforms(ctx, s, journal, l.changes)) {
		c.appendTo(dst)
		// Refresh the ownership of exactly the resources used by this
		// contribution. Capture-only and idle uploads keep their own lifetimes.
		for _, e := range p.meshes {
			if e.use.published == c.published {
				e.use.touch(p)
			}
		}
		for _, e := range p.materials {
			if e.use.published == c.published {
				e.use.touch(p)
			}
		}
		c.published = p.publishing
		c.reused++
		p.moving = len(c.moving) != 0
		return
	}
	c.valid = false
	c.moving = c.moving[:0]
	views, instances, morphs := len(dst.Views), len(dst.Instances), len(dst.Morphs)
	lights, decals := len(dst.Lights), len(dst.Decals)
	p.emit(ctx, s, dst, true)
	// Without incremental tracking we cannot revisit an interpolating
	// entity when only its previous pose advances.
	if p.pending != 0 || p.streaming || p.moving && !c.follow || c.transient {
		return
	}
	f := &c.packet
	f.Views = append(f.Views[:0], dst.Views[views:]...)
	f.Instances = append(f.Instances[:0], dst.Instances[instances:]...)
	f.Morphs = append(f.Morphs[:0], dst.Morphs[morphs:]...)
	f.Lights = append(f.Lights[:0], dst.Lights[lights:]...)
	f.Decals = append(f.Decals[:0], dst.Decals[decals:]...)
	f.Sun, f.Fog = dst.Sun, dst.Fog
	c.morphBase = uint32(morphs)
	if journal != nil {
		journal.ChangedTransforms(changes, nil)
		c.indexMeshes(f.Instances)
	}
	c.valid, c.published = true, p.publishing
}

func (c *viewportSnapshot) appendTo(dst *gfx.FramePacket) {
	f := &c.packet
	dst.Views = append(dst.Views, f.Views...)
	first := len(dst.Instances)
	dst.Instances = append(dst.Instances, f.Instances...)
	if base := uint32(len(dst.Morphs)); base != c.morphBase && len(f.Morphs) != 0 {
		for i := first; i < len(dst.Instances); i++ {
			m := &dst.Instances[i].Morphs
			if m.Count != 0 {
				m.First = m.First - c.morphBase + base
			}
		}
	}
	dst.Morphs = append(dst.Morphs, f.Morphs...)
	dst.Lights = append(dst.Lights, f.Lights...)
	dst.Decals = append(dst.Decals, f.Decals...)
	if c.sun {
		dst.Sun = f.Sun
	}
	if c.fog {
		dst.Fog = f.Fog
	}
}
