package render

import (
	"errors"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// The passes of lens flare and halation (look_light.wgsl, lens_flare.wgsl).

const (
	smallShader  = "trogon.look_small"
	acrossShader = "trogon.halation_across"
	downShader   = "trogon.halation_down"
	tilesShader  = "trogon.flare_tiles"
	cutShader    = "trogon.flare_cut"
	flareShader  = "trogon.flare"
	cellsShader  = "trogon.local_cells"
	blurShader   = "trogon.local_blur"

	flareTilesX, flareTilesY = 32, 18 // ACROSS and DOWN in lens_flare.wgsl
	flareSprites             = 10     // SPRITES
)

func lightPrograms() []builtinProgram {
	groups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.lookLightPass} }
	return []builtinProgram{
		{smallShader, "look_light.wgsl", "vs_main", "fs_small", groups, false, nil},
		{acrossShader, "look_light.wgsl", "vs_main", "fs_across", groups, false, nil},
		{downShader, "look_light.wgsl", "vs_main", "fs_down", groups, false, nil},
		{tilesShader, "lens_flare.wgsl", "vs_main", "fs_tiles", groups, false, nil},
		{cutShader, "lens_flare.wgsl", "vs_main", "fs_cut", groups, false, nil},
		{cellsShader, "local_exposure.wgsl", "vs_main", "fs_cells", groups, false, nil},
		{blurShader, "local_exposure.wgsl", "vs_main", "fs_blur", groups, false, nil},
		{flareShader, "lens_flare.wgsl", "vs_sprite", "fs_sprite", groups, false, nil},
	}
}

func flareKey() gfx.PipelineKey {
	k := fullscreenKey(flareShader, 0, hdrFormat)
	k.Topology, k.Blend = gfx.TriangleStrip, gfx.BlendAdditive
	return k
}

// lookTexture is a render target of a look, made when first needed.
type lookTexture struct {
	id           gfx.TextureID
	w, h, tw, th uint32 // the part drawn, and all of it
}

func (x *lookTexture) make(r *Renderer, label string, w, h, tw, th uint32) (err error) {
	x.w, x.h = w, h
	if x.id != 0 && x.tw == tw && x.th == th {
		return nil
	}
	r.Defer(x.id.Resource())
	x.tw, x.th = tw, th
	x.id, err = r.lensTexture(label, tw, th)
	return err
}

// inverse is the size as the shaders want it.
func (x *lookTexture) inverse() mgl32.Vec4 {
	return mgl32.Vec4{1 / float32(x.w), 1 / float32(x.h), 1 / float32(x.tw), 1 / float32(x.th)}
}

// lookSource is a group 1 of a look's passes, kept while its textures stay.
type lookSource struct {
	id    gfx.BindGroupID
	bound lookLightPassBindings
}

func (s *lookSource) get(r *Renderer, t *viewTargets, from, more gfx.TextureID) (gfx.BindGroupID, error) {
	white := r.shared.white
	or := func(id gfx.TextureID) gfx.TextureID {
		if id == 0 {
			return white
		}
		return id
	}
	b := lookLightPassBindings{Look: t.look.u, LightScene: t.hdr, LightAir: or(t.look.airFrom), LightExposure: or(t.lens.exposure),
		LightFrom: or(from), LightMore: or(more), LightSampler: r.shared.clampSampler}
	if s.id != 0 && s.bound == b {
		return s.id, nil
	}
	g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.light", Layout: r.lay.lookLightPass, Entries: b.entries()})
	if err != nil {
		return 0, err
	}
	r.Defer(s.id.Resource())
	s.id, s.bound = g, b
	return g, nil
}

func (s *lookSource) free(r *Renderer) {
	r.Defer(s.id.Resource())
	*s = lookSource{}
}

// lightTargets are what the passes of one view draw into.
type lightTargets struct {
	small, across, tiles, cut, glow, sums, cells lookTexture
	groups                                       [8]lookSource
}

func (l *lightTargets) free(r *Renderer) {
	for i := range l.groups {
		l.groups[i].free(r)
	}
	for _, x := range []*lookTexture{&l.small, &l.across, &l.tiles, &l.cut, &l.glow, &l.sums, &l.cells} {
		r.Defer(x.id.Resource())
	}
	*l = lightTargets{}
}

// fillLight describes a look's flare and halation, and makes their textures.
func (r *Renderer) fillLight(g *gpuCameraLook, t *viewTargets, v *gfx.View) error {
	p, l := &r.look.now, &t.look.light
	local := localExposure(p)
	if p.Flare.Strength == 0 && p.Halation.Strength == 0 && !local {
		return nil
	}
	quarter := func(n uint32) uint32 { return max((n+3)/4, 1) }
	if err := l.small.make(r, "camera.small", quarter(t.nativeW), quarter(t.nativeH), quarter(t.nativeBW), quarter(t.nativeBH)); err != nil {
		return err
	}
	g.SmallSize, g.Flare = l.small.inverse(), mgl32.Vec4{0, 1e9}
	if local {
		const w, h = 16 * 32, 18 // the slices of local_exposure.wgsl
		if err := errors.Join(l.sums.make(r, "camera.local_sums", w, h, w, h), l.cells.make(r, "camera.local_cells", w, h, w, h)); err != nil {
			return err
		}
		e := &p.LocalExposure
		g.Info[3], g.LocalExposure = 1, mgl32.Vec4{e.Shadows, e.Highlights, e.Detail}
	}
	if p.Flare.Strength == 0 && p.Halation.Strength == 0 {
		return nil
	}
	if err := l.glow.make(r, "camera.glow", (t.nativeW+1)/2, (t.nativeH+1)/2, (t.nativeBW+1)/2, (t.nativeBH+1)/2); err != nil {
		return err
	}
	g.Info[2] = 1
	g.GlowSize = l.glow.inverse()
	if f := &p.Flare; f.Strength > 0 {
		if err := l.tiles.make(r, "camera.flare_tiles", 2*flareTilesX, flareTilesY, 2*flareTilesX, flareTilesY); err != nil {
			return err
		}
		if err := l.cut.make(r, "camera.flare_cut", 1, 1, 1, 1); err != nil {
			return err
		}
		iris := v.Optics.Iris
		if iris == (gfx.Iris{}) || !validIris(iris) {
			iris = gfx.Iris{Blades: 8, Rotation: .2, Roundness: .3}
		}
		if iris.Squeeze == 0 {
			iris.Squeeze = 1
		}
		rays := iris.Blades
		if rays%2 == 1 {
			rays *= 2
		}
		g.Flare = mgl32.Vec4{f.Strength, f.Threshold, 1 + f.Ghosts, 1 + f.Halo}
		g.FlareLook = mgl32.Vec4{1 + f.Burst, f.Size, float32(rays), float32(math.Mod(float64(iris.Rotation), 2*math.Pi))}
		g.FlareIris = mgl32.Vec4{float32(iris.Blades), iris.Roundness, iris.Squeeze, iris.CatEye}
		g.FlareColor = f.Color.Vec4(0)
		g.FlareSun = r.sunInView(v)
	}
	if h := &p.Halation; h.Strength > 0 {
		if err := l.across.make(r, "camera.halation", l.small.w, l.small.h, l.small.tw, l.small.th); err != nil {
			return err
		}
		g.Halation = h.Color.Mul(.65 * h.Strength).Vec4(h.Threshold)
		// Red reaches the layer farthest from the light, and so spreads the
		// most. A tap for every texel is enough.
		red := max(h.Radius*float32(l.small.h), .35)
		g.HalationSpread = mgl32.Vec4{red, .62 * red, .4 * red, min(float32(math.Ceil(float64(2.6*red))), 28)}
	}
	return nil
}

// sunInView is where the disc of the sun is in the picture (flare_sun). A real
// one is ten thousand times brighter than the sky draws it, and a lens shows
// about the root of that.
func (r *Renderer) sunInView(v *gfx.View) mgl32.Vec4 {
	const gain = 70
	f := &r.frame
	toward := f.SunDir.Vec3().Mul(-1)
	p := v.Proj.Mul4(v.View).Mul4x1(toward.Vec4(0))
	light := f.SunColor[0] + f.SunColor[1] + f.SunColor[2]
	if p[3] <= 1e-4 || light <= 0 || f.Horizon[3] > .5 {
		return mgl32.Vec4{-9, -9, 0, 1}
	}
	radius := max(gfx.DefaultSunAngle/2, f.Daylight[3])
	return mgl32.Vec4{.5 + .5*p[0]/p[3], .5 - .5*p[1]/p[3], 1.3*radius*mgl32.Abs(v.Proj[5])/2 + .003, gain}
}

func localExposure(p *PostProcess) bool { return p.LocalExposure != (gfx.LocalExposure{}) }

// drawLight fills the glow and the cells of local exposure. It reports false while a pipeline is being built.
func (r *Renderer) drawLight(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	p, l := &r.look.now, &t.look.light
	flare, halo, local := p.Flare.Strength > 0, p.Halation.Strength > 0, localExposure(p)
	if !flare && !halo && !local {
		return true, nil
	}
	ready, broken := true, false
	want := func(use bool, k gfx.PipelineKey) (id gfx.PipelineID) {
		if use {
			var ok, failed bool
			id, ok, failed = r.optional(k)
			ready, broken = ready && ok, broken || failed
		}
		return id
	}
	key := func(shader string) gfx.PipelineKey { return fullscreenKey(shader, 0, hdrFormat) }
	small, across, down := want(true, key(smallShader)), want(halo, key(acrossShader)), want(halo, key(downShader))
	tiles, cut, sprites := want(flare, key(tilesShader)), want(flare, key(cutShader)), want(flare, flareKey())
	sums, blur := want(local, key(cellsShader)), want(local, key(blurShader))
	if broken {
		return false, errBuiltinFailed
	}
	if !ready {
		return false, nil
	}
	pass := func(label string, pipe gfx.PipelineID, group int, from, more gfx.TextureID, to *lookTexture) error {
		g, err := l.groups[group].get(r, t, from, more)
		if err != nil {
			return err
		}
		drawLayer(ctx, label, to.id, pipe, g, to.w, to.h)
		return nil
	}
	if err := pass("camera.small", small, 0, 0, 0, &l.small); err != nil {
		return false, err
	}
	if local {
		if err := errors.Join(pass("local.cells", sums, 6, l.small.id, 0, &l.sums), pass("local.blur", blur, 7, l.sums.id, 0, &l.cells)); err != nil {
			return false, err
		}
	}
	load := gfx.LoadClear
	if halo {
		if err := pass("halation.across", across, 1, l.small.id, 0, &l.across); err != nil {
			return false, err
		}
		if err := pass("halation.down", down, 2, l.across.id, l.small.id, &l.glow); err != nil {
			return false, err
		}
		load = gfx.LoadKeep
	}
	if flare {
		if err := pass("flare.tiles", tiles, 3, l.small.id, 0, &l.tiles); err != nil {
			return false, err
		}
		if err := pass("flare.cut", cut, 4, l.tiles.id, 0, &l.cut); err != nil {
			return false, err
		}
		g, err := l.groups[5].get(r, t, l.tiles.id, l.cut.id)
		if err != nil {
			return false, err
		}
		c := ctx.Cmds
		c.BeginPass(gfx.RenderPassDesc{Label: "flare", Color: gfx.ColorAttachment{Target: l.glow.id, Load: load}, Width: l.glow.w, Height: l.glow.h})
		c.SetPipeline(sprites)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, g)
		c.Draw(4, flareTilesX*flareTilesY*flareSprites, 0, 0)
		c.EndPass()
	}
	return true, nil
}
