package scenerender

import (
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// The components that change how the camera sees a place
// (gfx/post_components.go). They are read for each packet, with the sky's.

// lookTable is a baked .cube file. The renderer holds the table itself, by the
// name that its GUID gives.
type lookTable struct {
	h      assets.Handle
	rev    uint32
	logged bool
	set    bool
}

func lookComponents() []world.ComponentType {
	return []world.ComponentType{
		world.Define[gfx.ScenePostVolume](gfx.DefaultScenePostVolume()),
		world.Define[gfx.SceneHeatHaze](gfx.DefaultSceneHeatHaze()),
	}
}

func (p *Plugin) drawPostVolume(e world.Entity) bool {
	k := &p.skies
	g := k.pose(p, e)
	if g == nil {
		return true
	}
	c := k.looks.Get(e)
	v := gfx.PostProcessVolume{Center: g.Position, BlendRadius: c.Blend, Weight: c.Weight, Priority: int(c.Priority), Look: c.Look(p.lookTableFor(c.Table))}
	scale := mgl32.Vec3{max(g.Scale[0], -g.Scale[0]), max(g.Scale[1], -g.Scale[1]), max(g.Scale[2], -g.Scale[2])}
	switch {
	case c.Radius > 0:
		v.Radius = c.Radius * max(scale[0], scale[1], scale[2])
	case c.Size == (mgl32.Vec3{}):
		v.Center, v.Radius = mgl32.Vec3{}, 1e12
	default:
		for i := range 3 {
			v.HalfExtents[i] = c.Size[i] * scale[i] / 2
		}
	}
	if v.Valid() {
		k.packet.PostVolumes = append(k.packet.PostVolumes, v)
	}
	return true
}

func (p *Plugin) drawHeatHaze(e world.Entity) bool {
	k := &p.skies
	g := k.pose(p, e)
	if g == nil {
		return true
	}
	c := k.heat.Get(e)
	box := *g
	for i := range 3 {
		box.Scale[i] *= c.Size[i]
	}
	m, ok := modelMatrix(&box)
	v := gfx.HeatVolume{Shape: gfx.FogShape(c.Shape), Transform: m, Strength: c.Strength, Size: c.Ripple, Edge: c.Edge, Falloff: c.Falloff}
	if ok && v.Valid() && c.Strength > 0 {
		v.Offset = k.blown(c.Flow)
		k.packet.HeatVolumes = append(k.packet.HeatVolumes, v)
	}
	return true
}

// lookTableFor gives the renderer the table of a GUID and returns its name,
// which shows nothing until the file is there.
func (p *Plugin) lookTableFor(g uuid.UUID) gfx.ColorTableID {
	keeper, ok := p.r.(gfx.ColorTables)
	if g == (uuid.UUID{}) || !ok {
		return 0
	}
	name := g.String()
	k := &p.skies
	e := k.tables[g]
	if e == nil {
		e = &lookTable{}
		if k.tables == nil {
			k.tables = map[uuid.UUID]*lookTable{}
		}
		k.tables[g] = e
		h, err := p.reg.Request(p.scope, assets.GUID(g), assets.KindBlob)
		if err != nil {
			e.logged = true
			p.log.Error("scenerender: requesting a colour table", "guid", g, "err", err)
			return 0
		}
		e.h = h
	}
	if rev, changed := p.ready(e.h, e.rev, &e.logged, "colour table", g); changed {
		e.rev = rev
		a, _ := p.reg.Get(e.h)
		if b, ok := a.(*assets.Blob); ok {
			t, err := gfx.OpenColorTable(b.Data)
			if err == nil {
				err = keeper.SetColorTable(name, t)
			}
			if err != nil {
				p.log.Error("scenerender: the table of a gfx.post_volume does not show", "guid", g, "err", err)
			} else {
				e.set, e.logged = true, false
			}
		}
	}
	k.loading = k.loading || !e.set && p.loading(e.h)
	return gfx.ColorTableOf(name)
}
