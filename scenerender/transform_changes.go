package scenerender

import (
	"slices"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

type transformSnapshot struct {
	first         map[uuid.UUID]int
	dirty, moving []uuid.UUID
	patched       []int
	follow        bool // collect poses that still need interpolation
}

// Every unstreamed mesh emits its submeshes in one contiguous run.
// Streaming and view-dependent pages already prevent snapshot reuse.
func (c *transformSnapshot) indexMeshes(instances []gfx.Instance) {
	if c.first == nil {
		c.first = make(map[uuid.UUID]int)
	}
	clear(c.first)
	for i := range instances {
		if instances[i].Submesh == 0 {
			c.first[instances[i].Entity] = i
		}
	}
}

// Patch the owned snapshot, never either published packet. On any loss
// of coverage the caller discards this snapshot and extracts afresh.
func (p *Plugin) patchTransforms(ctx *core.SystemCtx, s world.Store, journal world.TransformChanges, since uint64) bool {
	c := &p.snapshot
	if journal == nil || c.first == nil {
		return false
	}
	// A tick can settle a blend without changing its current pose.
	c.dirty = append(c.dirty[:0], c.moving...)
	c.moving = c.moving[:0]
	var ok bool
	c.dirty, ok = journal.ChangedTransforms(since, c.dirty)
	if !ok {
		return false
	}
	slices.SortFunc(c.dirty, uuid.UUID.Compare)
	c.dirty = slices.Compact(c.dirty)
	global := world.Read[world.GlobalTransform](ctx, s)
	refresh := false
	f := &c.packet
	for _, id := range c.dirty {
		e, ok := s.Lookup(id)
		if !ok {
			return false
		}
		if c.impostors && (s.Get(e, gfx.CameraComponentID) != nil || s.Get(e, gfx.SceneImpostorComponentID) != nil) {
			return false // the distance decides what is drawn
		}
		// An entity may also carry a camera, light or other contribution.
		refresh = refresh || s.Get(e, gfx.CameraComponentID) != nil || s.Get(e, gfx.SunComponentID) != nil ||
			s.Get(e, gfx.SceneLightComponentID) != nil || s.Get(e, gfx.SceneFogComponentID) != nil || s.Get(e, gfx.SceneDecalComponentID) != nil
		first, drawn := c.first[id]
		if !drawn {
			if s.Get(e, gfx.MeshInstanceComponentID) != nil {
				return false // a previously rejected pose might now be drawable
			}
			continue
		}
		g := global.Get(e)
		if g == nil {
			return false
		}
		g = p.interpolate(s, e, g)
		if g == nil {
			return false
		}
		m, ok := modelMatrix(g)
		if !ok {
			return false
		}
		for i := first; i < len(f.Instances) && f.Instances[i].Entity == id; i++ {
			f.Instances[i].Transform = m
			c.patched = append(c.patched, i)
		}
	}
	if refresh {
		c.lightVersion++
		// Re-evaluate selection and ordering without visiting any mesh.
		f.Views, f.Lights, f.Decals = f.Views[:0], f.Lights[:0], f.Decals[:0]
		p.emit(ctx, s, f, false)
		if p.pending != 0 || p.streaming || c.transient {
			return false
		}
	}
	slices.Sort(c.patched)
	return true
}
