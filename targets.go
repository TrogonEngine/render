package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// shadowLayers is the number of layers of the shadow atlas: the sun's
// cascades, then the shadowed spot lights.
func (r *Renderer) shadowLayers() uint32 {
	return uint32(r.cfg.Cascades + r.cfg.LocalShadowLayers)
}

// Render targets are sized in buckets (§15.11, edge case 129: a resize
// storm or a dock splitter dragged). A view's targets (its output, HDR
// colour, depth, AO map, reflection texture, bloom chain, ray-tracing
// results and depth pyramid; the shadow atlas has a fixed size) are
// allocated at its size rounded up to a multiple of Config.TargetBucket in
// each dimension, and every pass draws their top-left part of the view's
// size: RenderPassDesc.Width and Height set the viewport and scissor, and
// the shaders map pixels with frame.target_size and keep their taps
// inside the part drawn (frame.wgsl's target_uv, the bloom steps' bounds).
// With resolution scaling, the scene uses the scaled bucket and
// viewport. Tone mapping and the HUD use the native output dimensions.
// The output is read back at the view's size.
//
// When they are reallocated (bucketFor):
//   - A view that grows past its targets reallocates in the same frame:
//     the image is never cropped or scaled.
//   - A view that shrinks keeps its targets while they are at most one
//     bucket larger than its own bucket in each dimension. That is the
//     hysteresis: a size moving to and fro across a bucket edge
//     reallocates nothing.
//   - Smaller still, the targets shrink to its bucket once its size has
//     held for shrinkFrames frames in a row. That is the debounce: a drag
//     passes through many sizes, and memory is given back only where it
//     settles.
//
// So a resize storm inside a bucket allocates nothing, and one that
// crosses buckets allocates only when it grows. Deletion of the replaced
// targets is also bounded by bytes (Config.DeferredBytes).

// DefaultTargetBucket is the default size step of view render targets,
// in pixels.
const DefaultTargetBucket = 64

// shrinkFrames is how many frames in a row a view's size must hold before
// its targets shrink to a smaller bucket: half a second at 60 Hz.
const shrinkFrames = 30

// Round up without wrapping, stopping at the device's last usable pixel.
// An oversized request is left intact for checkViewLimits to diagnose.
func (r *Renderer) bucketSize(v uint32) uint32 {
	step := uint64(r.cfg.TargetBucket)
	n := (uint64(v) + step - 1) / step * step
	return uint32(max(uint64(v), min(n, r.limits.MaxTextureDimension2D, 1<<32-1)))
}

// bucketFor returns the size to allocate the targets of t at for a view
// of w by h pixels this frame, and whether they must be reallocated (see
// the rules above). It counts the frames the view's size has held.
func (r *Renderer) bucketFor(t *viewTargets, w, h uint32) (bw, bh uint32, realloc bool) {
	if w == t.nativeW && h == t.nativeH {
		t.held++
	} else {
		t.held = 0
	}
	step := uint64(r.cfg.TargetBucket)
	bw, bh = r.bucketSize(w), r.bucketSize(h)
	if t.role == roleScene {
		// An opening grows and shrinks all the time as the camera moves.
		bw, bh = r.bucketSize(roomySize(w)), r.bucketSize(roomySize(h))
		step = max(step, uint64(max(bw, bh)/4))
	}
	switch {
	case t.nativeBW == 0 || w > t.nativeBW || h > t.nativeBH:
		return bw, bh, true // nothing yet, or growing: now
	case uint64(t.nativeBW) > uint64(bw)+step || uint64(t.nativeBH) > uint64(bh)+step:
		// More than a bucket too large: shrink once the size settles.
		if t.held >= shrinkFrames {
			return bw, bh, true
		}
	}
	return t.nativeBW, t.nativeBH, false
}

// viewTargets are the GPU objects of one view slot. A surface slot borrows
// its output from the window for one frame.
type viewTargets struct {
	effects            effectBuffers
	feedbackFrame      uint64
	feedbackKey        feedbackKey
	taa                temporalTargets
	edges              edgeTargets
	outline            outlineTargets
	volume             volumeTargets
	moon               moonTargets
	slices             [maxCascades]mgl32.Vec4 // the view's shadow slices: centre, radius
	history            lensHistory
	msColor, msDepth   gfx.TextureID
	airSamples         gfx.BindGroupID
	nativeW, nativeH   uint32 // output viewport
	nativeBW, nativeBH uint32 // output allocation bucket
	w, h               uint32 // the view's size: the part of the targets drawn
	bw, bh             uint32 // the targets' size, a bucket at least w by h
	held               int    // frames in a row the view's size has held (bucketFor)
	sized              [2]uint32
	surface            bool // out is the window's swapchain image, not ours
	out                gfx.TextureID
	outFormat          gfx.TextureFormat
	// A surface view that cannot draw straight into the swapchain image
	// (surfaceDirect) draws into copy, an output of its own of the
	// bucket's size, and its last pass copies its part into swap, the
	// swapchain image (through blitGroup).
	copy             gfx.TextureID
	copyFmt          gfx.TextureFormat
	swap             gfx.TextureID
	blitGroup        gfx.BindGroupID
	blitUniform      gfx.BufferID
	originX, originY uint32
	hdr              gfx.TextureID // linear HDR colour (built-in passes)
	depth            gfx.TextureID
	ao               gfx.TextureID

	// The bloom chain: level 0 is half the view's size, each next half
	// the last, allocated for the bucket (bloomTex) and drawn at the
	// view's size (bloomUsed, the first bloomN levels). down[i] draws
	// level i (from the HDR image for i = 0); up[i] adds level i into
	// level i-1. Their uniforms are rewritten when the view's size
	// changes.
	bloom      []gfx.TextureID
	bloomDownU []gfx.BufferID
	bloomUpU   []gfx.BufferID // [0] is unused
	bloomDown  []gfx.BindGroupID
	bloomUp    []gfx.BindGroupID
	bloomTex   [maxBloomLevels][2]uint32
	bloomUsed  [maxBloomLevels][2]uint32
	bloomN     int
	bloomOn    bool

	uniform          gfx.BufferID
	frameGroup       gfx.BindGroupID
	optical          gfx.TextureID
	opticalGroup     gfx.BindGroupID
	refraction       gfx.TextureID
	refractGroup     gfx.BindGroupID
	transparentGroup gfx.BindGroupID // borrowed from litGroup or refractGroup
	waterLights      *lightBuffers
	waterGroup       gfx.BindGroupID
	litGroup         gfx.BindGroupID // shadow map, environment, BRDF, AO
	aoGroup          gfx.BindGroupID // scene depth
	hudGroup         gfx.BindGroupID
	postGroup        gfx.BindGroupID // HDR colour
	decalGroup       gfx.BindGroupID // scene depth
	receivers        receiverTargets
	lens             lensTargets

	// The lights and their clusters.
	lb lightBuffers

	// Ray tracing: the trace's results, the reflection texture they
	// resolve into, and the groups.
	rtOut     gfx.BufferID
	rtRefl    gfx.TextureID
	rtTrace   [2]rayTraceGroup
	rtResolve gfx.BindGroupID

	rtOn     bool
	indirect pixelGITargets
	path     pathTargets
	caustics causticTargets
	plumes   plumeTargets
	liquid   liquidTargets

	rates rateTargets

	occ occlusionTargets // the depth pyramid and last frame's visible meshlets

	// Shadow maps: one uniform and group per atlas layer.
	instanceGroup gfx.BindGroupID
	mixed         mixedBuffers
	casterGroups  []gfx.BindGroupID
	shadowU       []gfx.BufferID
	shadowG       []gfx.BindGroupID

	// This frame's shadow casters.
	cascades int
	slots    int                 // local layers used in this view
	pages    [maxShadowPages]int // physical layer per request in virtual mode
	shadowVP [maxShadowProjections]mgl32.Mat4
	// shadowReach is each light layer's light position and range (zero
	// for a cascade): a caster beyond it cannot shade what the light lights.
	shadowReach [maxShadowProjections]mgl32.Vec4
	// shadowSkip is the light channels each layer's light is not in: an
	// instance outside all the others casts no shadow there.
	shadowSkip [maxShadowProjections]uint8
	// Shared by the depth, opaque and decal passes for this view.
	frustum instanceCamera
	aoOn    bool

	// Soft particles: the opaque scene's view distance (particle_depth.wgsl),
	// copied this frame when softOK, and its group 3 of the particle
	// pipelines, made for the looks buffer of generation softGen.
	softDist  gfx.TextureID
	softGroup gfx.BindGroupID
	softGen   uint32
	softOK    bool

	// Light selection history, for hysteresis: the frame each packet
	// light index was last shaded in this view.
	picked, favored []uint64
	frames          uint64
	capsules        bool

	role       viewRole
	idle       int // frames a portal's targets went unused
	blur       gpuMips
	shown      gfx.BindGroupID // hdr or blur, for the portal passes
	shownKey   [2]gfx.TextureID
	airGroup   gfx.BindGroupID
	air        airTargets
	fogVolumes fogTargets
	clouds     cloudTargets
	optics     opticsTargets
	aurora     auroraTargets
	look       lookTargets
}

// Check the destination even if tracing or culling was just enabled
// inside an existing bucket. Never discard a good target on a limit error.
func (r *Renderer) planTargets(i int, t *viewTargets, w, h uint32, surface bool) (uint32, uint32, bool, error) {
	bw, bh, realloc := r.bucketFor(t, w, h)
	if t.surface != surface {
		bw, bh, realloc = r.bucketSize(w), r.bucketSize(h), true
	}
	err := r.checkViewLimits(i, bw, bh)
	if err != nil && (bw != w || bh != h) {
		// The requested pixels may fit even when the bucket does not.
		// This includes a large raster view shrinking as tracing starts.
		return w, h, true, r.checkViewLimits(i, w, h)
	}
	return bw, bh, realloc, err
}

// viewTargets returns view slot i's targets for an offscreen view of w by
// h pixels, creating them, or replacing them through deferred deletion
// when bucketFor says so.
func (r *Renderer) viewTargets(i int, w, h uint32) (*viewTargets, error) {
	if w == 0 || h == 0 {
		return nil, fmt.Errorf("render: view %d has size %dx%d", i, w, h)
	}
	t := r.slot(i)
	bw, bh, realloc, err := r.planTargets(i, t, w, h, false)
	if err != nil {
		return nil, err
	}
	if realloc {
		r.freeTargets(t, true)
		label := fmt.Sprintf("view%d", i)
		usage := gfx.TextureRenderTarget | gfx.TextureCopySrc | gfx.TextureSampled // passes after tone mapping may read it
		t.outFormat = r.cfg.ColorFormat
		if t.role == roleTexture {
			t.outFormat = gfx.FormatRGBA8UnormSRGB
		}
		if t.role != roleScene {
			if t.out, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".color", Width: bw, Height: bh,
				Format: t.outFormat, Usage: usage, Tag: gfx.MemRenderTarget}); err != nil {
				return nil, err
			}
		}
		if err := r.ensureTargets(t, label, bw, bh); err != nil {
			r.freeTargets(t, false)
			return nil, err
		}
	}
	return t, r.useSize(t, w, h)
}

func (r *Renderer) slot(i int) *viewTargets {
	for len(r.views) <= i {
		r.views = append(r.views, viewTargets{})
	}
	return &r.views[i]
}

// surfaceTargets returns view slot i set up to draw into the swapchain
// image st, with targets for its size, replaced through deferred deletion
// when bucketFor says so. The swapchain image is the window's size.
func (r *Renderer) surfaceTargets(i int, st gfx.SurfaceTexture, v *gfx.View) (*viewTargets, error) {
	w, h := st.Width, st.Height
	panel := v.Target == gfx.TargetPanel
	if panel {
		w, h = v.Width, v.Height
	}
	t := r.slot(i)
	bw, bh, realloc, err := r.planTargets(i, t, w, h, true)
	if err != nil {
		return nil, err
	}
	label := func() string { return fmt.Sprintf("view%d.surface", i) } // only when creating
	if realloc {
		r.freeTargets(t, true)
		t.surface = true
		if err := r.ensureTargets(t, label(), bw, bh); err != nil {
			r.freeTargets(t, false)
			return nil, err
		}
	}
	if st.Format == gfx.FormatRGB10A2Unorm {
		if hdr, ok := r.dev.(interface{ SetHDR10Peak(float32) }); ok {
			hdr.SetHDR10Peak(r.cfg.Display.Peak)
		}
	}
	t.out, t.outFormat, t.swap = st.Texture, st.Format, 0 // borrowed for this frame
	t.originX, t.originY = 0, 0
	if panel {
		t.originX, t.originY = v.X, v.Y
	}
	if panel || !r.surfaceDirect() {
		if t.copy != 0 && t.copyFmt != st.Format {
			r.freeCopy(t)
		}
		if t.copy == 0 {
			var err error
			if t.copy, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label() + ".copy", Width: t.nativeBW, Height: t.nativeBH,
				Format: st.Format, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
				return nil, err
			}
			t.copyFmt = st.Format
			if t.blitUniform, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label() + ".origin", Size: gpuBlitPassSize,
				Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
				r.freeCopy(t)
				return nil, err
			}
			b := blitPassBindings{BlitSrc: t.copy, BlitRect: t.blitUniform}
			if t.blitGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label() + ".copy", Layout: r.lay.blitPass,
				Entries: b.entries()}); err != nil {
				r.freeCopy(t)
				return nil, err
			}
		}
		t.out, t.swap = t.copy, st.Texture
	} else if t.copy != 0 {
		r.freeCopy(t)
	}
	if r.hud.scale > 0 && t.hudGroup == 0 {
		pb := r.postBindings(t, r.hud.texture)
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label() + ".hud", Layout: r.lay.postPass, Entries: pb.entries()})
		if err != nil {
			return nil, err
		}
		t.hudGroup = group
	}
	return t, r.useSize(t, w, h)
}

// surfaceDirect reports whether a surface view draws its output straight
// into the swapchain image. The swapchain image is the window's size and
// the view's other targets are its bucket's, and a render pass's
// attachments must all be one size: only the built-in bloom, tone mapping
// and outlines, which draw colour alone, may run from PassPost on. With passes
// of the application there (they draw with the view's depth), or without
// the built-in passes, the view draws into an output of its own and a
// last pass copies it into the swapchain image.
func (r *Renderer) surfaceDirect() bool {
	if !r.builtins {
		return false
	}
	for k := range r.passes.entries {
		if e := &r.passes.entries[k]; e.order >= gfx.PassPost {
			switch e.pass.(type) {
			case lensPass, bloomPass, tonemapPass, outlinePass:
			default:
				return false
			}
		}
	}
	return true
}

// freeCopy defers a surface view's own output.
func (r *Renderer) freeCopy(t *viewTargets) {
	r.Defer(t.blitGroup.Resource())
	r.Defer(t.copy.Resource())
	r.Defer(t.blitUniform.Resource())
	t.copy, t.blitGroup, t.blitUniform = 0, 0, 0
}

// encodeBlit copies a surface view's output into the swapchain image, at
// the end of the view's frame.
func (r *Renderer) encodeBlit(t *viewTargets) error {
	pipe, ok, failed := r.ready(blitKey(t.outFormat))
	if failed {
		return errBuiltinFailed
	}
	rect := gpuBlitPass{Origin: mgl32.Vec4{float32(t.originX), float32(t.originY)}}
	rect.Encode(r.smallData[:gpuBlitPassSize])
	if err := r.dev.WriteBuffer(t.blitUniform, 0, r.smallData[:gpuBlitPassSize]); err != nil {
		return err
	}
	c := &r.cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "surface.copy", Color: gfx.ColorAttachment{Target: t.swap, Load: gfx.LoadClear},
		Width: t.originX + t.nativeW, Height: t.originY + t.nativeH})
	if ok { // else the window shows black this frame, which is incomplete
		c.SetPipeline(pipe)
		c.SetBindGroup(0, t.blitGroup)
		c.Draw(3, 1, 0, 0)
	}
	c.EndPass()
	return nil
}

// useSize makes w by h, which fits t's targets, the part of them drawn
// this frame, and rewrites what depends on it: the bloom chain's steps.
// (The depth pyramid's levels follow in occlusionPyramid.)
func (r *Renderer) useSize(t *viewTargets, w, h uint32) error {
	t.nativeW, t.nativeH = w, h
	w, h = r.internalSize(w, h)
	t.w, t.h = w, h
	if t.sized == [2]uint32{w, h} {
		return nil
	}
	if !r.builtins || len(t.bloom) == 0 {
		return nil
	}
	// A failed uniform upload must be retried, including a resize back
	// to the previous size when only some steps were written.
	t.sized = [2]uint32{}
	t.bloomN = r.bloomLevels(w, h, &t.bloomUsed)
	step := func(u gfx.BufferID, src, srcTex, out [2]uint32) error {
		g := gpuBloomPass{
			Texel: mgl32.Vec4{1 / float32(srcTex[0]), 1 / float32(srcTex[1]),
				float32(src[0]) / float32(out[0]), float32(src[1]) / float32(out[1])},
			Bounds: mgl32.Vec4{0.5, 0.5, float32(src[0]) - 0.5, float32(src[1]) - 0.5},
		}
		g.Encode(r.smallData[:gpuBloomPassSize])
		return r.dev.WriteBuffer(u, 0, r.smallData[:gpuBloomPassSize])
	}
	for i := range t.bloomN {
		src, srcTex := [2]uint32{w, h}, [2]uint32{t.bw, t.bh}
		if i > 0 {
			src, srcTex = t.bloomUsed[i-1], t.bloomTex[i-1]
		}
		if err := step(t.bloomDownU[i], src, srcTex, t.bloomUsed[i]); err != nil {
			return err
		}
		if i > 0 {
			if err := step(t.bloomUpU[i], t.bloomUsed[i], t.bloomTex[i], t.bloomUsed[i-1]); err != nil {
				return err
			}
		}
	}
	t.sized = [2]uint32{w, h}
	return nil
}

// ensureTargets creates t's size-dependent targets and bind groups of w by
// h, and its uniforms if it has none yet.
func (r *Renderer) ensureTargets(t *viewTargets, label string, w, h uint32) error {
	if w == 0 || h == 0 {
		return fmt.Errorf("render: %s has size %dx%d", label, w, h)
	}
	if r.sceneScale() == 2 {
		if limit := r.dev.Caps().Limits.MaxTextureDimension2D; limit > 0 && uint64(max(w, h))*2 > limit {
			return fmt.Errorf("render: supersampled %s bucket %dx%d exceeds texture limit %d", label, uint64(w)*2, uint64(h)*2, limit)
		}
	}
	t.nativeBW, t.nativeBH = w, h
	w, h = r.internalSize(w, h)
	var err error
	depthUsage := gfx.TextureRenderTarget
	if r.builtins {
		depthUsage |= gfx.TextureSampled // SSAO reads it
	}
	if t.depth, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".depth", Width: w, Height: h,
		Format: gfx.DepthFormatDefault, Usage: depthUsage, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if t.uniform == 0 {
		if t.uniform, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".frame", Size: gpuFrameSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
		fb := frameBindings{Frame: t.uniform, BendField: r.grass.texture}
		if t.frameGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".frame", Layout: r.lay.frame,
			Entries: fb.entries()}); err != nil {
			return err
		}
	}
	t.bw, t.bh, t.sized = w, h, [2]uint32{}
	if !r.builtins {
		return nil
	}
	rt := gfx.TextureRenderTarget | gfx.TextureSampled
	if r.msaa() {
		usage := gfx.TextureRenderTarget
		if r.sampleAtmosphere() {
			usage |= gfx.TextureSampled
		}
		for _, att := range [...]struct {
			target *gfx.TextureID
			format gfx.TextureFormat
			name   string
		}{
			{&t.msColor, hdrFormat, ".msColor"}, {&t.msDepth, gfx.DepthFormatDefault, ".msDepth"},
		} {
			*att.target, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + att.name, Width: w, Height: h, Format: att.format, Usage: usage, SampleCount: 4, Tag: gfx.MemRenderTarget})
			if err != nil {
				return err
			}
		}
		if r.sampleAtmosphere() {
			samples := airSamplesBindings{AirDepth: t.msDepth, AirColor: t.msColor}
			t.airSamples, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".airSamples", Layout: r.lay.airSamples, Entries: samples.entries()})
			if err != nil {
				return err
			}
		}
	}
	if t.hdr, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".hdr", Width: w, Height: h,
		Format: hdrFormat, Usage: rt | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if t.ao, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".ao", Width: w, Height: h,
		Format: aoFormat, Usage: rt, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if t.rtRefl, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".rt_reflections", Width: w, Height: h,
		Format: hdrFormat, Usage: rt, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if t.lb.lights == 0 {
		if err := t.lb.create(r.dev, label, r.cfg.LocalLights); err != nil {
			return err
		}
		if err := t.lb.enableGPU(r); err != nil {
			return err
		}
	}
	if t.litGroup, err = r.litGroup(label, t.ao, &t.lb, t.rtRefl); err != nil {
		return err
	}
	ab := aoPassBindings{SceneDepth: t.depth}
	if t.aoGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".ao", Layout: r.lay.aoPass,
		Entries: ab.entries()}); err != nil {
		return err
	}
	db := decalPassBindings{DecalDepth: t.depth, ReceiverDepth: t.depth}
	if t.decalGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".decals", Layout: r.lay.decalPass,
		Entries: db.entries()}); err != nil {
		return err
	}
	if err := r.bloomTargets(t, label, w, h); err != nil {
		return err
	}
	if r.fogVolumes.wanted {
		if err := t.fogVolumes.createAtlas(r, label); err != nil {
			return err
		}
	}
	pb := r.postBindings(t, r.shared.white)
	if r.shared.airNoise != 0 {
		pb.AirBuffer = r.shared.airNoise
	}
	if t.postGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".post", Layout: r.lay.postPass,
		Entries: pb.entries()}); err != nil {
		return err
	}
	if len(t.shadowU) == 0 {
		n := r.shadowLayers()
		if r.cfg.VirtualShadows {
			n = uint32(r.cfg.Cascades + 4*r.cfg.LocalShadowLayers)
		}
		if r.cfg.VirtualSunShadows {
			n = uint32(sunPageStart + 4*r.cfg.Cascades)
		}
		t.shadowU = make([]gfx.BufferID, n)
		t.shadowG = make([]gfx.BindGroupID, n)
		for k := range n {
			if t.shadowU[k], t.shadowG[k], err = r.shadowUniform(fmt.Sprintf("%s.shadow%d", label, k)); err != nil {
				return err
			}
		}
	}
	return nil
}

// shadowUniform makes a ShadowPass uniform and its group-1 bind group.
func (r *Renderer) shadowUniform(label string) (gfx.BufferID, gfx.BindGroupID, error) {
	u, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: gpuShadowPassSize,
		Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
	if err != nil {
		return 0, 0, err
	}
	sb := shadowPassBindings{Shadow: u}
	g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.shadowPass, Entries: sb.entries()})
	if err != nil {
		_ = r.dev.Release(u.Resource())
		return 0, 0, err
	}
	return u, g, nil
}

// litGroup makes a group-1 bind group of the opaque pass with ao as the
// ambient-occlusion map.
func (r *Renderer) litGroup(label string, ao gfx.TextureID, lights *lightBuffers, refl gfx.TextureID) (gfx.BindGroupID, error) {
	s := &r.shared
	lb := litPassBindings{
		ShadowTable: lights.shadowTable,
		ShadowMap:   s.shadowMap, ShadowSampler: s.shadowSampler,
		EnvSpecular: s.envSpec, EnvIrradiance: s.envIrr, BrdfLut: r.litBRDF(),
		AoMap: ao, ClampSampler: s.clampSampler,
		Lights: lights.lights, Clusters: lights.clusters, LightIndex: lights.indices,
		RtReflections: refl, LtcTable: s.ltc,
	}
	var err error
	if lb.GiProbes, err = r.giBuffer(); err != nil {
		return 0, err
	}
	return r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".lit", Layout: r.lay.litPass, Entries: lb.entries()})
}

// freeTargets defers the view's size-dependent objects, and unless
// sizeOnly also its uniforms and bind groups.
func (r *Renderer) freeTargets(t *viewTargets, sizeOnly bool) {
	if t.out != 0 && !t.surface {
		r.Defer(t.out.Resource())
	}
	t.effects.free(r)
	t.rates.free(r)
	t.receivers.release(r)
	r.Defer(t.waterGroup.Resource())
	t.waterGroup = 0
	if t.waterLights != nil {
		t.waterLights.free(r)
		t.waterLights = nil
	}
	t.moon.free(r)
	t.taa.release(r)
	t.edges.release(r)
	t.outline.release(r)
	t.volume.release(r)
	r.Defer(t.airSamples.Resource())
	t.airSamples = 0
	t.surface = false
	t.blur.free(r)
	r.Defer(t.shown.Resource())
	r.Defer(t.airGroup.Resource())
	t.shown, t.airGroup, t.shownKey = 0, 0, [2]gfx.TextureID{}
	for _, id := range []*gfx.TextureID{&t.msColor, &t.msDepth, &t.hdr, &t.depth, &t.ao, &t.rtRefl, &t.refraction, &t.optical, &t.softDist} {
		r.Defer(id.Resource())
		*id = 0
	}
	t.softOK = false
	for _, g := range []*gfx.BindGroupID{&t.litGroup, &t.refractGroup, &t.opticalGroup, &t.aoGroup, &t.postGroup, &t.hudGroup, &t.decalGroup, &t.rtTrace[0].id, &t.rtTrace[1].id, &t.rtResolve, &t.softGroup} {
		r.Defer(g.Resource())
		*g = 0
	}
	for _, g := range append(t.bloomDown, t.bloomUp...) {
		r.Defer(g.Resource()) // bloomUp[0] is 0: Defer skips it
	}
	for _, b := range append(t.bloomDownU, t.bloomUpU...) {
		r.Defer(b.Resource())
	}
	for _, x := range t.bloom {
		r.Defer(x.Resource())
	}
	t.bloom, t.bloomDownU, t.bloomUpU = t.bloom[:0], t.bloomDownU[:0], t.bloomUpU[:0]
	t.bloomDown, t.bloomUp, t.bloomN = t.bloomDown[:0], t.bloomUp[:0], 0
	t.indirect.free(r)
	t.path.free(r)
	t.caustics.free(r)
	t.air.free(r)
	t.fogVolumes.free(r)
	t.clouds.free(r)
	t.optics.free(r)
	t.aurora.free(r)
	t.plumes.free(r)
	t.liquid.free(r)
	if t.rtOut != 0 {
		r.Defer(t.rtOut.Resource())
		t.rtOut = 0
	}
	t.occ.free(r)
	t.lens.resize(r)
	t.look.free(r)
	if t.copy != 0 {
		r.freeCopy(t)
	}
	t.nativeW, t.nativeH, t.nativeBW, t.nativeBH = 0, 0, 0, 0
	t.out, t.swap, t.w, t.h, t.bw, t.bh, t.sized = 0, 0, 0, 0, 0, 0, [2]uint32{}
	if sizeOnly {
		return
	}
	r.Defer(t.frameGroup.Resource())
	r.Defer(t.uniform.Resource())
	t.frameGroup, t.uniform = 0, 0
	t.freeInstanceGroup(r)
	t.mixed.free(r)
	t.freeCasterGroups(r)
	for k := range t.shadowU {
		r.Defer(t.shadowG[k].Resource())
		r.Defer(t.shadowU[k].Resource())
	}
	t.shadowU, t.shadowG = nil, nil
	t.lb.free(r)
	t.lens.free(r)
}

// maxBloomLevels bounds the bloom chain; it stops earlier when a level
// would be smaller than 8 pixels across.
const maxBloomLevels = 6

// bloomSizes writes the bloom chain's level sizes for a w by h image into
// dst and returns how many there are: half the image, each next half the
// last, stopping after the first level under 16 pixels across. A larger
// image has at least as many levels, each at least as large.
func bloomSizes(w, h uint32, dst *[maxBloomLevels][2]uint32) int {
	n := 0
	for lw, lh := max(w/2, 1), max(h/2, 1); n < maxBloomLevels; lw, lh = max(lw/2, 1), max(lh/2, 1) {
		dst[n] = [2]uint32{lw, lh}
		n++
		if min(lw, lh) < 16 {
			break
		}
	}
	return n
}

// bloomTargets makes the view's bloom chain for targets of w by h, and a
// uniform and bind group for each step; useSize writes the uniforms.
func (r *Renderer) bloomTargets(t *viewTargets, label string, w, h uint32) error {
	n := r.bloomLevels(w, h, &t.bloomTex)
	rt := gfx.TextureRenderTarget | gfx.TextureSampled
	for i, sz := range t.bloomTex[:n] {
		tex, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: fmt.Sprintf("%s.bloom%d", label, i), Width: sz[0], Height: sz[1],
			Format: hdrFormat, Usage: rt, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
		t.bloom = append(t.bloom, tex)
	}
	step := func(name string, src gfx.TextureID) (gfx.BufferID, gfx.BindGroupID, error) {
		u, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: name, Size: gpuBloomPassSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return 0, 0, err
		}
		bb := bloomPassBindings{BloomStep: u, BloomSrc: src, BloomSampler: r.shared.clampSampler}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: name, Layout: r.lay.bloomPass, Entries: bb.entries()})
		return u, g, err
	}
	for i := range n {
		src := t.hdr
		if i > 0 {
			src = t.bloom[i-1]
		}
		u, g, err := step(fmt.Sprintf("%s.bloom_down%d", label, i), src)
		t.bloomDownU, t.bloomDown = append(t.bloomDownU, u), append(t.bloomDown, g)
		if err != nil {
			return err
		}
		if i == 0 {
			// Level 0 is not added anywhere.
			t.bloomUpU, t.bloomUp = append(t.bloomUpU, 0), append(t.bloomUp, 0)
			continue
		}
		u, g, err = step(fmt.Sprintf("%s.bloom_up%d", label, i), t.bloom[i])
		t.bloomUpU, t.bloomUp = append(t.bloomUpU, u), append(t.bloomUp, g)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) internalSize(w, h uint32) (uint32, uint32) {
	return internalSizeAtScale(w, h, r.sceneScale())
}

func internalSizeAtScale(w, h uint32, scale float32) (uint32, uint32) {
	quarters := uint64(scale * 4)
	return uint32((uint64(w)*quarters + 3) / 4), uint32((uint64(h)*quarters + 3) / 4)
}

func (r *Renderer) postBindings(t *viewTargets, prompt gfx.TextureID) postPassBindings {
	smoke := r.shared.smoke.buffer[0]
	if smoke == 0 {
		smoke = r.shared.ltc
	}
	atlas := r.shared.white
	if t.fogVolumes.atlas != 0 {
		atlas = t.fogVolumes.atlas
	}
	return postPassBindings{CloudShadeMap: r.cloudShade(), FogAtlas: atlas, SmokeVolume: smoke, LtcTable: r.shared.ltc, Hdr: t.hdr, Bloom: t.bloom[0], PostSampler: r.shared.clampSampler, Prompt: prompt,
		AutoExposure: r.shared.white, AirBuffer: r.shared.white, FogDepth: t.depth, FogShadows: r.shared.shadowMap, FogCompare: r.shared.shadowSampler}
}
