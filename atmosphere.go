package render

import (
	"cmp"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Programs of the fog and decal passes, and the passes' places between the
// slots: decals lie on the opaque scene, fog covers both and the sky.
const (
	fogShader   = "god3.fog"
	decalShader = "god3.decal"

	passDecals gfx.PassOrder = 240
	passFog    gfx.PassOrder = 260
)

// defaultDecalAngle is the widest angle of a decal that sets none.
const defaultDecalAngle = 70 * math.Pi / 180

// decalStride is the size of a decal in the decal buffer: the rows of its
// transform and of the inverse, its colour and parameters.
const decalStride = 128

func fogKey() gfx.PipelineKey {
	k := fullscreenKey(fogShader, 0, hdrFormat)
	k.Blend = gfx.BlendAlpha
	return k
}

// decalKey draws the far faces of a decal's box, so that it also shows to a
// camera inside the box. The first two feature bits match [LitShader].
func decalKey(features uint32) gfx.PipelineKey {
	k := fullscreenKey(decalShader, features, hdrFormat)
	k.Cull, k.Blend = gfx.CullFront, gfx.BlendAlpha
	return k
}

func decalLayout() []gfx.VertexBufferLayout {
	l := gfx.VertexBufferLayout{Stride: decalStride, Instance: true}
	for i := range uint32(decalStride / 16) {
		l.Attributes = append(l.Attributes, gfx.VertexAttribute{Format: gfx.VertexFloat32x4, Offset: i * 16, Location: i})
	}
	return []gfx.VertexBufferLayout{l}
}

// optional is ready for a pipeline that few scenes need: the first use
// requests it in the background, and the frame goes without meanwhile.
func (r *Renderer) optional(key gfx.PipelineKey) (id gfx.PipelineID, ok, failed bool) {
	key, _ = r.readyLight(key)
	if _, st := r.cache.state(key); st == pipeMissing {
		r.cache.Request(key)
		r.incomplete = true
		return 0, false, false
	}
	return r.ready(key)
}

func finite(v ...float32) bool {
	for _, x := range v {
		if x-x != 0 {
			return false
		}
	}
	return true
}

// fillFog writes the packet's fog into r.frame. Fog that is not finite is
// no fog.
func (r *Renderer) fillFog(p *gfx.FramePacket) {
	g := &p.Fog
	f := &r.frame
	if !(g.Density > 0) || !finite(g.Color[0], g.Color[1], g.Color[2], g.Density, g.Falloff, g.Height, g.Start, g.MaxOpacity, g.Sun) {
		return
	}
	falloff := max(g.Falloff, 0)
	// The density where the camera is; the shader follows it along the ray.
	// Far below the fog's height it stops growing, rather than overflow.
	at := g.Density * float32(math.Exp(float64(min(max(-falloff*(f.CameraPos[1]-g.Height), -40), 40))))
	f.Fog = mgl32.Vec4{at, falloff, max(g.Start, 0), max(g.Sun, 0)}
	f.FogColor = g.Color.Vec4(min(orOne(max(g.MaxOpacity, 0)), 1))
}

// fogPass covers the scene and its background with the packet's fog.
type fogPass struct{ r *Renderer }

func (fogPass) Name() string     { return "fog" }
func (fogPass) OwnTargets() bool { return true }

func (p fogPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if r.frame.Fog[0] <= 0 {
		return nil
	}
	pipe, ok, failed := r.optional(r.sceneKey(fogKey(), false))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "fog"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.aoGroup)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}

// colorPass is a render pass on the context's colour target alone, for
// passes that read the view's depth.
func (r *Renderer) colorPass(ctx *gfx.PassContext, label string) gfx.RenderPassDesc {
	return gfx.RenderPassDesc{Label: label, Width: ctx.Width, Height: ctx.Height,
		Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor}}
}

// decalState is the frame's decals in drawing order.
type decalState struct {
	surface  surfaceState
	filter   DecalFilter
	channels func(gfx.Decal) DecalChannels
	order    []int32      // indices of the packet's decals
	bound    []mgl32.Vec4 // the bounding sphere of each in order
	data     []byte
	resident []byte
	buf      gfx.BufferID
	cap      int
}

func (d *decalState) free(r *Renderer) {
	d.surface.release(r)
	if d.surface.layout != 0 {
		r.Defer(d.surface.layout.Resource())
	}
	if d.buf != 0 {
		r.Defer(d.buf.Resource())
	}
	*d = decalState{}
}

func decalFade(angle float32) (float32, float32) {
	if angle <= 0 {
		angle = defaultDecalAngle
	}
	angle = min(angle, math.Pi)
	least := float32(math.Cos(float64(angle)))
	full := float32(math.Cos(float64(angle) * .75))
	return least, 1 / max(full-least, 1e-4)
}

func (d *decalState) channelBits(g gfx.Decal) DecalChannels {
	active := DecalAll
	if d.channels != nil {
		active &= d.channels(g)
	}
	return active
}

// prepareDecals sorts the packet's decals and uploads them. One whose box
// is flat or not finite, or whose material is gone, is left out.
func (r *Renderer) prepareDecals(p *gfx.FramePacket) error {
	r.stats.Decals = gfx.DecalStats{}
	d := &r.decals
	d.surface.count = 0
	d.order, d.bound, d.data = d.order[:0], d.bound[:0], d.data[:0]
	for i := range p.Decals {
		g := &p.Decals[i]
		det := g.Transform.Mat3().Det()
		if _, ok := r.material(g.Material); ok && det != 0 && finite(g.Transform[:]...) && finite(det, 1/det, g.MaxAngle) && finite(g.Color[:]...) {
			d.order = append(d.order, int32(i))
		}
	}
	if len(d.order) == 0 {
		return nil
	}
	slices.SortStableFunc(d.order, func(a, b int32) int { return cmp.Compare(p.Decals[a].Order, p.Decals[b].Order) })
	if d.surface.selectBox != nil {
		if err := d.surface.prepare(r, p); err != nil || len(d.order) == 0 {
			return err
		}
	}
	d.data = slices.Grow(d.data, len(d.order)*decalStride)[:len(d.order)*decalStride]
	for k, i := range d.order {
		g := &p.Decals[i]
		// The decal shader expects RGBA. A neural cutout's regular
		// visibility group contains only R8, so bind its colour proxy.
		mat, _ := r.material(g.Material)
		if mat.neuralGroup != 0 && mat.proxyGroup == 0 && (mat.mask || mat.blend) && r.neural.resident[mat.maps.BaseColorTex].coverage != 0 {
			var err error
			mat.proxyGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "decal.proxy", Layout: r.lay.material, Entries: mat.maps.entries()})
			if err != nil {
				return err
			}
		}
		m := g.Transform
		inv := m.Inv()
		if m.Mat3().Det() < 0 {
			// Mirror the cube, which looks the same, to keep its faces' winding.
			m[0], m[1], m[2] = -m[0], -m[1], -m[2]
		}
		center := m.Col(3).Vec3()
		d.bound = append(d.bound, center.Vec4((m.Col(0).Vec3().Len()+m.Col(1).Vec3().Len()+m.Col(2).Vec3().Len())/2))
		least, scale := decalFade(g.MaxAngle)
		out := d.data[k*decalStride:]
		for row := range 3 {
			a, b := m.Row(row), inv.Row(row)
			putFloats(out[row*16:], a[:])
			putFloats(out[48+row*16:], b[:])
		}
		putFloats(out[96:], g.Color[:])
		putF32(out[112:], least)
		putF32(out[116:], scale)
		putF32(out[120:], float32(probeFor(p, center)))
		active := d.channelBits(*g)
		putF32(out[124:], float32(active))
	}
	if len(d.order) > d.cap {
		n := max(16, d.cap)
		for n < len(d.order) {
			n *= 2
		}
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "decals", Size: uint64(n) * decalStride,
			Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		if d.buf != 0 {
			r.Defer(d.buf.Resource())
		}
		d.buf, d.cap = buf, n
		d.resident = d.resident[:0]
	}
	return writeResidentRecords(r.dev, d.buf, &d.resident, d.data, decalStride)
}

// decalPass projects the packet's decals onto the opaque scene.
type decalPass struct{ r *Renderer }

func (decalPass) Name() string     { return "decals" }
func (decalPass) OwnTargets() bool { return true }

func (p decalPass) Encode(ctx *gfx.PassContext) error {
	r, t, d := p.r, p.r.cur, &p.r.decals
	c := ctx.Cmds
	open, drawn := false, d.surface.count
	decalGroup := t.decalGroup
	if d.filter.Receiver != nil && len(d.order) > 0 {
		if err := r.drawReceivers(ctx); err != nil {
			return err
		}
		decalGroup = t.receivers.group
	}
	var bound gfx.PipelineID
	var group gfx.BindGroupID
	first, count := 0, 0 // decals with the bound pipeline and material, not yet drawn
	flush := func() {
		if count > 0 {
			c.SetVertexBuffer(0, d.buf, uint64(first)*decalStride)
			c.Draw(36, uint32(count), 0, 0)
			count = 0
		}
	}
	for k, i := range d.order {
		if !t.frustum.contains(d.bound[k]) {
			continue
		}
		if drawn == gfx.MaxDecals {
			r.stats.Decals.Overflow++
			continue
		}
		m, _ := r.material(ctx.Packet.Decals[i].Material)
		var features uint32
		if m.builtinPBR() {
			features = m.lit.Features & (LitUnlit | LitNormalMap)
		}
		if d.filter.Receiver != nil && (d.filter.Projector == nil || d.filter.Projector(ctx.Packet.Decals[i])) {
			features |= 1 << 2 // FILTER_RECEIVERS
		}
		pipe, ok, failed := r.optional(r.sceneKey(decalKey(features), false))
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			r.stats.SkippedDraws++
			continue
		}
		if !open {
			open = true
			c.BeginPass(r.colorPass(ctx, "decals"))
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, t.litGroup)
			c.SetBindGroup(3, decalGroup)
		}
		binding := m.group
		if m.proxyGroup != 0 {
			binding = m.proxyGroup
		}
		if pipe != bound || binding != group || first+count != k {
			flush()
			first = k
			if pipe != bound {
				c.SetPipeline(pipe)
			}
			if binding != group {
				c.SetBindGroup(2, binding)
			}
			bound, group = pipe, binding
		}
		count++
		drawn++
	}
	if open {
		flush()
		c.EndPass()
		ctx.ColorLoad = gfx.LoadKeep
	}
	r.stats.Decals.Drawn += drawn
	return nil
}
