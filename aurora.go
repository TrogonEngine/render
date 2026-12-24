package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// The aurora (gfx.Aurora). Once a frame a small picture of the shape of its
// curtains is drawn (god3.aurora_shape). Each view follows its rays through
// them at half its size, without noise, so that nothing swims or flickers,
// and adds that to the sky under the clouds.

const (
	auroraShapeShader = "god3.aurora_shape"
	auroraShader      = "god3.aurora"
	auroraDrawShader  = "god3.aurora_draw"
	auroraEnvShader   = "god3.aurora_env"
	auroraWidth       = 2048
	auroraRows        = 4
	auroraUnit        = .07 // the light of a curtain of strength 1
	auroraRefresh     = .2  // seconds between captures for reflections
)

type auroraStamp struct {
	drawn bool
	look  gfx.Aurora
	power float32
}

func (a *auroraStamp) near(b *auroraStamp) bool {
	if !a.drawn || !b.drawn {
		return a.drawn == b.drawn
	}
	x, y := a.look, b.look
	x.Time, y.Time, x.Strength, y.Strength = 0, 0, 0, 0
	return x == y && math.Abs(float64(a.look.Time-b.look.Time)) < auroraRefresh && math.Abs(float64(a.power-b.power)) <= .02*float64(max(a.power, b.power))
}

type auroraState struct {
	on              bool
	stamp, captured auroraStamp
	shape           gfx.TextureID
	u               gfx.BufferID
	make, g         gfx.BindGroupID // to draw the shape, and to see it
}

type auroraTargets struct {
	on          bool
	light       gfx.TextureID
	draw, depth gfx.BindGroupID
}

func (g *auroraTargets) free(r *Renderer) {
	r.Defer(g.draw.Resource())
	r.Defer(g.depth.Resource())
	r.Defer(g.light.Resource())
	*g = auroraTargets{}
}

func (s *auroraState) free(r *Renderer) {
	r.Defer(s.make.Resource())
	r.Defer(s.g.Resource())
	r.Defer(s.u.Resource())
	r.Defer(s.shape.Resource())
	*s = auroraState{}
}

func auroraEnvKey() gfx.PipelineKey {
	k := fullscreenKey(auroraEnvShader, 0, hdrFormat)
	k.Blend = gfx.BlendAdditive
	return k
}

func (r *Renderer) auroraKeys() [2]gfx.PipelineKey {
	draw := fullscreenKey(auroraDrawShader, 0, hdrFormat)
	draw.Blend = gfx.BlendAdditive
	return [2]gfx.PipelineKey{fullscreenKey(auroraShader, 0, hdrFormat), r.sceneKey(draw, false)}
}

func (r *Renderer) auroraGroup(label string, shape, view gfx.TextureID) (gfx.BindGroupID, error) {
	b := auroraPassBindings{Aurora: r.aurora.u, AuroraShape: shape, AuroraView: view, AuroraClamp: r.shared.clampSampler}
	return r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.auroraPass, Entries: b.entries()})
}

// beginAurora makes what the packet's aurora needs.
func (r *Renderer) beginAurora(p *gfx.FramePacket) error {
	s := &r.aurora
	s.on, s.stamp = false, auroraStamp{}
	a := p.Environment.Aurora
	if a == (gfx.Aurora{}) || !r.builtins || p.Environment.IBL != nil {
		return nil
	}
	if !a.Valid() {
		return errors.New("render: invalid Aurora")
	}
	power := auroraUnit * a.Strength
	if sun := r.air.sun; r.air.on && sun.Color != (mgl32.Vec3{}) && sun.Direction.Len() > 0 {
		// It shows from the end of civil twilight on.
		up := -sun.Direction[1] / sun.Direction.Len()
		t := min(max((-.05-up)/.13, 0), 1)
		power *= t * t * (3 - 2*t)
	}
	if power <= 0 {
		return nil
	}
	if s.shape == 0 {
		if err := s.create(r); err != nil {
			s.free(r)
			return fmt.Errorf("render: aurora: %w", err)
		}
	}
	s.on, s.stamp = true, auroraStamp{true, a.Resolved(), power}
	return nil
}

func (s *auroraState) create(r *Renderer) (err error) {
	if s.shape, err = airTexture(r.dev, "aurora.shape", auroraWidth, auroraRows, gfx.TextureRenderTarget, gfx.MemRenderTarget); err != nil {
		return err
	}
	if s.u, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "aurora", Size: gpuAuroraSkySize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
		return err
	}
	if s.make, err = r.auroraGroup("aurora.shape", r.shared.white, r.shared.white); err != nil {
		return err
	}
	s.g, err = r.auroraGroup("aurora", s.shape, r.shared.white)
	return err
}

// shapeAurora draws its curtains in plan.
func (r *Renderer) shapeAurora() error {
	s := &r.aurora
	if !s.on {
		return nil
	}
	pipe, ok, failed := r.optional(fullscreenKey(auroraShapeShader, 0, hdrFormat))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		r.incomplete, s.on, s.stamp = true, false, auroraStamp{}
		return nil
	}
	a := &s.stamp.look
	g := gpuAuroraSky{
		Color: a.Color.Vec4(0), Crown: a.Crown.Vec4(0), Fringe: a.Fringe.Vec4(0),
		Pole: mgl32.Vec4{a.Pole[0], a.Pole[1], s.stamp.power, float32(math.Mod(float64(a.Time), 1e5))},
		// The first is the main one. The others hang behind it.
		Place:  mgl32.Vec4{a.Distance, a.Distance + 62, a.Distance + 155, a.Distance - 85},
		Weight: mgl32.Vec4{1, .6, .75, .3},
	}
	data := make([]byte, gpuAuroraSkySize)
	g.Encode(data)
	if err := r.dev.WriteBuffer(s.u, 0, data); err != nil {
		return fmt.Errorf("render: aurora: %w", err)
	}
	c := &r.cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "aurora.shape", Color: gfx.ColorAttachment{Target: s.shape}})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, r.shared.envSkyG)
	c.SetBindGroup(1, s.make)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	return nil
}

// captureAurora adds it to a face of the sky's capture, in its pass.
func (r *Renderer) captureAurora(face uint32) {
	s := &r.aurora
	if !s.on {
		return
	}
	pipe, ok, _ := r.optional(auroraEnvKey())
	if !ok {
		r.incomplete, s.stamp.drawn = true, false // capture again when it is ready
		return
	}
	c := &r.cmds
	c.SetPipeline(pipe)
	c.SetBindGroup(0, r.shared.envSkyG)
	c.SetBindGroup(1, s.g)
	c.Draw(3, 1, 0, face)
}

func (r *Renderer) prepareAurora(v *gfx.View, t *viewTargets, i int) (err error) {
	g := &t.aurora
	g.on = r.aurora.on && v.Proj[15] == 0
	if !g.on || g.light != 0 {
		return nil
	}
	label := fmt.Sprintf("view%d.aurora", i)
	if g.light, err = airTexture(r.dev, label, (t.w+1)/2, (t.h+1)/2, gfx.TextureRenderTarget, gfx.MemRenderTarget); err == nil {
		if g.draw, err = r.auroraGroup(label, r.aurora.shape, g.light); err == nil {
			b := cloudDepthBindings{CloudDepth: t.depth}
			g.depth, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.cloudDepth, Entries: b.entries()})
		}
	}
	if err != nil {
		g.free(r)
		return fmt.Errorf("render: aurora: %w", err)
	}
	return nil
}

type auroraPass struct{ r *Renderer }

func (auroraPass) Name() string     { return "aurora" }
func (auroraPass) OwnTargets() bool { return true }

func (p auroraPass) Encode(ctx *gfx.PassContext) error {
	r, g := p.r, &p.r.cur.aurora
	if !g.on {
		return nil
	}
	var pipes [2]gfx.PipelineID
	for i, k := range r.auroraKeys() {
		pipe, ok, failed := r.optional(k)
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			r.stats.SkippedDraws++
			return nil
		}
		pipes[i] = pipe
	}
	c := ctx.Cmds
	for i, group := range [2]gfx.BindGroupID{r.aurora.g, g.draw} {
		if i == 0 {
			c.BeginPass(gfx.RenderPassDesc{Label: "aurora", Color: gfx.ColorAttachment{Target: g.light}})
		} else {
			c.BeginPass(r.colorPass(ctx, "aurora.draw"))
		}
		c.SetPipeline(pipes[i])
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, group)
		c.SetBindGroup(2, g.depth)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}
