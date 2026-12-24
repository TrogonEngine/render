package scenerender

import (
	"fmt"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// The components of the sky (gfx/skies.go). They move all the time, so they
// are read for each packet, beside the kept snapshot of the meshes, which
// they leave alone.

type skies struct {
	seconds float64 // of the simulation, 0 in an edit world
	moving  bool    // what was drawn follows the time or a moving entity
	loading bool
	maps    map[uuid.UUID]*skyMap
	tables  map[uuid.UUID]*lookTable
	scans   [7]skyScan
	blended world.GlobalTransform

	// Borrowed for one packet, as in Plugin.
	packet  *gfx.FramePacket
	store   world.Store                                               //god3:borrowed
	global  world.View[world.GlobalTransform, *world.GlobalTransform] //god3:borrowed
	airs    world.View[gfx.SceneAir, *gfx.SceneAir]                   //god3:borrowed
	volumes world.View[gfx.SceneFogVolume, *gfx.SceneFogVolume]       //god3:borrowed
	auroras world.View[gfx.SceneAurora, *gfx.SceneAurora]             //god3:borrowed
	optics  world.View[gfx.SceneSkyOptics, *gfx.SceneSkyOptics]       //god3:borrowed
	clouds  world.View[gfx.SceneClouds, *gfx.SceneClouds]             //god3:borrowed
	looks   world.View[gfx.ScenePostVolume, *gfx.ScenePostVolume]     //god3:borrowed
	heat    world.View[gfx.SceneHeatHaze, *gfx.SceneHeatHaze]         //god3:borrowed
}

// skyScan is a query kept so that a frame allocates nothing.
type skyScan struct {
	with  []core.ComponentID
	visit func(world.Entity) bool
}

// skyMap is the picture of a gfx.clouds, which the renderer wants in memory.
type skyMap struct {
	h      assets.Handle
	rev    uint32
	logged bool
	m      *gfx.CloudMap
}

type textureDecoder interface {
	// DecodeTexture returns the first level as RGBA8.
	DecodeTexture(*gfx.TextureData) ([]byte, error)
}

func skyComponents() []world.ComponentType {
	return append(lookComponents(), []world.ComponentType{
		world.Define[gfx.SceneFogVolume](gfx.DefaultSceneFogVolume()),
		world.Define[gfx.SceneAir](gfx.DefaultSceneAir()),
		world.Define[gfx.SceneAurora](gfx.DefaultSceneAurora()),
		world.Define[gfx.SceneSkyOptics](gfx.DefaultSceneSkyOptics()),
		world.Define[gfx.SceneClouds](gfx.DefaultSceneClouds()),
	}...)
}

// drawSkies adds them to dst.
func (p *Plugin) drawSkies(ctx *core.SystemCtx, s world.Store, dst *gfx.FramePacket) {
	k := &p.skies
	if k.scans[0].visit == nil {
		scan := func(id core.ComponentID, visit func(world.Entity) bool) skyScan {
			return skyScan{[]core.ComponentID{id, world.GlobalTransformComponentID}, visit}
		}
		k.scans = [7]skyScan{scan(gfx.SceneAirComponentID, p.drawAir), scan(gfx.SceneFogVolumeComponentID, p.drawFogVolume),
			scan(gfx.SceneAuroraComponentID, p.drawAurora), scan(gfx.SceneSkyOpticsComponentID, p.drawOptics), scan(gfx.SceneCloudsComponentID, p.drawClouds),
			scan(gfx.ScenePostVolumeComponentID, p.drawPostVolume), scan(gfx.SceneHeatHazeComponentID, p.drawHeatHaze)}
	}
	k.moving, k.loading = false, false
	if !p.play {
		k.seconds = 0
	}
	k.packet, k.store = dst, s
	k.global = world.Read[world.GlobalTransform](ctx, s)
	k.airs, k.volumes = world.Read[gfx.SceneAir](ctx, s), world.Read[gfx.SceneFogVolume](ctx, s)
	k.auroras, k.optics = world.Read[gfx.SceneAurora](ctx, s), world.Read[gfx.SceneSkyOptics](ctx, s)
	k.clouds = world.Read[gfx.SceneClouds](ctx, s)
	k.looks, k.heat = world.Read[gfx.ScenePostVolume](ctx, s), world.Read[gfx.SceneHeatHaze](ctx, s)
	for i := range k.scans {
		s.Each(k.scans[i].with, k.scans[i].visit)
	}
	if k.loading {
		p.pending++
	}
	k.packet, k.store = nil, nil
	k.global = world.View[world.GlobalTransform, *world.GlobalTransform]{}
	k.airs, k.volumes = world.View[gfx.SceneAir, *gfx.SceneAir]{}, world.View[gfx.SceneFogVolume, *gfx.SceneFogVolume]{}
	k.auroras, k.optics = world.View[gfx.SceneAurora, *gfx.SceneAurora]{}, world.View[gfx.SceneSkyOptics, *gfx.SceneSkyOptics]{}
	k.clouds = world.View[gfx.SceneClouds, *gfx.SceneClouds]{}
	k.looks, k.heat = world.View[gfx.ScenePostVolume, *gfx.ScenePostVolume]{}, world.View[gfx.SceneHeatHaze, *gfx.SceneHeatHaze]{}
}

// pose is where to draw e this frame, as Plugin.pose has it, or nil where
// that cannot be. It is valid until the next call.
func (k *skies) pose(p *Plugin, e world.Entity) *world.GlobalTransform {
	g := k.global.Get(e)
	if g != nil && p.play {
		prev, ok := k.store.Previous(e)
		if !ok {
			k.moving = true // the first tick may place it
			return nil
		}
		if prev != *g {
			k.moving = true
			if p.alpha < 1 {
				k.blended = blend(&prev, g, max(p.alpha, 0))
				g = &k.blended
			}
		}
	}
	if g == nil || !finite3(g.Position) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) || g.Rotation.Len() == 0 {
		return nil
	}
	return g
}

func (k *skies) blown(wind mgl32.Vec3) mgl32.Vec3 {
	k.moving = k.moving || wind != (mgl32.Vec3{})
	return mgl32.Vec3{float32(float64(wind[0]) * k.seconds), float32(float64(wind[1]) * k.seconds), float32(float64(wind[2]) * k.seconds)}
}

func (p *Plugin) drawAir(e world.Entity) bool {
	k := &p.skies
	g := k.pose(p, e)
	if g == nil {
		return true
	}
	c := k.airs.Get(e)
	air := gfx.Air{Density: c.Density, Haze: c.Haze, Scale: c.Scale, Round: c.Round, Radius: c.Radius, Thickness: c.Thickness,
		Rayleigh: c.Rayleigh, Ozone: c.Ozone, Ground: c.Ground}
	if c.Round {
		air.Center = g.Position
	} else {
		air.SeaLevel = g.Position[1]
	}
	if !air.Valid() {
		return true
	}
	k.packet.Environment.Air, k.packet.Environment.Daylight.SunRadius = air, c.SunRadius
	return false
}

func (p *Plugin) drawFogVolume(e world.Entity) bool {
	k := &p.skies
	g := k.pose(p, e)
	if g == nil {
		return true
	}
	c := k.volumes.Get(e)
	box := *g
	for i := range 3 {
		box.Scale[i] *= c.Size[i]
	}
	m, ok := modelMatrix(&box)
	v := gfx.FogVolume{Shape: gfx.FogShape(c.Shape), Transform: m, Density: c.Density, Color: c.Color, Edge: c.Edge, Falloff: c.Falloff,
		Noise: c.Noise, NoiseSize: c.NoiseSize}
	if ok && v.Valid() {
		if c.Noise > 0 {
			v.Offset = k.blown(c.Wind)
		}
		k.packet.FogVolumes = append(k.packet.FogVolumes, v)
	}
	return true
}

func (p *Plugin) drawAurora(e world.Entity) bool {
	k := &p.skies
	g := k.pose(p, e)
	if g == nil {
		return true
	}
	c := k.auroras.Get(e)
	north := g.Rotation.Normalize().Rotate(mgl32.Vec3{0, 0, -1})
	a := gfx.Aurora{Strength: c.Strength, Pole: mgl32.Vec2{north[0], north[2]}, Distance: c.Distance, Color: c.Color, Crown: c.Crown, Fringe: c.Fringe,
		Time: float32(float64(c.Speed) * k.seconds)}
	if !a.Valid() {
		return true
	}
	k.moving = k.moving || c.Speed > 0 && c.Strength > 0
	k.packet.Environment.Aurora = a
	return false
}

func (p *Plugin) drawOptics(e world.Entity) bool {
	k := &p.skies
	c := k.optics.Get(e)
	o := gfx.SkyOptics{Rainbow: c.Rainbow, Halo: c.Halo, Rain: c.Rain, Ice: c.Ice}
	if !o.Valid() {
		return true
	}
	k.packet.Environment.Optics = o
	return false
}

func (p *Plugin) drawClouds(e world.Entity) bool {
	k := &p.skies
	g := k.pose(p, e)
	if g == nil {
		return true
	}
	c := k.clouds.Get(e)
	m := p.skyMapFor(c.Map)
	if m == nil {
		return true
	}
	blown := k.blown(mgl32.Vec3{c.Wind[0], 0, c.Wind[2]})
	cover := gfx.CloudCover{Map: m, Center: mgl32.Vec2{g.Position[0], g.Position[2]}, Repeat: c.Repeat, Base: g.Position[1],
		Size:      mgl32.Vec2{c.Size, c.Size * float32(m.Height) / float32(m.Width)},
		Thickness: c.Thickness, Density: c.Density, Scale: c.Scale, Offset: mgl32.Vec2{blown[0], blown[2]},
		Churn: float32(float64(c.Churn) * k.seconds), Shadow: c.Shadow, Distance: c.Distance}
	if cover.Shadow == 0 {
		cover.Shadow = -1 // the packet's 0 is all of it
	}
	if cover.Validate() != nil {
		return true
	}
	k.moving = k.moving || c.Churn > 0
	k.packet.Environment.CloudCover = cover
	return false
}

// skyMapFor returns the picture of the clouds, or nil while it loads.
func (p *Plugin) skyMapFor(g uuid.UUID) *gfx.CloudMap {
	if g == (uuid.UUID{}) {
		return nil
	}
	e := p.skies.maps[g]
	if e == nil {
		e = &skyMap{}
		if p.skies.maps == nil {
			p.skies.maps = map[uuid.UUID]*skyMap{}
		}
		p.skies.maps[g] = e
		h, err := p.reg.Request(p.scope, assets.GUID(g), assets.KindTexture)
		if err != nil {
			e.logged = true
			p.log.Error("scenerender: requesting clouds", "guid", g, "err", err)
			return nil
		}
		e.h = h
	}
	if rev, changed := p.ready(e.h, e.rev, &e.logged, "clouds", g); changed {
		if t, ok := p.reg.Texture(e.h); ok {
			e.rev = rev
			data := t.TextureData()
			m, err := p.cloudMapOf(&data)
			if err != nil {
				p.log.Error("scenerender: reading clouds", "guid", g, "err", err)
			} else {
				e.m, e.logged = m, false
			}
		}
	}
	p.skies.loading = p.skies.loading || e.m == nil && p.loading(e.h)
	return e.m
}

// skiesChanged reports whether a map arrived or was loaded again.
func (p *Plugin) skiesChanged() bool {
	for _, e := range p.skies.maps {
		if st := p.reg.Status(e.h); e.h != 0 && st.State == assets.StateReady && st.Revision != e.rev {
			return true
		}
	}
	for _, e := range p.skies.tables {
		if st := p.reg.Status(e.h); e.h != 0 && st.State == assets.StateReady && st.Revision != e.rev {
			return true
		}
	}
	return false
}

// cloudMapOf reads the first level of a texture as numbers.
// A compressed one takes a renderer that can decode it.
func (p *Plugin) cloudMapOf(d *gfx.TextureData) (*gfx.CloudMap, error) {
	if len(d.Mips) == 0 {
		return nil, fmt.Errorf("scenerender: a texture without texels")
	}
	texels := d.Mips[0]
	switch d.Format {
	case gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB:
		// Textures do not change once loaded, so the map can share it.
	default:
		r, ok := p.r.(textureDecoder)
		if !ok {
			return nil, fmt.Errorf("scenerender: the renderer cannot decode %s", d.Format)
		}
		var err error
		if texels, err = r.DecodeTexture(d); err != nil {
			return nil, err
		}
	}
	m := &gfx.CloudMap{Width: int(d.Width), Height: int(d.Height), Texels: texels}
	return m, m.Validate()
}
