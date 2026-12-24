package scenerender

import (
	"cmp"
	"encoding/binary"
	"errors"
	"slices"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
)

// Optional extension of gfx.Renderer. Without it a cloth is drawn at rest.
type clothMaker interface {
	NewCloth(render.ClothDesc) (*render.Cloth, error)
}

// sceneCloth is the sheet of an entity with gfx.cloth.
type sceneCloth struct {
	cloth  *render.Cloth
	mesh   uuid.UUID
	rev    uint32
	made   gfx.SceneCloth // the settings it was made with, without the wind
	failed bool
	pinned bool
	moved  bool
	base   mgl32.Vec3 // its space is the world about this point
	used   bool
}

type clothBody struct {
	at mgl32.Vec3
	c  render.ClothCollider
}

type sceneCloths struct {
	list   map[uuid.UUID]*sceneCloth
	bodies []clothBody
	near   []clothBody
}

func (k *sceneCloths) forget() { *k = sceneCloths{} }

func (k *sceneCloths) free() error {
	var err error
	for _, c := range k.list {
		if c.cloth != nil {
			err = errors.Join(err, c.cloth.Close())
		}
	}
	k.forget()
	return err
}

func (k *sceneCloths) begin() {
	k.bodies = k.bodies[:0]
	for _, c := range k.list {
		c.used = false
	}
}

// sweep closes the sheets of entities that are gone.
func (p *Plugin) sweepCloths() {
	for id, c := range p.cloths.list {
		if !c.used {
			if c.cloth != nil {
				_ = c.cloth.Close()
			}
			delete(p.cloths.list, id)
		}
	}
}

func (p *Plugin) drawClothBody(e world.Entity) bool {
	c, g := p.clothBodies.Get(e), p.pose(e)
	if g == nil || !finite3(g.Position) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) || g.Rotation.Len() == 0 || !finite3(c.Half) || !finite(c.Radius) || !finite(c.Friction) {
		return true
	}
	id := p.store.ID(e)
	body := render.ClothCollider{ID: max(binary.LittleEndian.Uint64(id[8:]), 1), Rotation: g.Rotation, Radius: max(c.Radius, 0), Friction: max(c.Friction, 0)}
	for i, h := range c.Half {
		body.Half[i] = max(h, 0)
	}
	p.cloths.bodies = append(p.cloths.bodies, clothBody{g.Position, body})
	return true
}

// clothFor brings the entity's sheet to the time of the packet.
func (p *Plugin) clothFor(e world.Entity, mi *gfx.MeshInstance, me *meshEntry, g *world.GlobalTransform, m mgl32.Mat4) *sceneCloth {
	s := p.clothes.Get(e)
	if s == nil {
		return nil
	}
	maker, ok := p.r.(clothMaker)
	if !ok {
		return nil
	}
	id := p.store.ID(e)
	c := p.cloths.list[id]
	made := *s
	made.Wind, made.Gust = mgl32.Vec3{}, 0
	if c == nil || c.mesh != mi.Mesh || c.rev != me.rev || c.made != made {
		if c != nil && c.cloth != nil {
			_ = c.cloth.Close()
		}
		if p.cloths.list == nil {
			p.cloths.list = make(map[uuid.UUID]*sceneCloth)
		}
		c = &sceneCloth{mesh: mi.Mesh, rev: me.rev, made: made, base: g.Position}
		p.cloths.list[id] = c
		if err := p.makeCloth(maker, c, me, m); err != nil {
			c.failed = true
			p.log.Error("scenerender: cloth", "entity", id, "mesh", mi.Mesh, "err", err)
		}
	}
	c.used = true
	if c.failed {
		return nil
	}
	p.snapshot.transient = true
	p.moving = p.moving || p.play
	// A capture shows the sheet as the last frame left it.
	if p.capture != nil && c.moved {
		return c
	}
	f := render.ClothFrame{Wind: s.Wind, Gust: max(s.Gust, 0)}
	if p.play {
		f.Seconds = p.skies.seconds
	}
	if c.pinned {
		at := m
		at.SetCol(3, m.Col(3).Vec3().Sub(c.base).Vec4(1))
		f.Attachments = []mgl32.Mat4{at}
	}
	k := &p.cloths
	k.near = append(k.near[:0], k.bodies...)
	if len(k.near) > 32 {
		eye := g.Position
		if !c.pinned {
			eye = c.base.Add(c.cloth.Transform().Col(3).Vec3())
		}
		gap := func(b *clothBody) float32 { return b.at.Sub(eye).Len() - b.c.Half.Len() - b.c.Radius }
		slices.SortFunc(k.near, func(a, b clothBody) int { return cmp.Or(cmp.Compare(gap(&a), gap(&b)), cmp.Compare(a.c.ID, b.c.ID)) })
		k.near = k.near[:32]
	}
	for _, b := range k.near {
		b.c.Position = b.at.Sub(c.base)
		f.Colliders = append(f.Colliders, b.c)
	}
	if err := c.cloth.Step(f); err != nil {
		c.failed = true
		p.log.Error("scenerender: cloth", "entity", id, "err", err)
		return nil
	}
	c.moved = true
	return c
}

func (c *sceneCloth) place() mgl32.Mat4 {
	return mgl32.Translate3D(c.base.Elem()).Mul4(c.cloth.Transform())
}

func (p *Plugin) makeCloth(maker clothMaker, c *sceneCloth, me *meshEntry, m mgl32.Mat4) error {
	asset, ok := p.reg.Mesh(me.h)
	if !ok {
		return errors.New("the mesh is not loaded")
	}
	d, err := asset.MeshData()
	if err != nil {
		return err
	}
	d.LODs, d.Meshlets = nil, nil
	if d.Format == gfx.MeshPosNormalUVTangentUV1Color { // the sheet has no use for the rest
		n := d.Format.Floats()
		out := make([]float32, 0, len(d.Vertices)/n*gfx.MeshFullVertexFloats)
		for i := 0; i < len(d.Vertices); i += n {
			out = append(out, d.Vertices[i:i+gfx.MeshFullVertexFloats]...)
		}
		d.Vertices, d.Format = out, gfx.MeshPosNormalUVTangent
	}
	s := &c.made
	desc := render.ClothDesc{Mesh: &d, Weight: s.Weight, Stretch: s.Stretch, Shear: s.Shear, Bend: s.Bend, Damping: s.Damping, Drag: s.Drag, Thickness: s.Thickness, SelfCollision: s.SelfCollision}
	if s.PinMin != s.PinMax {
		n := d.Format.Floats()
		for i := 0; i*n < len(d.Vertices); i++ {
			v := d.Vertices[i*n:]
			in := true
			for k := range 3 {
				in = in && v[k] >= min(s.PinMin[k], s.PinMax[k]) && v[k] <= max(s.PinMin[k], s.PinMax[k])
			}
			if in {
				desc.Pins = append(desc.Pins, render.ClothPin{Vertex: uint32(i)})
			}
		}
	}
	c.pinned = len(desc.Pins) > 0
	desc.Start = m
	desc.Start.SetCol(3, mgl32.Vec4{0, 0, 0, 1})
	c.cloth, err = maker.NewCloth(desc)
	return err
}
