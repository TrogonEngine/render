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
}

func (l *lookTargets) free(r *Renderer) {
	r.Defer(l.group.Resource())
	r.Defer(l.u.Resource())
	*l = lookTargets{}
}

// wantsLook reports whether a look set on the renderer needs this tone mapper.
func (r *Renderer) wantsLook() bool {
	if r.post.base.Tables != (gfx.TableMixes{}) {
		return true
	}
	for i := range r.post.volumes {
		if r.post.volumes[i].Look.Tables != (gfx.TableMixes{}) {
			return true
		}
	}
	return false
}

// prepareLook writes the uniform of the view's look, if it has one.
func (r *Renderer) prepareLook(t *viewTargets) error {
	l, p := &t.look, &r.look.now
	l.on, l.ready = false, false
	if !r.builtins || t.role == roleScene {
		return nil
	}
	var g gpuCameraLook
	r.look.tables.fill(&g, &p.Tables)
	l.on = g.Info[0] > 0
	if !l.on {
		return nil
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

// lookGroup is group 2 of the look's tone mapper.
func (r *Renderer) lookGroup(t *viewTargets) (gfx.BindGroupID, error) {
	l, white := &t.look, r.shared.white
	b := lookPassBindings{Look: l.u, LookTables: r.look.tables.buffer, LookGlow: white, LookCells: white, LookHeat: white}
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
