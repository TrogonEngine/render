package render

import (
	"github.com/trogonengine/core/contracts/gfx"
)

// Names of the built-in shader programs. Their WGSL is in shaders/.
const (
	// LitShader is the built-in opaque material shader: metallic-roughness
	// PBR with shadows, image-based lighting, room probes and ambient
	// occlusion (lit.wgsl). Materials with Shader "" use it.
	LitShader       = "god3.pbr"
	pickShader      = "god3.pick"
	pickMaskShader  = "god3.pick_mask"
	depthShader     = "god3.depth"
	depthMaskShader = "god3.depth_mask"
	shadowShader    = "god3.shadow"
	shadowMask      = "god3.shadow_mask"
	ssaoShader      = "god3.ssao"
	skyShader       = "god3.sky"
	airFilterShader = "trogon.air_filter"
	volumeShader    = "god3.atmosphere"
	temporalShader  = "trogon.temporal"
	spatialShader   = "trogon.spatial"
	tonemapShader   = "god3.tonemap"
	tonemapMSShader = "trogon.tonemap_ms"
	rtShader        = "god3.rt_trace"
	cullShader      = "god3.cull"
	hzbShader       = "god3.hzb"
	rtResolveAO     = "god3.rt_resolve_ao"
	rtResolveRefl   = "god3.rt_resolve_refl"
	bloomDownShader = "god3.bloom_down"
	bloomUpShader   = "god3.bloom_up"
	envSkyShader    = "god3.env_sky"
	envSpecShader   = "god3.env_prefilter"
	envIrrShader    = "god3.env_irradiance"
	errorShader     = "god3.error"
	blitShader      = "god3.blit"
)

// Feature keys of [LitShader], as bits of [gfx.PipelineKey.Features].
const (
	// LitUnlit outputs the base colour without lighting.
	LitUnlit uint32 = 1 << iota
	// LitNormalMap reads the material's tangent-space normal map.
	LitNormalMap
	// LitAlphaMask discards texels below the material's alpha cutoff.
	LitAlphaMask
)

// litFeatures are the names of LitShader's feature bits, in bit order.
func litFeatures() []string { return []string{"UNLIT", "NORMAL_MAP", "ALPHA_MASK"} }

// Formats of the renderer's own targets.
const (
	hdrFormat = gfx.FormatRGBA16Float // §6: linear HDR until tone mapping
	aoFormat  = gfx.FormatRGBA8Unorm  // r ambient occlusion, g contact shadow
)

// Buffer strides. A mesh vertex is position, normal, uv and tangent; an
// instance is the model matrix, the colour, and the room probe index.
const (
	meshVertexStride = gfx.MeshFullVertexFloats * 4
	instanceStride   = 96
)

func meshVertexLayout() []gfx.VertexBufferLayout {
	return []gfx.VertexBufferLayout{
		{Stride: meshVertexStride, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x3, Offset: 0, Location: 0},
			{Format: gfx.VertexFloat32x3, Offset: 12, Location: 1},
			{Format: gfx.VertexFloat32x2, Offset: 24, Location: 2},
			{Format: gfx.VertexFloat32x4, Offset: 32, Location: 3},
		}},
		{Stride: instanceStride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x4, Offset: 0, Location: 4},
			{Format: gfx.VertexFloat32x4, Offset: 16, Location: 5},
			{Format: gfx.VertexFloat32x4, Offset: 32, Location: 6},
			{Format: gfx.VertexFloat32x4, Offset: 48, Location: 7},
			{Format: gfx.VertexFloat32x4, Offset: 64, Location: 8},
			{Format: gfx.VertexUint32, Offset: 80, Location: 9},
			{Format: gfx.VertexFloat32, Offset: 92, Location: 14},
		}},
	}
}

// layouts are the renderer's bind-group layouts, made from the generated
// descriptions.
type layouts struct {
	airSamples, airFilterPass, temporalPass                                    gfx.BindGroupLayoutID
	skin                                                                       gfx.BindGroupLayoutID
	frame, litPass, material, shadowPass, aoPass, postPass, envPass, bloomPass gfx.BindGroupLayoutID
	rtCompute, rtResolvePass, cullCompute                                      gfx.BindGroupLayoutID
	hzbCompute, occlusionCompute, blitPass                                     gfx.BindGroupLayoutID
}

func (l *layouts) create(dev gfx.Device) error {
	for _, e := range []struct {
		dst  *gfx.BindGroupLayoutID
		desc gfx.BindGroupLayoutDesc
	}{
		{&l.skin, layoutSkin()}, {&l.frame, layoutFrame()}, {&l.litPass, layoutLitPass()}, {&l.material, layoutMaterial()},
		{&l.shadowPass, layoutShadowPass()}, {&l.aoPass, layoutAoPass()}, {&l.postPass, layoutPostPass()},
		{&l.envPass, layoutEnvPass()}, {&l.bloomPass, layoutBloomPass()},
		{&l.rtCompute, layoutRtCompute()}, {&l.rtResolvePass, layoutRtResolvePass()}, {&l.cullCompute, layoutCullCompute()},
		{&l.hzbCompute, layoutHzbCompute()}, {&l.occlusionCompute, layoutOcclusionCompute()},
		{&l.blitPass, layoutBlitPass()}, {&l.airSamples, layoutAirSamples()}, {&l.airFilterPass, layoutAirFilterPass()}, {&l.temporalPass, layoutTemporalPass()},
	} {
		var err error
		if *e.dst, err = dev.CreateBindGroupLayout(&e.desc); err != nil {
			return err
		}
	}
	return nil
}

func (l *layouts) release(r *Renderer) {
	for _, id := range []*gfx.BindGroupLayoutID{&l.skin, &l.frame, &l.litPass, &l.material, &l.shadowPass, &l.aoPass, &l.postPass, &l.envPass, &l.bloomPass, &l.rtCompute, &l.rtResolvePass, &l.cullCompute, &l.hzbCompute, &l.occlusionCompute, &l.blitPass, &l.airSamples, &l.airFilterPass, &l.temporalPass} {
		if *id != 0 {
			r.Defer(id.Resource())
			*id = 0
		}
	}
}

// builtinProgram is a built-in program: its file, entry points, layouts
// and features.
type builtinProgram struct {
	name, file       string
	vertex, fragment string
	groups           func(l *layouts) []gfx.BindGroupLayoutID
	mesh             bool
	features         []string
}

func builtinPrograms() []builtinProgram {
	meshGroups := func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.litPass, l.material}
	}
	shadowGroups := func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.shadowPass, l.material}
	}
	envGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.envPass} }
	bloomGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.bloomPass} }
	rtGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.rtResolvePass} }
	return []builtinProgram{
		{LitShader, "lit.wgsl", "vs_main", "fs_main", meshGroups, true, litFeatures()},
		{motionShader, "motion.wgsl", "vs_main", "fs_main", meshGroups, true, nil},
		{pickShader, "pick.wgsl", "vs_main", "fs_main", meshGroups, true, nil},
		{pickMaskShader, "pick.wgsl", "vs_main", "fs_mask", meshGroups, true, nil},
		{depthShader, "depth.wgsl", "vs_main", "", meshGroups, true, nil},
		{depthMaskShader, "depth.wgsl", "vs_main", "fs_mask", meshGroups, true, nil},
		{shadowShader, "shadow.wgsl", "vs_main", "", shadowGroups, true, nil},
		{shadowMask, "shadow.wgsl", "vs_main", "fs_mask", shadowGroups, true, nil},
		{ssaoShader, "ssao.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.aoPass}
		}, false, nil},
		{quadShader, "billboard.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame} }, false, nil},
		{skyShader, "sky.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.litPass}
		}, false, nil},
		{airFilterShader, "air_filter.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.airFilterPass}
		}, false, nil},
		{volumeShader, "volume.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, nil},
		{tonemapShader, "post.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, []string{"SRGB_OUT", "FXAA", "EDGE_INPUT", "SUPERSAMPLE", "FSR_INPUT"}},
		{tonemapMSShader, "post.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass, l.airSamples}
		}, false, []string{"SRGB_OUT", "AIR_SAMPLES", "EDGE_INPUT"}},
		{interpolateShader, "interpolate.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.temporalPass}
		}, false, nil},
		{temporalShader, "temporal.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.temporalPass}
		}, false, nil},
		{easuShader, "easu.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, nil},
		{spatialShader, "spatial.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, []string{"SRGB_OUT", "TEMPORAL", "RCAS", "SPATIAL_AA"}},
		{bloomDownShader, "bloom.wgsl", "vs_main", "fs_down", bloomGroups, false, []string{"FIRST"}},
		{bloomUpShader, "bloom.wgsl", "vs_main", "fs_up", bloomGroups, false, nil},
		{rtResolveAO, "rt_resolve.wgsl", "vs_main", "fs_ao", rtGroups, false, nil},
		{rtResolveRefl, "rt_resolve.wgsl", "vs_main", "fs_refl", rtGroups, false, nil},
		{envSkyShader, "env.wgsl", "vs_face", "fs_sky", envGroups, false, nil},
		{envSpecShader, "env.wgsl", "vs_face", "fs_prefilter", envGroups, false, nil},
		{envIrrShader, "env.wgsl", "vs_face", "fs_irradiance", envGroups, false, nil},
		{errorShader, "error.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame}
		}, true, nil},
		{blitShader, "blit.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.blitPass}
		}, false, nil},
	}
}

// Pipeline keys of the built-in passes.

// LitKey returns the pipeline key of the built-in PBR shader for a colour
// format, as the opaque pass draws it after the depth prepass (depth test
// equal-or-nearer, no depth write). The renderer draws into its HDR
// target; [Renderer.PrewarmBuiltins] builds every built-in key.
func LitKey(color gfx.TextureFormat, features uint32) gfx.PipelineKey {
	return materialKey(LitShader, features, color)
}

func materialKey(shader string, features uint32, color gfx.TextureFormat) gfx.PipelineKey {
	return gfx.PipelineKey{
		Shader: shader, Features: features, Topology: gfx.TriangleList, Cull: gfx.CullBack,
		Blend: gfx.BlendOpaque, Depth: gfx.ReverseZDepth(false), ColorFormat: color,
	}
}

// captureKey draws a material into a probe's cube face: the face
// projection mirrors X, so front faces are culled, and there is no
// prepass, so it writes depth.
func captureKey(shader string, features uint32) gfx.PipelineKey {
	return gfx.PipelineKey{
		Shader: shader, Features: features, Topology: gfx.TriangleList, Cull: gfx.CullFront,
		Blend: gfx.BlendOpaque, Depth: gfx.ReverseZDepth(true), ColorFormat: hdrFormat,
	}
}

func depthKey(mask bool) gfx.PipelineKey {
	s := depthShader
	if mask {
		s = depthMaskShader
	}
	return gfx.PipelineKey{Shader: s, Topology: gfx.TriangleList, Cull: gfx.CullBack, Depth: gfx.ReverseZDepth(true)}
}

// shadowKey renders casters with both faces: thin and open meshes cast,
// and the receiver-side bias handles acne.
func shadowKey(mask bool) gfx.PipelineKey {
	s := shadowShader
	if mask {
		s = shadowMask
	}
	return gfx.PipelineKey{Shader: s, Topology: gfx.TriangleList, Cull: gfx.CullNone, Depth: gfx.ReverseZDepth(true)}
}

func fullscreenKey(shader string, features uint32, color gfx.TextureFormat) gfx.PipelineKey {
	return gfx.PipelineKey{Shader: shader, Features: features, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Blend: gfx.BlendOpaque, ColorFormat: color}
}

func skyKey() gfx.PipelineKey {
	k := fullscreenKey(skyShader, 0, hdrFormat)
	k.Depth = gfx.ReverseZDepth(false) // only where nothing was drawn (depth 0)
	return k
}

func skyCaptureKey() gfx.PipelineKey { return skyKey() }

func (r *Renderer) tonemapKey(out gfx.TextureFormat) gfx.PipelineKey {
	var f uint32
	if !out.IsSRGB() {
		f = 1 // SRGB_OUT: encode in the shader
	}
	if r.spatial() {
		if r.temporal() {
			f |= 2 // TEMPORAL
		}
		if r.fsr() {
			f |= 4 // RCAS
			if r.aa == AASpatial || r.aa == AAQuality || r.temporal() {
				f |= 8
			}
		}
		return fullscreenKey(spatialShader, f, out)
	}
	if r.aa == AAFXAA {
		f |= 2 // FXAA before compositing the HUD
	}
	return r.scenePostKey(f, out)
}

func (r *Renderer) sampleAtmosphere() bool {
	return r.cfg.SampleAtmosphere && r.msaa() && r.sceneScale() == 1
}

func (r *Renderer) scenePostKey(f uint32, out gfx.TextureFormat) gfx.PipelineKey {
	if r.sampleAtmosphere() {
		return fullscreenKey(tonemapMSShader, f|2, out) // AIR_SAMPLES
	}
	if r.sceneScale() == 2 {
		f |= 8 // SUPERSAMPLE
	}
	return fullscreenKey(tonemapShader, f, out)
}

// blitKey copies a surface view's output into a swapchain image of
// format out.
func blitKey(out gfx.TextureFormat) gfx.PipelineKey { return fullscreenKey(blitShader, 0, out) }

// bloomDownKey reads the HDR image (first) or the previous level.
func bloomDownKey(first bool) gfx.PipelineKey {
	var f uint32
	if first {
		f = 1 // FIRST
	}
	return fullscreenKey(bloomDownShader, f, hdrFormat)
}

// bloomUpKey adds a level, blurred, into the next larger one.
func bloomUpKey() gfx.PipelineKey {
	k := fullscreenKey(bloomUpShader, 0, hdrFormat)
	k.Blend = gfx.BlendAdditive
	return k
}

func errorKey(capture bool) gfx.PipelineKey {
	if capture {
		return captureKey(errorShader, 0)
	}
	return materialKey(errorShader, 0, hdrFormat)
}
