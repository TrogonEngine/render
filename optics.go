package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// Rainbows and ice halos (gfx.SkyOptics): the halo is added to the sky
// before the clouds are laid over it, the rainbow after them, as the rain
// is in front. The capture of the sky gets both too.

const (
	rainbowShader    = "god3.rainbow"
	haloShader       = "god3.halo"
	rainbowEnvShader = "god3.rainbow_env"
	haloEnvShader    = "god3.halo_env"
)

type opticsStamp struct {
	drawn       bool
	look        gfx.SkyOptics
	sunDir, sun mgl32.Vec3 // toward it, and its light
	moonDir     mgl32.Vec3
	moon        mgl32.Vec3
}

func (a *opticsStamp) near(b *opticsStamp) bool {
	if !a.drawn || !b.drawn {
		return a.drawn == b.drawn
	}
	same := func(c, d mgl32.Vec3) bool { return c.Sub(d).Len() <= .02*max(c.Len(), d.Len()) }
	return a.look == b.look && a.sunDir.Sub(b.sunDir).Len() < .004 && a.moonDir.Sub(b.moonDir).Len() < .004 && same(a.sun, b.sun) && same(a.moon, b.moon)
}

// opticsMade is what the background work gives: the rows of the table
// that changed.
type opticsMade struct {
	rainbow, halo *opticsTable // nil but for the first time
	dogs          [2]*opticsTable
	at            [2]float32 // elevations of dogs
}

type opticsState struct {
	on, bow, halo   bool
	stamp, captured opticsStamp
	table           gfx.TextureID
	texels          []byte
	making          chan opticsMade
	ready           bool
	dogs            [2]float32 // elevations in the table
	u               gfx.BufferID
	g               gfx.BindGroupID
	paint, shade    gfx.TextureID // g was made with them
}

type opticsTargets struct {
	on           bool
	u            gfx.BufferID
	g, depth     gfx.BindGroupID
	paint, shade gfx.TextureID
}

func (g *opticsTargets) free(r *Renderer) {
	r.Defer(g.g.Resource())
	r.Defer(g.depth.Resource())
	r.Defer(g.u.Resource())
	*g = opticsTargets{}
}

func (s *opticsState) free(r *Renderer) {
	r.Defer(s.g.Resource())
	r.Defer(s.u.Resource())
	r.Defer(s.table.Resource())
	*s = opticsState{}
}

func opticsKey(shader string) gfx.PipelineKey {
	k := fullscreenKey(shader, 0, hdrFormat)
	k.Blend = gfx.BlendAdditive
	return k
}

// beginOptics looks at the packet's lights. It comes before lightning takes
// the moon's place.
func (r *Renderer) beginOptics(p *gfx.FramePacket) error {
	s := &r.optics
	s.on, s.bow, s.halo, s.stamp = false, false, false, opticsStamp{}
	o := p.Environment.Optics
	if o == (gfx.SkyOptics{}) || !r.builtins || p.Environment.IBL != nil {
		return nil
	}
	if !o.Valid() {
		return errors.New("render: invalid Optics")
	}
	k := opticsStamp{drawn: true, look: o}
	sun, moon := p.Sun, p.Moon
	if r.air.on {
		sun, moon = r.air.sun, r.air.moon
		var at mgl32.Vec3
		if len(p.Views) > 0 {
			at = p.Views[0].View.Inv().Col(3).Vec3()
		}
		at[1] += 400
		sun.Color, moon.Color = r.air.tables.Sunlight(at, sun), r.air.tables.Sunlight(at, moon)
	}
	up := func(l gfx.DirectionalLight) (mgl32.Vec3, mgl32.Vec3) {
		n := l.Direction.Len()
		if n == 0 || l.Color == (mgl32.Vec3{}) {
			return mgl32.Vec3{0, 1, 0}, mgl32.Vec3{}
		}
		dir := l.Direction.Mul(-1 / n)
		// Neither shows for long after the light has set.
		return dir, l.Color.Mul(min(max((dir[1]+.015)/.03, 0), 1))
	}
	k.sunDir, k.sun = up(sun)
	k.moonDir, k.moon = up(moon)
	if k.sun == (mgl32.Vec3{}) && k.moon == (mgl32.Vec3{}) {
		return nil
	}
	s.bow = o.Rainbow > 0 && (o.Rain > 0 || r.clouds.on && r.clouds.rain)
	s.halo = o.Halo > 0 && (o.Ice > 0 || r.clouds.on && r.clouds.ice)
	if !s.bow && !s.halo {
		return nil
	}
	if err := s.upload(r, &k); err != nil {
		return fmt.Errorf("render: sky optics: %w", err)
	}
	s.on = s.ready
	if s.on {
		s.stamp = k
	}
	return nil
}

func (s *opticsState) upload(r *Renderer, k *opticsStamp) (err error) {
	high := [2]float32{float32(math.Asin(float64(min(k.sunDir[1], 1)))), float32(math.Asin(float64(min(k.moonDir[1], 1))))}
	put := func(row int, t *opticsTable) {
		b := s.texels[row*8*opticsWidth:]
		for i, c := range t {
			for ch, v := range c {
				ibl.PutF16(b[8*i+2*ch:], v)
			}
		}
	}
	if s.making != nil {
		select {
		case m := <-s.making:
			s.making = nil
			if s.table == 0 {
				s.texels = make([]byte, 8*opticsWidth*opticsRows)
				if s.table, err = airTexture(r.dev, "sky.optics", opticsWidth, opticsRows, gfx.TextureCopyDst, gfx.MemTexture); err != nil {
					return err
				}
			}
			for row, t := range [opticsRows]*opticsTable{m.rainbow, m.halo, m.dogs[0], m.dogs[1]} {
				if t != nil {
					put(row, t)
				}
			}
			if err = r.dev.WriteTexture(s.table, 0, 0, s.texels); err != nil {
				return err
			}
			s.ready, s.dogs = true, m.at
		default:
		}
	}
	moved := func(i int) bool { return s.halo && math.Abs(float64(high[i]-s.dogs[i])) > .002 }
	if s.making == nil && (!s.ready || moved(0) || moved(1)) {
		c := make(chan opticsMade, 1)
		s.making = c
		first, old := !s.ready, s.dogs
		redo := [2]bool{first || moved(0), first || moved(1)}
		go func() {
			m := opticsMade{at: old}
			if first {
				m.rainbow, m.halo = rainbowTable(), haloTable()
			}
			for i := range m.dogs {
				if redo[i] {
					m.dogs[i], m.at[i] = sunDogTable(float64(max(high[i], 0))), high[i]
				}
			}
			c <- m
		}()
	}
	return nil
}

func (s *opticsState) group(r *Renderer, label string, u *gfx.BufferID, g *gfx.BindGroupID, paint, shade *gfx.TextureID) (err error) {
	nowPaint, nowShade := r.shared.white, r.cloudShade()
	if r.clouds.on {
		nowPaint = r.clouds.paint
	}
	if *g != 0 && *paint == nowPaint && *shade == nowShade {
		return nil
	}
	r.Defer(g.Resource())
	*g = 0
	if *u == 0 {
		if *u, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: gpuOpticsSkySize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	b := opticsPassBindings{Optics: *u, OpticsTable: s.table, OpticsMap: nowPaint, OpticsShade: nowShade, OpticsTile: r.shared.matSampler, OpticsClamp: r.shared.clampSampler}
	*g, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.opticsPass, Entries: b.entries()})
	*paint, *shade = nowPaint, nowShade
	return err
}

func (s *opticsState) write(r *Renderer, u gfx.BufferID, eye mgl32.Vec3) error {
	k := &s.stamp
	const (
		// Half of the light that drops scatter only bends around them.
		bowShare = .25 * .5
		// Few crystals are flawless. Of those some float level.
		haloShare = .25 * .22
		plates    = .07
	)
	// The table of sun dogs is by the angle around the vertical, on both
	// sides. The shader spreads it over a narrow band of elevations.
	dogs := float32(plates * 2 * math.Pi / (math.Sqrt(2*math.Pi) * .021))
	g := gpuOpticsSky{
		Eye: eye.Vec4(0), SunDir: k.sunDir.Vec4(dogs), SunLight: k.sun.Vec4(0), MoonDir: k.moonDir.Vec4(dogs), MoonLight: k.moon.Vec4(0),
		Look: mgl32.Vec4{bowShare * k.look.Rainbow, haloShare * k.look.Halo, .0006 * k.look.Rain, .25 * k.look.Ice},
	}
	if c := &r.clouds; c.on {
		corner := c.cover.Center.Add(c.cover.Offset).Sub(c.cover.Size.Mul(.5))
		g.Eye[3] = c.cover.Base
		g.Place = mgl32.Vec4{corner[0], corner[1], 1 / c.cover.Size[0], 1 / c.cover.Size[1]}
		g.Shade = mgl32.Vec4{c.stamp.eye[0], c.stamp.eye[2], cloudShadeWide}
		for i, b := range [3]bool{c.cover.Repeat, c.rain, c.ice} {
			if b {
				g.Map[i] = 1
			}
		}
		g.Map[3] = c.cover.Base + 1.25*c.cover.Thickness
	}
	data := make([]byte, gpuOpticsSkySize)
	g.Encode(data)
	return r.dev.WriteBuffer(u, 0, data)
}

// captureHalo and captureRainbow add them to a face of the sky's capture,
// in its pass.
func (r *Renderer) captureHalo(face uint32)    { r.captureOptics(face, r.optics.halo, haloEnvShader) }
func (r *Renderer) captureRainbow(face uint32) { r.captureOptics(face, r.optics.bow, rainbowEnvShader) }

func (r *Renderer) captureOptics(face uint32, wanted bool, shader string) {
	s := &r.optics
	if !s.on || !wanted {
		return
	}
	pipe, ok, _ := r.optional(opticsKey(shader))
	if !ok || s.g == 0 {
		r.incomplete, s.stamp.drawn = true, false // capture again when it is ready
		return
	}
	c := &r.cmds
	c.SetPipeline(pipe)
	c.SetBindGroup(0, r.shared.envSkyG)
	c.SetBindGroup(1, s.g)
	c.Draw(3, 1, 0, face)
}

// shareOptics describes them for the capture.
func (r *Renderer) shareOptics(p *gfx.FramePacket) error {
	s := &r.optics
	if !s.on {
		return nil
	}
	var eye mgl32.Vec3
	if len(p.Views) > 0 {
		eye = p.Views[0].View.Inv().Col(3).Vec3()
	}
	if err := s.group(r, "sky.optics", &s.u, &s.g, &s.paint, &s.shade); err != nil {
		return fmt.Errorf("render: sky optics: %w", err)
	}
	return s.write(r, s.u, eye)
}

func (r *Renderer) prepareOptics(v *gfx.View, t *viewTargets, i int) error {
	s, g := &r.optics, &t.optics
	g.on = s.on && v.Proj[15] == 0
	if !g.on {
		return nil
	}
	label := fmt.Sprintf("view%d.optics", i)
	err := s.group(r, label, &g.u, &g.g, &g.paint, &g.shade)
	if err == nil && g.depth == 0 {
		b := cloudDepthBindings{CloudDepth: t.depth}
		g.depth, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.cloudDepth, Entries: b.entries()})
	}
	if err != nil {
		return fmt.Errorf("render: sky optics: %w", err)
	}
	return s.write(r, g.u, v.View.Inv().Col(3).Vec3())
}

// opticsPass adds halos (bow false) or rainbows.
type opticsPass struct {
	r   *Renderer
	bow bool
}

func (p opticsPass) Name() string {
	if p.bow {
		return "rainbow"
	}
	return "halo"
}
func (opticsPass) OwnTargets() bool { return true }

func (p opticsPass) Encode(ctx *gfx.PassContext) error {
	r := p.r
	g := &r.cur.optics
	shader, wanted := haloShader, r.optics.halo
	if p.bow {
		shader, wanted = rainbowShader, r.optics.bow
	}
	if !g.on || !wanted {
		return nil
	}
	pipe, ok, failed := r.optional(r.sceneKey(opticsKey(shader), false))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		r.stats.SkippedDraws++
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, p.Name()))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, g.g)
	c.SetBindGroup(2, g.depth)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}
