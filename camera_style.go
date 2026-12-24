package render

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// The stylised looks of a [gfx.PostProcess].
//
// Strokes and ink are drawn on the graded picture before the temporal filters,
// which smooth and steady them like the scene. Large pixels and halftone dots
// belong to the last pass, which shows the picture: anything after them would
// smear them. A variant of that pass draws them, so they add no pass where the
// anti-aliasing has one of its own already.
//
// All of it waits for its pipelines, which are built in the background, and
// the picture shows without a style until then.

const (
	flowShader       = "trogon.style_flow"
	flowAcrossShader = "trogon.style_flow_across"
	flowDownShader   = "trogon.style_flow_down"
	paintShader      = "trogon.style_paint"
	edgesShader      = "trogon.style_edges"
	inkShader        = "trogon.style_ink"
	printShader      = "trogon.style_print"
)

// styleFile derives the last pass that prints: the one of the anti-aliasing
// with one more step before the HUD goes over the picture.
func styleFile(name string) (string, bool) {
	switch name {
	case "spatial_print.wgsl":
		text, ok := builtinFile("spatial.wgsl")
		return strings.NewReplacer("#include \"present.wgsl\"", "#include \"present_print.wgsl\"",
			"fn edge_resolve(p:vec2<i32>) -> vec3<f32> {", "fn edge_resolve(p:vec2<i32>) -> vec3<f32> {\n    if style.info.y==0u {return edge_sample(p).rgb;}").Replace(text), ok
	case "present_print.wgsl":
		text, ok := builtinFile("present.wgsl")
		return strings.Replace(text, "fn present_scene(", "fn present_plain(", 1) + `
#include "style_print.wgsl"
fn present_scene(pos: vec2<f32>, scene: vec3<f32>) -> vec4<f32> {
    return present_plain(pos, print_scene(pos, scene));
}
`, ok
	}
	return "", false
}

func stylePrograms() []builtinProgram {
	groups := func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.postPass, l.stylePass}
	}
	return []builtinProgram{
		{flowShader, "style_paint.wgsl", "vs_main", "fs_tensor", groups, false, nil},
		{flowAcrossShader, "style_paint.wgsl", "vs_main", "fs_across", groups, false, nil},
		{flowDownShader, "style_paint.wgsl", "vs_main", "fs_down", groups, false, nil},
		{paintShader, "style_paint.wgsl", "vs_main", "fs_paint", groups, false, nil},
		{edgesShader, "style_ink.wgsl", "vs_main", "fs_edges", groups, false, nil},
		{inkShader, "style_ink.wgsl", "vs_main", "fs_ink", groups, false, nil},
		{printShader, "spatial_print.wgsl", "vs_main", "fs_main", groups, false, []string{"SRGB_OUT", "TEMPORAL", "RCAS", "SPATIAL_AA"}},
	}
}

func paints(p *PostProcess) bool { return p.Painterly.Strength > 0 }
func inks(p *PostProcess) bool {
	return p.Ink.Strength > 0 || p.Ink.Hatching > 0 || p.Ink.Paper > 0
}
func prints(p *PostProcess) bool { return p.PixelArt.Strength > 0 || p.Halftone.Strength > 0 }
func styled(p *PostProcess) bool { return paints(p) || inks(p) || prints(p) }

// printKey is the last pass that prints, for one that shows the picture of a
// tone mapper or of the anti-aliasing.
func (r *Renderer) printKey(out gfx.TextureFormat) gfx.PipelineKey {
	k := r.tonemapKey(out)
	k.Shader = printShader
	if !r.spatial() {
		k.Features &= 1 // SRGB_OUT
	}
	return k
}

// styleKeys are the pipelines that a view with the look p needs.
func (r *Renderer) styleKeys(p *PostProcess, out gfx.TextureFormat) []gfx.PipelineKey {
	var keys []gfx.PipelineKey
	add := func(names ...string) {
		for _, n := range names {
			keys = append(keys, fullscreenKey(n, 0, hdrFormat))
		}
	}
	if paints(p) {
		add(flowShader, flowAcrossShader, flowDownShader, paintShader)
	}
	if inks(p) {
		add(edgesShader, inkShader)
	}
	if styled(p) && (prints(p) || !r.spatial()) {
		keys = append(keys, r.printKey(out))
	}
	if styled(p) && !r.spatial() {
		keys = append(keys, r.fogLightKey(r.edgeInputKey()))
	}
	return keys
}

// setStyleKeys are those of the looks set on the renderer.
func (r *Renderer) setStyleKeys(out gfx.TextureFormat) []gfx.PipelineKey {
	keys := r.styleKeys(&r.post.base, out)
	for i := range r.post.volumes {
		keys = append(keys, r.styleKeys(&r.post.volumes[i].Look, out)...)
	}
	return keys
}

// styleSource is a group 2 of a style's passes, kept while its textures stay.
type styleSource struct {
	id    gfx.BindGroupID
	bound stylePassBindings
}

type styleTargets struct {
	paint, ink, print bool // what this frame draws

	u      gfx.BufferID
	data   [gpuCameraStyleSize]byte
	groups [7]styleSource
	// The picture as the tone mapper leaves it, the direction of its edges,
	// the painted picture, the lines and what a view without anti-aliasing of
	// its own shows.
	graded, flow, across, painted, edges, done lookTexture
	final                                      [2]gfx.BindGroupID // without and with the HUD
	shown                                      [2]postPassBindings

	// How far the patterns moved with the scene, in pixels.
	view   mgl32.Mat4
	at     [2]float64
	placed bool
}

func (s *styleTargets) free(r *Renderer) {
	for i := range s.groups {
		r.Defer(s.groups[i].id.Resource())
	}
	r.Defer(s.final[0].Resource())
	r.Defer(s.final[1].Resource())
	r.Defer(s.u.Resource())
	for _, x := range []*lookTexture{&s.graded, &s.flow, &s.across, &s.painted, &s.edges, &s.done} {
		r.Defer(x.id.Resource())
	}
	*s = styleTargets{}
}

func (s *styleTargets) on() bool { return s.paint || s.ink || s.print }

// draws reports whether passes stand between the tone mapper and what follows.
func (s *styleTargets) draws() bool { return s.paint || s.ink }

// screenAngles are those of a print in four colours, which keep the screens
// from making a pattern together.
var screenAngles = [4]float64{15 * math.Pi / 180, 75 * math.Pi / 180, 0, 45 * math.Pi / 180}

// follow moves the patterns along with the middle of the picture, so that a
// turning camera does not drag the scene through a fixed screen.
func (s *styleTargets) follow(v *gfx.View, w, h float32) {
	last, placed := s.view, s.placed
	s.view, s.placed = v.View, true
	if !placed || v.Lens.Cut {
		return
	}
	var x, y float32
	if v.Proj[15] > .5 {
		p := v.View.Mul4x1(last.Inv().Col(3))
		x, y = p[0]*v.Proj[0], p[1]*v.Proj[5]
	} else {
		p := v.View.Mat3().Mul3x1(last.Mat3().Transpose().Mul3x1(mgl32.Vec3{0, 0, -1}))
		if p[2] > -.2 {
			return
		}
		x, y = p[0]/-p[2]*v.Proj[0], p[1]/-p[2]*v.Proj[5]
	}
	if !finite(x, y) || max(abs32(x), abs32(y)) > 1 {
		return // a cut
	}
	s.at[0] -= float64(x * w / 2)
	s.at[1] += float64(y * h / 2)
}

// prepareStyle decides what the view's style draws in this frame, writes its
// uniform and makes its textures.
func (r *Renderer) prepareStyle(v *gfx.View, t *viewTargets) error {
	s, p := &t.look.style, &r.look.now
	s.paint, s.ink, s.print = false, false, false
	if !styled(p) {
		s.placed, s.at = false, [2]float64{}
		return nil
	}
	ready := true
	for _, k := range r.styleKeys(p, t.outFormat) {
		_, ok, failed := r.optional(k)
		if failed {
			return errBuiltinFailed
		}
		ready = ready && ok
	}
	if !ready {
		return nil
	}
	s.paint, s.ink, s.print = paints(p), inks(p), prints(p)

	// Upscalers want the picture at the scene's size.
	low := r.fsr() || r.fidelity != nil
	w, h, bw, bh := t.nativeW, t.nativeH, t.nativeBW, t.nativeBH
	if low {
		w, h, bw, bh = t.w, t.h, t.bw, t.bh
	}
	draws, spatial := s.draws(), r.spatial()
	for _, x := range []struct {
		use          bool
		tex          *lookTexture
		label        string
		w, h, tw, th uint32
	}{
		{draws || !spatial, &s.graded, "style.graded", w, h, bw, bh},
		{s.paint, &s.flow, "style.flow", (w + 1) / 2, (h + 1) / 2, (bw + 1) / 2, (bh + 1) / 2},
		{s.paint, &s.across, "style.across", (w + 1) / 2, (h + 1) / 2, (bw + 1) / 2, (bh + 1) / 2},
		{s.paint && s.ink, &s.painted, "style.painted", w, h, bw, bh},
		{s.ink, &s.edges, "style.edges", t.w, t.h, t.bw, t.bh},
		{draws && !spatial, &s.done, "style.done", w, h, bw, bh},
	} {
		if x.use {
			if err := x.tex.make(r, x.label, x.w, x.h, x.tw, x.th); err != nil {
				return err
			}
		}
	}

	nw, nh := float32(t.nativeW), float32(t.nativeH)
	scale, shown := float32(h)/1080, nh/1080
	s.follow(v, nw, nh)
	g := gpuCameraStyle{
		Size:     mgl32.Vec4{1 / float32(w), 1 / float32(h), 1 / float32(bw), 1 / float32(bh)},
		Paint:    mgl32.Vec4{p.Painterly.Strength, max(p.Painterly.Size*scale, 1), 1 + p.Painterly.Stretch},
		Ink:      mgl32.Vec4{p.Ink.Strength, p.Ink.Hatching, max(p.Ink.Width*scale, .7), creaseAngle(p.Ink.Creases)},
		InkLook:  mgl32.Vec4{max(p.Ink.Spacing*scale, 2), p.Ink.Paper, p.Ink.Fade},
		InkColor: p.Ink.Color.Vec4(1),
		Pixel:    mgl32.Vec4{p.PixelArt.Strength, max(p.PixelArt.Size*shown, 1), p.PixelArt.Levels, p.PixelArt.Dither},
		Dots:     mgl32.Vec4{p.Halftone.Strength, max(p.Halftone.Size*shown, 2), p.Halftone.Mono},
	}
	if s.paint {
		g.FlowSize = s.flow.inverse()
	}
	if low {
		g.Info[0] = 1
	}
	if spatial || r.aa != AAOff && s.ink {
		g.Info[1] = 1 // lines are not in the samples of MSAA, nor in what FXAA saw
	}
	// The dither repeats after four large pixels.
	for i, x := range s.at {
		n := 4 * float64(g.Pixel[1])
		g.PixelAt[i] = float32(x - n*math.Floor(x/n))
	}
	for i, a := range screenAngles {
		sin, cos := math.Sincos(a + float64(p.Halftone.Angle))
		x, y := (cos*s.at[0]-sin*s.at[1])/float64(g.Dots[1]), (sin*s.at[0]+cos*s.at[1])/float64(g.Dots[1])
		g.Screens[i] = mgl32.Vec4{float32(cos), float32(sin), float32(x - math.Floor(x)), float32(y - math.Floor(y))}
	}
	if s.u == 0 {
		u, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.style", Size: gpuCameraStyleSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return err
		}
		s.u = u
	}
	g.Encode(s.data[:])
	return r.dev.WriteBuffer(s.u, 0, s.data[:])
}

// creaseAngle is how sharp a crease must be for a line, in radians.
func creaseAngle(creases float32) float32 {
	const natural, least = 35 * math.Pi / 180, 8 * math.Pi / 180
	if creases < 0 {
		return natural - creases*(3-natural)
	}
	return natural * float32(math.Pow(least/natural, float64(creases)))
}

func (r *Renderer) styleGroup(t *viewTargets, slot int, picture, flow, edges gfx.TextureID) (gfx.BindGroupID, error) {
	s, white := &t.look.style, r.shared.white
	b := stylePassBindings{Style: s.u, StylePicture: picture, StyleFlow: flow, StyleEdges: edges}
	for _, id := range []*gfx.TextureID{&b.StylePicture, &b.StyleFlow, &b.StyleEdges} {
		if *id == 0 {
			*id = white
		}
	}
	g := &s.groups[slot]
	if g.id != 0 && g.bound == b {
		return g.id, nil
	}
	id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.style", Layout: r.lay.stylePass, Entries: b.entries()})
	if err != nil {
		return 0, err
	}
	r.Defer(g.id.Resource())
	g.id, g.bound = id, b
	return id, nil
}

// gradeInto is where the tone mapper draws a picture that is meant for target.
func (t *viewTargets) gradeInto(target gfx.TextureID) gfx.TextureID {
	if t.look.style.draws() {
		return t.look.style.graded.id
	}
	return target
}

// drawStyle paints and inks the graded picture into target.
func (r *Renderer) drawStyle(ctx *gfx.PassContext, t *viewTargets, target gfx.TextureID) error {
	s := &t.look.style
	if !s.draws() {
		return nil
	}
	picture := s.graded.id
	pass := func(slot int, shader string, to gfx.TextureID, w, h uint32, picture, flow, edges gfx.TextureID) error {
		pipe, ok, failed := r.ready(fullscreenKey(shader, 0, hdrFormat))
		if failed || !ok {
			return errBuiltinFailed
		}
		g, err := r.styleGroup(t, slot, picture, flow, edges)
		if err != nil {
			return err
		}
		drawLayer(ctx, shader, to, pipe, t.postGroup, w, h, g)
		return nil
	}
	if s.paint {
		to := target
		if s.ink {
			to = s.painted.id
		}
		f := &s.flow
		if err := pass(0, flowShader, f.id, f.w, f.h, picture, 0, 0); err != nil {
			return err
		}
		if err := pass(1, flowAcrossShader, s.across.id, f.w, f.h, 0, f.id, 0); err != nil {
			return err
		}
		if err := pass(2, flowDownShader, f.id, f.w, f.h, 0, s.across.id, 0); err != nil {
			return err
		}
		if err := pass(3, paintShader, to, s.graded.w, s.graded.h, picture, f.id, 0); err != nil {
			return err
		}
		picture = to
	}
	if s.ink {
		if r.look.now.Ink.Strength > 0 {
			if err := pass(4, edgesShader, s.edges.id, s.edges.w, s.edges.h, 0, 0, 0); err != nil {
				return err
			}
		}
		return pass(5, inkShader, target, s.graded.w, s.graded.h, picture, 0, s.edges.id)
	}
	return nil
}

// printGroup is group 1 of the last pass of a view that has no anti-aliasing
// passes: its picture, with the HUD.
func (r *Renderer) printGroup(t *viewTargets) (gfx.BindGroupID, error) {
	s := &t.look.style
	b := r.postBindings(t, r.shared.white)
	b.Hdr = s.graded.id
	if s.draws() {
		b.Hdr = s.done.id
	}
	i := 0
	if t.surface && r.hud.scale > 0 {
		i, b.Prompt = 1, r.hud.texture
	}
	if s.final[i] == 0 || s.shown[i] != b {
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "style.print", Layout: r.lay.postPass, Entries: b.entries()})
		if err != nil {
			return 0, err
		}
		r.Defer(s.final[i].Resource())
		s.final[i], s.shown[i] = id, b
	}
	return s.final[i], nil
}
