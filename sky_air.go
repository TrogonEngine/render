package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
	"github.com/trogonengine/render/airlight"
)

// The physically based sky (gfx.Air). Package airlight makes the tables that
// depend on the air alone. Two more per view follow the camera and the
// lights. At the start of a frame the renderer puts the sun, the moon, the
// sky's colours and the fog that this air makes into the packet, so that
// everything that reads them agrees with the picture.

const (
	skyAirShader = "god3.sky_air"
	skyAirView   = "god3.sky_air_view"
	skyAirFar    = "god3.sky_air_far"
	skyAirVeil   = "god3.sky_air_veil"
	skyAirEnv    = "god3.sky_air_env"

	passSkyAir  gfx.PassOrder = 249 // its tables, just before the sky
	passSkyVeil gfx.PassOrder = 255

	// Sizes that shaders/sky_air.wgsl knows.
	airViewWidth, airViewHeight = 256, 128
	airFarWidth, airFarHeight   = 256, 128
	airReach                    = 128 // kilometres
)

type airState struct {
	on     bool // in this frame
	given  gfx.Air
	tables *airlight.Tables
	making chan *airlight.Tables

	through, spread gfx.TextureID
	envU            gfx.BufferID
	envG            gfx.BindGroupID
	uploaded        *airlight.Tables

	sun, moon gfx.DirectionalLight // above the air
	sky       gfx.Sky
	skyFor    airStamp
	// What the sky looked like when it was summed up and captured.
	stamp, captured airStamp
}

// airStamp is all that the sky around a point depends on.
type airStamp struct {
	tables             *airlight.Tables
	up                 mgl32.Vec3
	height             float64
	sunDir, moonDir    mgl32.Vec3
	sunColor, moonTint mgl32.Vec3
}

// near reports whether two skies differ by less than one sees in the light
// they give: a sun that moves by less than a tenth of a degree, or less
// close to the horizon, where the light changes fastest.
func (a airStamp) near(b airStamp) bool {
	if a.tables != b.tables || (a.tables == nil) != (b.tables == nil) {
		return false
	}
	if a.tables == nil {
		return true
	}
	turned := func(x, y mgl32.Vec3) bool {
		low := math.Abs(float64(x.Dot(a.up)))
		return x.Sub(y).Len() <= float32(.0004+.0014*min(1, low*4))
	}
	same := func(x, y mgl32.Vec3) bool {
		return x.Sub(y).Len() <= .01*max(x.Len(), y.Len())
	}
	return turned(a.sunDir, b.sunDir) && turned(a.moonDir, b.moonDir) && turned(a.up, b.up) &&
		same(a.sunColor, b.sunColor) && same(a.moonTint, b.moonTint) &&
		math.Abs(a.height-b.height) <= .02*max(.5, a.height)
}

// airNear reports whether a is so close to b that the tables of b may be
// drawn while those of a are made.
func airNear(a, b gfx.Air) bool {
	a, b = a.Resolved(), b.Resolved()
	near := func(x, y float32) bool { return math.Abs(float64(x-y)) <= .1*math.Abs(float64(y)) }
	three := func(x, y mgl32.Vec3) bool { return near(x[0], y[0]) && near(x[1], y[1]) && near(x[2], y[2]) }
	return near(a.Density, b.Density) && near(a.Haze, b.Haze) && three(a.Rayleigh, b.Rayleigh) && three(a.Ozone, b.Ozone) &&
		three(a.HazeScatter, b.HazeScatter) && three(a.HazeAbsorb, b.HazeAbsorb) && near(a.Anisotropy, b.Anisotropy) &&
		a.Radius == b.Radius && a.Thickness == b.Thickness && near(a.AirHeight, b.AirHeight) && near(a.HazeDeep, b.HazeDeep) && three(a.Ground, b.Ground)
}

// makeTables brings the tables up to the packet's air. They take some 20 ms
// of all processors, so air that changes a little by the frame has them made
// in the background and follows a few frames late.
func (s *airState) makeTables(a gfx.Air) {
	place := func(t *airlight.Tables) {
		// Where the planet is changes no table.
		t.Air.SeaLevel, t.Air.Scale, t.Air.Round, t.Air.Center = a.SeaLevel, a.Resolved().Scale, a.Round, a.Center
	}
	want := a
	want.SeaLevel, want.Scale, want.Round, want.Center = 0, 0, false, mgl32.Vec3{}
	select {
	case t := <-s.making:
		s.tables, s.making = t, nil
	default:
	}
	if s.tables != nil && s.given == want {
		place(s.tables)
		return
	}
	if s.tables != nil && airNear(want, s.given) {
		if s.making == nil {
			c := make(chan *airlight.Tables, 1)
			s.making, s.given = c, want
			go func() { c <- airlight.New(want) }()
		}
	} else {
		s.making = nil // what it makes is of no use
		s.tables, s.given = airlight.New(want), want
	}
	place(s.tables)
}

// applyAir puts what the packet's air does to its light into the packet. The
// packet is the renderer's until Render returns; restore gives it back.
func (r *Renderer) applyAir(p *gfx.FramePacket) (restore func(), err error) {
	s := &r.air
	env := &p.Environment
	s.on = r.builtins && env.Air.Density > 0 && env.IBL == nil
	if !s.on {
		s.stamp = airStamp{}
		if env.Air.Density != 0 && !env.Air.Valid() {
			return nil, errors.New("render: invalid Air")
		}
		return func() {}, nil
	}
	if !env.Air.Valid() {
		return nil, errors.New("render: invalid Air")
	}
	s.makeTables(env.Air)
	t := s.tables
	var eye mgl32.Vec3
	if len(p.Views) > 0 {
		eye = p.Views[0].View.Inv().Col(3).Vec3()
	}
	s.sun, s.moon = p.Sun, p.Moon
	dir := func(v mgl32.Vec3) mgl32.Vec3 {
		if l := v.Len(); l > 0 {
			return v.Mul(1 / l)
		}
		return v
	}
	up, height := t.Place(eye)
	s.stamp = airStamp{t, up, height, dir(p.Sun.Direction), dir(p.Moon.Direction), p.Sun.Color, p.Moon.Color}
	if !s.skyFor.near(s.stamp) {
		s.sky, s.skyFor = t.Sky(eye, s.sun, s.moon), s.stamp
	}

	if err := s.upload(r, p); err != nil {
		return nil, fmt.Errorf("render: sky: %w", err)
	}

	fog := p.Fog
	sky, medium, haze := env.Sky, env.Fog, env.Daylight.Haze
	p.Sun.Color, p.Moon.Color = t.Sunlight(eye, s.sun), t.Sunlight(eye, s.moon)
	if p.Sun.Color == (mgl32.Vec3{}) {
		p.Sun.Shadows = false // it has set
	}
	light := airlight.Ambient(s.sky)
	tint := func(c mgl32.Vec3) mgl32.Vec3 { return mgl32.Vec3{c[0] * light[0], c[1] * light[1], c[2] * light[2]} }
	env.Sky, env.Daylight.Haze = s.sky, 0
	env.Fog.Color, p.Fog.Color = tint(env.Fog.Color), tint(p.Fog.Color)
	return func() {
		p.Sun, p.Moon, p.Fog = s.sun, s.moon, fog
		env.Sky, env.Fog, env.Daylight.Haze = sky, medium, haze
	}, nil
}

// fillFrame leaves the authored sky's fields to the clouds alone, which take
// their light from them.
func (s *airState) fillFrame(f *gpuFrame, p *gfx.FramePacket) {
	if s.on {
		f.Daylight, f.Zenith[3] = mgl32.Vec4{}, p.Environment.Daylight.StarAngle
		f.AirVeil = s.veil(f.CameraPos.Vec3())
	}
}

// veil is the loss per metre around a point, and how fast it thins there.
func (s *airState) veil(at mgl32.Vec3) mgl32.Vec4 {
	a := s.tables.Air
	_, h := s.tables.Place(at)
	air, haze := math.Exp(-max(h, 0)/float64(a.AirHeight)), math.Exp(-max(h, 0)/float64(a.HazeDeep))
	var loss mgl32.Vec3
	thins := 0.
	for i := range loss {
		x, y := air*float64(a.Rayleigh[i]), haze*float64(a.Haze*(a.HazeScatter[i]+a.HazeAbsorb[i]))
		loss[i] = float32(x + y)
		thins += (x/float64(a.AirHeight) + y/float64(a.HazeDeep)) / max(x+y, 1e-12) / 3
	}
	km := a.Scale / 1000
	return loss.Mul(a.Density * km).Vec4(float32(thins) * km)
}

func (r *Renderer) skyChanged(sky gfx.Sky) bool {
	if r.air.on || r.air.captured.tables != nil {
		return !r.air.stamp.near(r.air.captured)
	}
	return sky != r.shared.envSky
}

func (r *Renderer) envSkyKey() gfx.PipelineKey {
	if r.air.on {
		return fullscreenKey(skyAirEnv, 0, hdrFormat)
	}
	return fullscreenKey(envSkyShader, 0, hdrFormat)
}

// uniform is the sky around a camera.
func (s *airState) uniform(eye mgl32.Vec3, disc float32) gpuSkyAir {
	t := s.tables
	a := t.Air
	up, height := t.Place(eye)
	side := up.Cross(mgl32.Vec3{0, 0, 1})
	if side.Len() < .1 {
		side = up.Cross(mgl32.Vec3{1, 0, 0})
	}
	d := a.Density
	loss := a.HazeScatter.Add(a.HazeAbsorb).Mul(d * a.Haze)
	out := gpuSkyAir{
		Eye:      up.Vec4(float32(height)),
		Shape:    mgl32.Vec4{a.Radius, a.Thickness, 1 / a.AirHeight, 1 / a.HazeDeep},
		Rayleigh: a.Rayleigh.Mul(d).Vec4(a.Anisotropy),
		Haze:     a.HazeScatter.Mul(d * a.Haze).Vec4(a.Scale / 1000),
		HazeLoss: loss.Vec4(airReach),
		Ozone:    a.Ozone.Mul(d).Vec4(0),
		Ground:   a.Ground.Vec4(0),
		Side:     side.Normalize().Vec4(0),
	}
	light := func(l *gfx.DirectionalLight, disc float32) (dir, color mgl32.Vec4) {
		size := l.Direction.Len()
		if size == 0 || l.Color == (mgl32.Vec3{}) {
			return mgl32.Vec4{}, mgl32.Vec4{0, 0, 0, -1}
		}
		angle := l.Angle
		if angle == 0 {
			angle = gfx.DefaultSunAngle
		}
		angle = max(angle, 0) / 2
		if disc == 0 {
			disc = angle
		}
		return l.Direction.Mul(-1 / size).Vec4(angle), l.Color.Vec4(disc)
	}
	out.Sun, out.SunLight = light(&s.sun, disc)
	out.Moon, out.MoonLight = light(&s.moon, 0)
	return out
}

func (s *airState) write(r *Renderer, u gfx.BufferID, eye mgl32.Vec3, p *gfx.FramePacket, tables bool) error {
	g := s.uniform(eye, min(.5, max(0, p.Environment.Daylight.SunRadius)))
	if tables {
		g.Ozone[3] = 1
	}
	g.Encode(r.smallData[:gpuSkyAirSize])
	return r.dev.WriteBuffer(u, 0, r.smallData[:gpuSkyAirSize])
}

func airTexture(dev gfx.Device, label string, w, h uint32, usage gfx.TextureUsage, tag gfx.MemoryTag) (gfx.TextureID, error) {
	return dev.CreateTexture(&gfx.TextureDesc{Label: label, Width: w, Height: h, Format: hdrFormat, Usage: gfx.TextureSampled | usage, Tag: tag})
}

// upload makes the shared objects, and writes the tables that changed.
func (s *airState) upload(r *Renderer, p *gfx.FramePacket) error {
	var err error
	if s.through == 0 {
		if s.through, err = airTexture(r.dev, "sky.through", airlight.ThroughWidth, airlight.ThroughHeight, gfx.TextureCopyDst, gfx.MemTexture); err != nil {
			return err
		}
	}
	if s.spread == 0 {
		if s.spread, err = airTexture(r.dev, "sky.spread", airlight.SpreadSize, airlight.SpreadSize, gfx.TextureCopyDst, gfx.MemTexture); err != nil {
			return err
		}
	}
	if s.envG == 0 {
		if s.envU, s.envG, err = r.airGroup("sky.env", s.envU, r.shared.white, r.shared.white); err != nil {
			return err
		}
	}
	if s.uploaded != s.tables {
		texels := func(v []mgl32.Vec3) []byte {
			b := make([]byte, 8*len(v))
			for i, c := range v {
				for k := range 3 {
					ibl.PutF16(b[8*i+2*k:], c[k])
				}
				ibl.PutF16(b[8*i+6:], 1)
			}
			return b
		}
		if err := r.dev.WriteTexture(s.through, 0, 0, texels(s.tables.Through)); err != nil {
			return err
		}
		if err := r.dev.WriteTexture(s.spread, 0, 0, texels(s.tables.Spread)); err != nil {
			return err
		}
		s.uploaded = s.tables
	}
	var eye mgl32.Vec3
	if len(p.Views) > 0 {
		eye = p.Views[0].View.Inv().Col(3).Vec3()
	}
	return s.write(r, s.envU, eye, p, false)
}

// airGroup makes a uniform, unless u is one, and a group with it.
func (r *Renderer) airGroup(label string, u gfx.BufferID, view, far gfx.TextureID) (gfx.BufferID, gfx.BindGroupID, error) {
	var err error
	if u == 0 {
		if u, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: gpuSkyAirSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return 0, 0, err
		}
	}
	b := skyAirPassBindings{Air: u, AirThrough: r.air.through, AirSpread: r.air.spread, AirView: view, AirFar: far, AirSampler: r.shared.clampSampler}
	g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.skyAir, Entries: b.entries()})
	return u, g, err
}

func (s *airState) free(r *Renderer) {
	r.Defer(s.envG.Resource())
	r.Defer(s.envU.Resource())
	r.Defer(s.through.Resource())
	r.Defer(s.spread.Resource())
	*s = airState{}
}

type airTargets struct {
	on         bool // in this frame
	ready      bool // its tables are drawn in this frame
	view, far  gfx.TextureID
	uniform    gfx.BufferID
	make, draw gfx.BindGroupID
	depth      gfx.BindGroupID
}

func (a *airTargets) free(r *Renderer) {
	for _, g := range []gfx.BindGroupID{a.make, a.draw, a.depth} {
		r.Defer(g.Resource())
	}
	r.Defer(a.uniform.Resource())
	r.Defer(a.view.Resource())
	r.Defer(a.far.Resource())
	*a = airTargets{}
}

func (a *airTargets) create(r *Renderer, t *viewTargets, label string) error {
	var err error
	if a.view, err = airTexture(r.dev, label+".sky", airViewWidth, airViewHeight, gfx.TextureRenderTarget, gfx.MemRenderTarget); err != nil {
		return err
	}
	if a.far, err = airTexture(r.dev, label+".air", airFarWidth, airFarHeight, gfx.TextureRenderTarget, gfx.MemRenderTarget); err != nil {
		return err
	}
	if a.uniform, a.make, err = r.airGroup(label+".air", 0, r.shared.white, r.shared.white); err != nil {
		return err
	}
	if _, a.draw, err = r.airGroup(label+".air", a.uniform, a.view, a.far); err != nil {
		return err
	}
	b := skyAirDepthBindings{AirDepth: t.depth}
	a.depth, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".air_depth", Layout: r.lay.skyAirDepth, Entries: b.entries()})
	return err
}

func skyAirKey() gfx.PipelineKey {
	k := skyKey()
	k.Shader = skyAirShader
	return k
}

func skyVeilKey() gfx.PipelineKey {
	k := fullscreenKey(skyAirVeil, 0, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

// airKeys are the pipelines of a view with the physical sky. The first frame
// that has one asks for them, and they are built in the background.
func (r *Renderer) airKeys() [4]gfx.PipelineKey {
	return [4]gfx.PipelineKey{fullscreenKey(skyAirView, 0, hdrFormat), fullscreenKey(skyAirFar, 0, hdrFormat),
		r.sceneKey(skyAirKey(), false), r.sceneKey(skyVeilKey(), false)}
}

// prepareSkyAir makes or drops a view's tables.
func (r *Renderer) prepareSkyAir(p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	a := &t.air
	a.on, a.ready = false, false
	if !r.air.on {
		if a.uniform != 0 {
			a.free(r)
		}
		return nil
	}
	if a.depth == 0 {
		a.free(r)
		if err := a.create(r, t, fmt.Sprintf("view%d", i)); err != nil {
			a.free(r)
			return fmt.Errorf("render: sky: %w", err)
		}
	}
	a.ready = true
	for _, k := range r.airKeys() {
		_, ok, failed := r.optional(k)
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			a.ready = false
		}
	}
	a.on = a.ready // until then the old way to draw a sky shows it from the capture
	return r.air.write(r, a.uniform, v.View.Inv().Col(3).Vec3(), p, a.ready)
}

// skyAirPass draws the two tables of the view.
type skyAirPass struct{ r *Renderer }

func (skyAirPass) Name() string     { return "sky-tables" }
func (skyAirPass) OwnTargets() bool { return true }

func (p skyAirPass) Encode(ctx *gfx.PassContext) error {
	r, a := p.r, &p.r.cur.air
	if !a.on || !a.ready {
		return nil
	}
	for _, e := range []struct {
		shader string
		target gfx.TextureID
	}{{skyAirView, a.view}, {skyAirFar, a.far}} {
		pipe, ok, _ := r.ready(fullscreenKey(e.shader, 0, hdrFormat))
		if !ok {
			return errBuiltinFailed
		}
		c := ctx.Cmds
		c.BeginPass(gfx.RenderPassDesc{Label: "sky.tables", Color: gfx.ColorAttachment{Target: e.target}})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, a.make)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	return nil
}

func (r *Renderer) drawSkyAir(ctx *gfx.PassContext, t *viewTargets) error {
	pipe, ok, failed := r.ready(r.sceneKey(skyAirKey(), false))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.viewPass(ctx))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.air.draw)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
	return nil
}

// skyVeilPass puts the air in front of the opaque scene.
type skyVeilPass struct{ r *Renderer }

func (skyVeilPass) Name() string     { return "sky-air" }
func (skyVeilPass) OwnTargets() bool { return true }

func (p skyVeilPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.air.on {
		return nil
	}
	pipe, ok, failed := r.ready(r.sceneKey(skyVeilKey(), false))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "sky.air"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.air.draw)
	c.SetBindGroup(2, t.air.depth)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}
