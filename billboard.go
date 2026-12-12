package render

import (
	"cmp"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

const quadShader = "god3.billboard"

func quadKey() gfx.PipelineKey {
	return gfx.PipelineKey{Shader: quadShader, Topology: gfx.TriangleList, Cull: gfx.CullNone, Blend: gfx.BlendAlpha, Depth: gfx.ReverseZDepth(false), ColorFormat: hdrFormat}
}

func quadLayout() []gfx.VertexBufferLayout {
	return []gfx.VertexBufferLayout{{Stride: instanceStride, Instance: true, Attributes: []gfx.VertexAttribute{
		{Format: gfx.VertexFloat32x3, Location: 0},
		{Format: gfx.VertexFloat32x2, Offset: 12, Location: 1},
		{Format: gfx.VertexFloat32x4, Offset: 20, Location: 2},
		{Format: gfx.VertexFloat32x3, Offset: 36, Location: 3},
		{Format: gfx.VertexFloat32x3, Offset: 48, Location: 4},
	}}}
}

type quadDepth struct {
	index     int
	layer     int32
	emitter   uint32
	center, z float32
}

func compareQuads(a, b quadDepth) int {
	// The camera looks down -Z. Sort emitters first, then their particles.
	return cmp.Or(cmp.Compare(a.layer, b.layer), cmp.Compare(a.center, b.center), cmp.Compare(a.emitter, b.emitter), cmp.Compare(a.z, b.z), cmp.Compare(a.index, b.index))
}

// Append one sorted range per view after the opaque instances. Sorting
// indices leaves the shared frame packet untouched for other consumers.
func (r *Renderer) packQuads(p *gfx.FramePacket) {
	n := len(p.Billboards)
	if n == 0 {
		return
	}
	r.quadOrder = slices.Grow(r.quadOrder[:0], n)[:n]
	for j, v := range p.Views {
		z := v.View.Row(2)
		eye := v.View.Inv().Col(3).Vec3()
		for i, q := range p.Billboards {
			layer := q.Layer
			if layer != 0 && q.Right.Cross(q.Up).Dot(eye.Sub(q.Position)) < 0 {
				layer = -layer
			}
			r.quadOrder[i] = quadDepth{i, layer, q.Emitter, z.Dot(q.Center.Vec4(1)), z.Dot(q.Position.Vec4(1))}
		}
		slices.SortFunc(r.quadOrder, compareQuads)
		for k, d := range r.quadOrder {
			q := &p.Billboards[d.index]
			out := r.instData[(len(r.order)+j*n+k)*instanceStride:]
			putFloats(out, q.Position[:])
			putFloats(out[12:], q.HalfSize[:])
			putFloats(out[20:], q.Color[:])
			putFloats(out[36:], q.Right[:])
			putFloats(out[48:], q.Up[:])
		}
	}
}

type quadPass struct{ r *Renderer }

func (quadPass) OwnTargets() bool { return true }
func (quadPass) Name() string     { return "billboards" }
func (p quadPass) Encode(ctx *gfx.PassContext) error {
	n := len(ctx.Packet.Billboards)
	if n == 0 {
		return nil
	}
	pipe, ok, failed := p.r.ready(p.r.sceneKey(quadKey(), false))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		p.r.stats.SkippedDraws++
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(p.r.viewPass(ctx))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetVertexBuffer(0, p.r.instBuf, uint64(len(p.r.order)+ctx.ViewIndex*n)*instanceStride)
	c.Draw(6, uint32(n), 0, 0)
	c.EndPass()
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
	return nil
}
