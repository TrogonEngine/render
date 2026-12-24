package scenerender

import (
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// fittedCapsules are a mesh's own, made when a gfx.capsule_shadow first
// asks: few meshes ever need them.
type fittedCapsules struct {
	caps  []gfx.JointCapsule
	rev   uint32
	valid bool
}

func (p *Plugin) capsulesOf(g uuid.UUID, me *meshEntry) []gfx.JointCapsule {
	f := &me.capsules
	if f.valid && f.rev == me.rev {
		return f.caps
	}
	m, ok := p.reg.Mesh(me.h)
	if !ok {
		return nil
	}
	*f = fittedCapsules{rev: me.rev, valid: true}
	data, err := m.MeshData()
	if err != nil {
		return nil // reported when the mesh uploaded
	}
	if me.skinned {
		data.Skin = p.cfg.Skin(g)
	}
	f.caps = gfx.FitCapsules(&data)
	return f.caps
}

// drawCapsules adds the soft shadows of an entity drawn with palette at m.
func (p *Plugin) drawCapsules(e world.Entity, g uuid.UUID, me *meshEntry, palette uint32, m mgl32.Mat4) {
	c := p.capsules.Get(e)
	if c == nil || !(c.Strength > 0) || !(c.Scale > 0) {
		return
	}
	// The kept snapshot follows instances, not what hangs on their joints.
	p.snapshot.transient = true
	first := len(p.packet.Capsules)
	p.packet.AddCapsules(p.capsulesOf(g, me), palette, m, gfx.Capsule{Strength: c.Strength, Light: c.Light, Angle: c.Angle})
	for i := range p.packet.Capsules[first:] {
		p.packet.Capsules[first+i].Radius *= c.Scale
	}
}
