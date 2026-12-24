package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/airlight"
	"github.com/trogonengine/render/bc"
)

// Painted clouds (gfx.CloudCover). Each view marches them at half its size,
// blends them with the last frame and lays them over the opaque scene. Once
// a frame their shadow is drawn on a plane at their base, where everything
// lit by the sun or the moon looks it up, and the capture of the sky takes
// them in, which reflections and rays see.

const (
	cloudMarchShader = "god3.cloud_march"
	cloudBlendShader = "god3.cloud_blend"
	cloudDrawShader  = "god3.cloud_draw"
	cloudShadeShader = "god3.cloud_shade"
	cloudEnvShader   = "god3.cloud_env"

	passClouds    gfx.PassOrder = 256 // after the air in front of the scene
	passCloudDraw gfx.PassOrder = 257

	cloudShadeSize = 512
	// Half the width of the shadow plane that has the finest detail.
	cloudShadeWide = 3000
	planetRadius   = 6.36e6
)

type cloudState struct {
	on     bool // in this frame
	wanted bool // the views' groups have the shadow from now on
	waits  bool // for the pipeline of the shadow
	cover  gfx.CloudCover

	making chan [cloudNoiseLayers][cloudNoiseMips][]byte
	noise  gfx.TextureID
	ready  bool // the noise is there

	paint         gfx.TextureID
	width, height int
	from          *gfx.CloudMap
	version       uint64
	rain, ice     bool // anywhere on it

	shade gfx.TextureID
	u     gfx.BufferID // for the shadow and the capture
	g     gfx.BindGroupID

	stamp, shaded, captured cloudStamp
	brdf                    uint64 // the version of the BRDF that the shadow holds
}

// cloudStamp is what the clouds look like from the ground.
type cloudStamp struct {
	drawn                          bool
	cover                          gfx.CloudCover
	version                        uint64
	flash                          int // how bright lightning is
	eye                            mgl32.Vec3
	sunDir, moonDir                mgl32.Vec3
	sunLow, sunHigh, moon, up, low mgl32.Vec3
}

// near reports whether two skies look alike in the light they give.
func (a *cloudStamp) near(b *cloudStamp) bool {
	if a.drawn != b.drawn || !a.drawn {
		return a.drawn == b.drawn
	}
	x, y := a.cover, b.cover
	moved := x.Center.Add(x.Offset).Sub(y.Center.Add(y.Offset))
	x.Offset, x.Center, x.Churn, y.Offset, y.Center, y.Churn = mgl32.Vec2{}, mgl32.Vec2{}, 0, mgl32.Vec2{}, mgl32.Vec2{}, 0
	same := func(c, d mgl32.Vec3) bool { return c.Sub(d).Len() <= .02*max(c.Len(), d.Len()) }
	return x == y && a.version == b.version && a.flash == b.flash && moved.Len() < .04*x.Scale && a.eye.Sub(b.eye).Len() < .05*x.Base+.02*x.Thickness &&
		a.sunDir.Sub(b.sunDir).Len() < .004 && a.moonDir.Sub(b.moonDir).Len() < .004 &&
		same(a.sunLow, b.sunLow) && same(a.sunHigh, b.sunHigh) && same(a.moon, b.moon) && same(a.up, b.up) && same(a.low, b.low)
}

type cloudTargets struct {
	on         bool
	raw        gfx.TextureID
	last       [2]gfx.TextureID
	uniform    gfx.BufferID
	march      gfx.BindGroupID
	air        gfx.TextureID // march was made with it
	blend      [2]gfx.BindGroupID
	draw       [2]gfx.BindGroupID
	depth      gfx.BindGroupID
	paint      gfx.TextureID // so were all of them
	write      int
	prior, now fogCamera
	place, old [2]float64 // of the map, in the whole world
}

func (g *cloudTargets) free(r *Renderer) {
	for _, id := range []gfx.BindGroupID{g.march, g.blend[0], g.blend[1], g.draw[0], g.draw[1], g.depth} {
		r.Defer(id.Resource())
	}
	r.Defer(g.uniform.Resource())
	for _, id := range []gfx.TextureID{g.raw, g.last[0], g.last[1]} {
		r.Defer(id.Resource())
	}
	*g = cloudTargets{}
}

func (s *cloudState) free(r *Renderer) {
	r.Defer(s.g.Resource())
	r.Defer(s.u.Resource())
	for _, id := range []gfx.TextureID{s.noise, s.paint, s.shade} {
		r.Defer(id.Resource())
	}
	*s = cloudState{}
}

func cloudDrawKey() gfx.PipelineKey {
	k := fullscreenKey(cloudDrawShader, 0, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

func cloudEnvKey() gfx.PipelineKey {
	k := fullscreenKey(cloudEnvShader, 0, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

func (r *Renderer) cloudKeys() [3]gfx.PipelineKey {
	return [3]gfx.PipelineKey{fullscreenKey(cloudMarchShader, 0, hdrFormat), fullscreenKey(cloudBlendShader, 0, hdrFormat), r.sceneKey(cloudDrawKey(), false)}
}

// cloudShade is what the groups of the lit passes hold for the shadow.
func (r *Renderer) cloudShade() gfx.TextureID {
	if r.clouds.shade != 0 {
		return r.clouds.shade
	}
	return r.shared.white
}

// litBRDF is the table of the BRDF for the lit passes, which with painted
// clouds shares its picture with their shadow.
func (r *Renderer) litBRDF() gfx.TextureID {
	if r.clouds.wanted {
		return r.clouds.shade
	}
	return r.shared.brdf
}

// beginClouds uploads the packet's map. The clouds take the place of the
// packet's CloudLayer, which restore gives back.
func (r *Renderer) beginClouds(p *gfx.FramePacket) (restore func(), err error) {
	s := &r.clouds
	s.on, s.waits, s.stamp = false, false, cloudStamp{}
	restore = func() {}
	c := &p.Environment.CloudCover
	if c.Map == nil || !r.builtins {
		return restore, nil
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	s.cover = c.Resolved()
	if err := s.upload(r, c.Map); err != nil {
		return nil, fmt.Errorf("render: clouds: %w", err)
	}
	if !s.ready {
		return restore, nil
	}
	if !s.wanted {
		// The lit passes read the shadow's picture from now on, so it must be
		// drawn in this frame.
		if _, ok, failed := r.optional(fullscreenKey(cloudShadeShader, 0, hdrFormat)); failed {
			return nil, errBuiltinFailed
		} else if !ok {
			s.waits = true
			return restore, nil
		}
		s.wanted = true
		for i := range r.views {
			r.freeTargets(&r.views[i], false)
		}
		r.views = r.views[:0]
		if err := r.remakeLitGroups(); err != nil {
			return nil, err
		}
	}
	s.on = true
	s.stamp = s.look(r, p)
	layer := p.Environment.Clouds
	p.Environment.Clouds = gfx.CloudLayer{}
	return func() { p.Environment.Clouds = layer }, nil
}

func (s *cloudState) upload(r *Renderer, m *gfx.CloudMap) (err error) {
	if !s.ready {
		if s.making == nil {
			c := make(chan [cloudNoiseLayers][cloudNoiseMips][]byte, 1)
			s.making = c
			go func() { c <- makeCloudNoise() }()
		}
		select {
		case n := <-s.making:
			s.making = nil
			if s.noise == 0 {
				if s.noise, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "clouds.noise", Width: cloudNoiseSize, Height: cloudNoiseSize, Format: gfx.FormatRGBA8Unorm,
					Usage: gfx.TextureSampled | gfx.TextureCopyDst, Dimension: gfx.TextureDim2DArray, Layers: cloudNoiseLayers, MipLevels: cloudNoiseMips, Tag: gfx.MemTexture}); err != nil {
					return err
				}
			}
			for layer := range n {
				for mip, data := range n[layer] {
					if err = r.dev.WriteTexture(s.noise, uint32(mip), uint32(layer), data); err != nil {
						return err
					}
				}
			}
		default:
			return nil // the frame is incomplete
		}
		if s.shade == 0 {
			if s.shade, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "clouds.shadow", Width: cloudShadeSize, Height: cloudShadeSize, Format: hdrFormat,
				Usage: gfx.TextureSampled | gfx.TextureRenderTarget, Tag: gfx.MemRenderTarget}); err != nil {
				return err
			}
		}
	}
	if s.paint == 0 || s.width != m.Width || s.height != m.Height {
		r.Defer(s.paint.Resource())
		r.Defer(s.g.Resource())
		s.paint, s.g, s.from = 0, 0, nil
		if s.paint, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "clouds.map", Width: uint32(m.Width), Height: uint32(m.Height), Format: gfx.FormatRGBA8Unorm,
			Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}); err != nil {
			return err
		}
		s.width, s.height = m.Width, m.Height
	}
	if s.from != m || s.version != m.Version {
		if err = r.dev.WriteTexture(s.paint, 0, 0, m.Texels); err != nil {
			return err
		}
		s.from, s.version, s.rain, s.ice = m, m.Version, false, false
		for i := 0; i < len(m.Texels); i += 4 {
			t := m.Texels[i : i+4 : i+4]
			s.rain, s.ice = s.rain || t[0] > 0 && t[3] > 0, s.ice || t[0] > 0 && t[1] > 183
		}
	}
	if s.g == 0 {
		if s.u, s.g, err = s.group(r, "clouds", s.u, r.shared.brdf, r.shared.white); err != nil {
			return err
		}
	}
	s.ready = true
	return nil
}

func (s *cloudState) group(r *Renderer, label string, u gfx.BufferID, last, other gfx.TextureID) (gfx.BufferID, gfx.BindGroupID, error) {
	var err error
	if u == 0 {
		if u, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: gpuCloudSkySize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return 0, 0, err
		}
	}
	b := cloudPassBindings{Clouds: u, CloudMap: s.paint, CloudNoise: s.noise, CloudTile: r.shared.matSampler, CloudClamp: r.shared.clampSampler, CloudLast: last, CloudOther: other}
	g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.cloudPass, Entries: b.entries()})
	return u, g, err
}

// look works out the light on the clouds.
func (s *cloudState) look(r *Renderer, p *gfx.FramePacket) cloudStamp {
	c := &s.cover
	out := cloudStamp{drawn: true, cover: *c, version: s.version}
	if len(p.Views) > 0 {
		out.eye = p.Views[0].View.Inv().Col(3).Vec3()
	}
	toward := func(l *gfx.DirectionalLight) mgl32.Vec3 {
		if n := l.Direction.Len(); n > 0 && l.Color != (mgl32.Vec3{}) {
			return l.Direction.Mul(-1 / n)
		}
		return mgl32.Vec3{0, -1, 0}
	}
	out.sunLow, out.sunHigh, out.moon = p.Sun.Color, p.Sun.Color, p.Moon.Color
	sun, moon := &p.Sun, &p.Moon
	if a := &r.air; a.on {
		// The sun still shines up there when it has set on the ground.
		sun, moon = &a.sun, &a.moon
		at := func(h float32) mgl32.Vec3 { return mgl32.Vec3{out.eye[0], h, out.eye[2]} }
		out.sunLow, out.sunHigh = a.tables.Sunlight(at(c.Base), a.sun), a.tables.Sunlight(at(c.Base+c.Thickness), a.sun)
		out.moon = a.tables.Sunlight(at(c.Base+.5*c.Thickness), a.moon)
	}
	out.sunDir, out.moonDir = toward(sun), toward(moon)
	sky := skyOf(p)
	out.up, out.low = sky.Zenith.Mul(.55).Add(sky.Horizon.Mul(.45)), airlight.Ambient(sky).Mul(.3).Add(sky.Ground.Mul(.7))
	return out
}

func (s *cloudState) uniform(r *Renderer, eye mgl32.Vec3, intensity float32, steps, pixel float32) gpuCloudSky {
	k, c := &s.stamp, &s.cover
	corner := c.Center.Add(c.Offset).Sub(c.Size.Mul(.5))
	drift := c.Center.Add(c.Offset)
	flag := func(b bool) float32 {
		if b {
			return 1
		}
		return 0
	}
	radius, km := float32(planetRadius), float32(.001)
	if r.air.on {
		a := r.air.tables.Air
		radius, km = a.Radius*1000*1000/a.Scale, a.Scale/1000
	}
	info, flashes := r.strikes.flashes()
	return gpuCloudSky{
		FlashInfo: info, Flashes: flashes,
		Place:     mgl32.Vec4{corner[0], corner[1], 1 / c.Size[0], 1 / c.Size[1]},
		Layer:     mgl32.Vec4{c.Base, c.Thickness, c.Density, 1 / (4 * c.Scale)},
		Drift:     mgl32.Vec4{drift[0], drift[1], c.Churn, flag(c.Repeat)},
		Look:      mgl32.Vec4{c.Distance, 1 / (2 * radius), flag(s.rain), flag(s.ice)},
		SunLow:    k.sunLow.Vec4(0),
		SunHigh:   k.sunHigh.Vec4(steps),
		SunDir:    k.sunDir.Vec4(0),
		MoonLight: k.moon.Vec4(km),
		MoonDir:   k.moonDir.Vec4(.5),
		Sky:       k.up.Mul(intensity).Vec4(cloudShadeWide),
		Ground:    k.low.Mul(intensity).Vec4(pixel),
		Eye:       eye.Vec4(1),
		Shade:     mgl32.Vec4{k.eye[0], k.eye[2]},
	}
}

func (s *cloudState) write(r *Renderer, u gfx.BufferID, g *gpuCloudSky) error {
	data := make([]byte, gpuCloudSkySize)
	g.Encode(data)
	return r.dev.WriteBuffer(u, 0, data)
}

// DecodeTexture returns the first level of a texture as rows of RGBA8, for a
// caller that wants a compressed one's numbers, such as a map of clouds.
func (r *Renderer) DecodeTexture(d *gfx.TextureData) ([]byte, error) {
	if len(d.Mips) == 0 {
		return nil, fmt.Errorf("render: %q has no texels", d.Label)
	}
	if !d.Format.IsCompressed() {
		return nil, fmt.Errorf("render: %s is not compressed", d.Format)
	}
	return bc.Decode(d.Format, d.Width, d.Height, d.Mips[0])
}

// shadeClouds draws the shadow when the clouds or the lights moved, and the
// BRDF beside it when that changed, also in a frame without clouds.
func (r *Renderer) shadeClouds() error {
	s := &r.clouds
	if !s.wanted {
		return nil
	}
	now := s.shaded
	if s.on {
		// The capture is coarse. Detail in it would only sparkle in water.
		g := s.uniform(r, s.stamp.eye, 1, 64, 3/float32(r.cfg.ProbeSize))
		if err := s.write(r, s.u, &g); err != nil {
			return fmt.Errorf("render: clouds: %w", err)
		}
		now = s.stamp
		now.flash = 0
	}
	if s.shaded == now && s.brdf == r.shared.brdfVersion {
		return nil
	}
	pipe, ok, failed := r.optional(fullscreenKey(cloudShadeShader, 0, hdrFormat))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		s.shaded = cloudStamp{}
		return nil
	}
	c := &r.cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "clouds.shadow", Color: gfx.ColorAttachment{Target: s.shade}})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, r.shared.envSkyG)
	c.SetBindGroup(1, s.g)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	s.shaded, s.brdf = now, r.shared.brdfVersion
	return nil
}

// captureClouds adds them to a face of the sky's capture, in its pass.
func (r *Renderer) captureClouds(face uint32) {
	s := &r.clouds
	if !s.on {
		return
	}
	pipe, ok, _ := r.optional(cloudEnvKey())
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

func (s *cloudState) fillFrame(f *gpuFrame, lightning bool) {
	if !s.on || !s.shaded.drawn {
		return
	}
	c := &s.cover
	f.CloudShade = mgl32.Vec4{s.shaded.eye[0], s.shaded.eye[2], c.Base, 1 / c.Thickness}
	f.CloudShadeLook = mgl32.Vec4{cloudShadeWide, c.Shadow, c.Shadow, 1}
	if lightning {
		f.CloudShadeLook[2] = 0 // it comes from below them
	}
}

func (g *cloudTargets) create(r *Renderer, t *viewTargets, label string) (err error) {
	s := &r.clouds
	for _, id := range []*gfx.TextureID{&g.raw, &g.last[0], &g.last[1]} {
		if *id, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".clouds", Width: (t.w + 1) / 2, Height: (t.h + 1) / 2, Format: hdrFormat,
			Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
	}
	for i := range g.last {
		if g.uniform, g.blend[i], err = s.group(r, label+".clouds", g.uniform, g.last[1-i], g.raw); err != nil {
			return err
		}
		if _, g.draw[i], err = s.group(r, label+".clouds", g.uniform, g.last[i], r.shared.white); err != nil {
			return err
		}
	}
	b := cloudDepthBindings{CloudDepth: t.depth}
	g.depth, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".clouds", Layout: r.lay.cloudDepth, Entries: b.entries()})
	g.paint = s.paint
	return err
}

// prepareClouds makes a view's targets and describes its clouds.
func (r *Renderer) prepareClouds(p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	s, g := &r.clouds, &t.clouds
	g.on, g.now = false, fogCamera{}
	if !s.on || v.Proj[15] != 0 {
		return nil
	}
	for _, k := range r.cloudKeys() {
		_, ok, failed := r.optional(k)
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			return nil
		}
	}
	if g.paint != s.paint {
		g.free(r)
		if err := g.create(r, t, fmt.Sprintf("view%d", i)); err != nil {
			g.free(r)
			return fmt.Errorf("render: clouds: %w", err)
		}
	}
	air := r.shared.white
	if t.air.on {
		air = t.air.far
	}
	if g.march == 0 || g.air != air {
		r.Defer(g.march.Resource())
		var err error
		if _, g.march, err = s.group(r, "clouds", g.uniform, r.shared.white, air); err != nil {
			return fmt.Errorf("render: clouds: %w", err)
		}
		g.air = air
	}
	eye := v.View.Inv().Col(3).Vec3()
	steps := float32(96)
	if r.low() {
		steps = 48
	}
	u := s.uniform(r, eye, orOne(p.Environment.Intensity), steps, 2/(v.Proj[5]*float32(t.h)))
	if t.air.on && eye[1]*u.MoonLight[3] < .15*r.air.tables.Air.Thickness {
		u.SunDir[3] = 1
	}
	frame := r.stats.Frames + 1
	o := v.Lens.Origin
	g.place = [2]float64{float64(u.Drift[0]) + o[0], float64(u.Drift[1]) + o[2]}
	g.now = fogCamera{frame: frame, clip: v.Proj.Mul4(v.View), eye: eye, origin: o}
	u.MoonDir[3] = float32(math.Mod(float64(frame)*.6180339887, 1))
	if clip, _, ok := g.prior.before(v, frame); ok {
		u.Prior, u.SunLow[3] = clip, .93
		u.Shade[2], u.Shade[3] = float32(g.place[0]-g.old[0]), float32(g.place[1]-g.old[1])
	}
	g.on = true
	return s.write(r, g.uniform, &u)
}

func (g *cloudTargets) finish(frame uint64, complete bool) {
	if complete && g.on && g.now.frame == frame {
		g.prior, g.old, g.write = g.now, g.place, 1-g.write
	} else {
		g.prior = fogCamera{}
	}
}

// cloudPass marches a view's clouds and blends in the last frame's.
type cloudPass struct{ r *Renderer }

func (cloudPass) Name() string     { return "clouds" }
func (cloudPass) OwnTargets() bool { return true }

func (p cloudPass) Encode(ctx *gfx.PassContext) error {
	r, g := p.r, &p.r.cur.clouds
	if !g.on {
		return nil
	}
	keys := r.cloudKeys()
	c := ctx.Cmds
	for i, e := range [...]struct {
		target gfx.TextureID
		group  gfx.BindGroupID
	}{{g.raw, g.march}, {g.last[g.write], g.blend[g.write]}} {
		pipe, ok, _ := r.ready(keys[i])
		if !ok {
			return errBuiltinFailed
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "clouds", Color: gfx.ColorAttachment{Target: e.target}})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, e.group)
		c.SetBindGroup(2, g.depth)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	return nil
}

// cloudDrawPass lays them over the opaque scene and the sky.
type cloudDrawPass struct{ r *Renderer }

func (cloudDrawPass) Name() string     { return "cloud-draw" }
func (cloudDrawPass) OwnTargets() bool { return true }

func (p cloudDrawPass) Encode(ctx *gfx.PassContext) error {
	r, g := p.r, &p.r.cur.clouds
	if !g.on {
		return nil
	}
	pipe, ok, _ := r.ready(r.cloudKeys()[2])
	if !ok {
		return errBuiltinFailed
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "clouds.draw"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, g.draw[g.write])
	c.SetBindGroup(2, g.depth)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}
