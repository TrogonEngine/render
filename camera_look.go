package render

import (
	"strings"

	"github.com/trogonengine/core/contracts/gfx"
)

// The parts of a camera look ([gfx.PostProcess]) that need more than the frame
// uniform: colour tables, lens flare, halation, local exposure, hot air and the
// stylised looks.
//
// They live in a tone mapper of their own, which is the ordinary one with
// EFFECTS and LENS on. Views without them never build or bind it, and one with
// any of them needs no further full-screen pass to apply them: the passes
// before it only fill small textures. It is built in the background, so the
// first frames of a new look may show the scene without it.

const (
	lookShader   = "trogon.tonemap_look"
	lookMSShader = "trogon.tonemap_look_ms"
)

// lookFile derives the shaders of this tone mapper. Both switches are always
// on, which leaves half as many variants, and the samples of the atmosphere
// make room for the look's group.
func lookFile(name string) (string, bool) {
	switch name {
	case "post_look.wgsl":
		text, ok := builtinFile("post.wgsl")
		return strings.NewReplacer("#ifdef EFFECTS", "#ifndef PLAIN", "#ifdef LENS", "#ifndef PLAIN").Replace(text), ok
	case "post_look_ms.wgsl":
		text, ok := lookFile("post_look.wgsl")
		return strings.Replace(text, "#include \"volume_resolve.wgsl\"", "#include \"volume_resolve_look.wgsl\"", 1), ok
	case "volume_resolve_look.wgsl":
		text, ok := builtinFile("volume_resolve.wgsl")
		return strings.Replace(text, "air_samples.wgsl", "air_samples_look.wgsl", 1), ok
	case "air_samples_look.wgsl":
		text, ok := builtinFile("air_samples.wgsl")
		return strings.ReplaceAll(text, "@group(2)", "@group(3)"), ok
	}
	return "", false
}

func lookPrograms() []builtinProgram {
	return []builtinProgram{
		{lookShader, "post_look.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass, l.lookPass}
		}, false, []string{"SRGB_OUT", "FXAA", "EDGE_INPUT", "SUPERSAMPLE", "FSR_INPUT"}},
		{lookMSShader, "post_look_ms.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass, l.lookPass, l.airSamples}
		}, false, []string{"SRGB_OUT", "AIR_SAMPLES", "EDGE_INPUT", "SUPERSAMPLE"}},
	}
}

// lookKey is the key of the look's tone mapper that stands in for k, one of
// the ordinary ones.
func lookKey(k gfx.PipelineKey) gfx.PipelineKey {
	f := k.Features &^ tonemapLens
	if f&32 != 0 { // FSR_INPUT
		f = f&^32 | 16
	}
	k.Features = f
	if k.Shader == tonemapMSShader {
		k.Shader = lookMSShader
	} else {
		k.Shader = lookShader
	}
	return k
}

type lookState struct {
	now    PostProcess // of the view being drawn, settled
	tables colorTables
	data   [gpuCameraLookSize]byte
}

func (s *lookState) free(r *Renderer) { s.tables.free(r) }

type lookTargets struct {
	on    bool // this frame's view has a look
	ready bool // and its tone mapper is built
	u     gfx.BufferID
	group gfx.BindGroupID
	bound lookPassBindings

	// The atmosphere's result, if the scene has some that the tone mapper
	// adds. air is a copy for scenes that otherwise work it out there.
	airFrom gfx.TextureID
	air     lookTexture
	light   lightTargets
	heat    heatTargets
	style   styleTargets
}

func (l *lookTargets) free(r *Renderer) {
	r.Defer(l.group.Resource())
	l.light.free(r)
	l.heat.free(r)
	l.style.free(r)
	r.Defer(l.air.id.Resource())
	r.Defer(l.u.Resource())
	*l = lookTargets{}
}

// wantsLook reports whether a look set on the renderer needs this tone mapper.
func (r *Renderer) wantsLook() bool {
	wants := func(p *PostProcess) bool {
		return p.Tables != (gfx.TableMixes{}) || p.Flare.Strength > 0 || p.Halation.Strength > 0 || localExposure(p)
	}
	any := wants(&r.post.base)
	for i := range r.post.volumes {
		any = any || wants(&r.post.volumes[i].Look)
	}
	return any
}

// prepareLook writes the uniform of the view's look, if it has one.
func (r *Renderer) prepareLook(p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	l := &t.look
	l.on, l.ready = false, false
	if !r.builtins || t.role == roleScene {
		l.style.paint, l.style.ink, l.style.print = false, false, false
		return nil
	}
	if err := r.prepareStyle(v, t); err != nil {
		return err
	}
	var g gpuCameraLook
	r.look.tables.fill(&g, &r.look.now.Tables)
	if err := r.fillLight(&g, t, v); err != nil {
		return err
	}
	if err := r.prepareHeat(&g, p, v, t, i); err != nil {
		return err
	}
	l.on = g.Heat[0] > 0 || g.Info[0] > 0 || g.Info[2] > 0 || g.Info[3] > 0
	if !l.on {
		return nil
	}
	if g.Info[2] > 0 || g.Info[3] > 0 {
		if err := r.prepareLookAir(&g, t); err != nil {
			return err
		}
	}
	if l.u == 0 {
		u, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.look", Size: gpuCameraLookSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return err
		}
		l.u = u
	}
	g.Encode(r.look.data[:])
	return r.dev.WriteBuffer(l.u, 0, r.look.data[:])
}

// prepareLookAir finds the air that the tone mapper adds to the scene, at half
// its size.
func (r *Renderer) prepareLookAir(g *gpuCameraLook, t *viewTargets) error {
	f, l := &r.frame, &t.look
	l.airFrom = 0
	if f.AirColor[3] <= 0 && f.CloudLayer[2] <= 0 && f.Daylight[0] <= 0 {
		return nil
	}
	g.Info[1] = 1
	if t.volume.pipe != 0 {
		l.airFrom = t.volume.air
		return nil
	}
	if err := l.air.make(r, "camera.air", (t.w+1)/2, (t.h+1)/2, (t.bw+1)/2, (t.bh+1)/2); err != nil {
		return err
	}
	l.airFrom = l.air.id
	return nil
}

// drawLook fills the textures that the look's tone mapper reads. Until all
// pipelines are there the view is shown without its look.
func (r *Renderer) drawLook(ctx *gfx.PassContext, t *viewTargets) error {
	l := &t.look
	if !l.on {
		return nil
	}
	if l.airFrom != 0 && l.airFrom == l.air.id {
		pipe, ok, failed := r.optional(r.fogLightKey(volumeKey()))
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			l.on = false
			return nil
		}
		drawLayer(ctx, "camera.air", l.air.id, pipe, t.postGroup, l.air.w, l.air.h)
	}
	ok, err := r.drawLight(ctx, t)
	if err == nil && ok {
		ok, err = r.drawHeat(ctx, t)
	}
	l.on = l.on && ok
	return err
}

// lookGroup is group 2 of the look's tone mapper.
func (r *Renderer) lookGroup(t *viewTargets) (gfx.BindGroupID, error) {
	l, white := &t.look, r.shared.white
	or := func(x *lookTexture) gfx.TextureID {
		if x.id == 0 {
			return white
		}
		return x.id
	}
	b := lookPassBindings{Look: l.u, LookTables: r.look.tables.buffer, LookGlow: or(&l.light.glow), LookCells: or(&l.light.cells), LookHeat: or(&l.heat.shift)}
	if b.LookTables == 0 {
		b.LookTables = r.shared.ltc
	}
	if l.group == 0 || l.bound != b {
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.look", Layout: r.lay.lookPass, Entries: b.entries()})
		if err != nil {
			return 0, err
		}
		r.Defer(l.group.Resource())
		l.group, l.bound = g, b
	}
	return l.group, nil
}

// bindSamples binds what the view's tone mapper reads besides groups 0 and 1.
func (t *viewTargets) bindSamples(c *gfx.CommandList) {
	at := uint32(groupAirSamples)
	if t.look.ready {
		c.SetBindGroup(groupLookPass, t.look.group)
		at = groupLookPass + 1
	}
	if t.airSamples != 0 {
		c.SetBindGroup(at, t.airSamples)
	}
}
