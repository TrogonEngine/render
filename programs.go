package render

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// Names of the built-in shader programs. Their WGSL is in shaders/.
const (
	// LitShader is the built-in opaque material shader: metallic-roughness
	// PBR with shadows, image-based lighting, room probes and ambient
	// occlusion (lit.wgsl). Materials with Shader "" use it.
	LitShader           = "god3.pbr"
	pickShader          = "god3.pick"
	pickMaskShader      = "god3.pick_mask"
	depthShader         = "god3.depth"
	depthMaskShader     = "god3.depth_mask"
	shadowShader        = "god3.shadow"
	shadowMask          = "god3.shadow_mask"
	shadowClear         = "god3.shadow_clear"
	ssaoShader          = "god3.ssao"
	skyShader           = "god3.sky"
	plainSkyShader      = "god3.sky_plain"
	motionResolveShader = "trogon.motion.resolve"
	layerShader         = "trogon.temporal.layers"
	opticalShader       = "trogon.optical"
	refractionShader    = "god3.refraction"
	volumeShader        = "god3.atmosphere"
	temporalShader      = "trogon.temporal"
	airFilterShader     = "trogon.air_filter"
	spatialShader       = "trogon.spatial"
	tonemapShader       = "god3.tonemap"
	tonemapMSShader     = "trogon.tonemap_ms"
	rtShader            = "god3.rt_trace"
	cullShader          = "god3.cull"
	hzbShader           = "god3.hzb"
	rtResolveAO         = "god3.rt_resolve_ao"
	rtResolveRefl       = "god3.rt_resolve_refl"
	pixelGIResolve      = "god3.pixel_gi_resolve"
	bloomDownShader     = "god3.bloom_down"
	bloomUpShader       = "god3.bloom_up"
	envSkyShader        = "god3.env_sky"
	envSpecShader       = "god3.env_prefilter"
	envIrrShader        = "god3.env_irradiance"
	errorShader         = "god3.error"
	blitShader          = "god3.blit"
	outlineShader       = "trogon.outline"
	ssaoOblique         = 1 // feature of ssaoShader: a view with a Clip plane
)

// Feature keys of [LitShader], as bits of [gfx.PipelineKey.Features].
const (
	// LitUnlit outputs the base colour without lighting.
	LitUnlit uint32 = 1 << iota
	// LitNormalMap reads the material's tangent-space normal map.
	LitNormalMap
	// LitAlphaMask discards texels below the material's alpha cutoff.
	LitAlphaMask
	// LitThinGlass blends a pair of reflecting interfaces over the scene.
	LitThinGlass
	// The variants of traced lighting (path_trace.go): write the material
	// instead of light, only what the surface emits, or all but the sun and
	// the local lights.
	litSurfaceBuffer
	litEmissionOnly
	litNoDirect
	// litDispersion bends each wavelength by its own angle in glass whose
	// material has an Abbe number (Environment.GlassDispersion).
	litDispersion
	// litDeepHair lets strands shade each other in a gfx.HairVolume.
	litDeepHair

	litFeatureEnd // the first bit after litFeatures
)

// litFeatures are the names of LitShader's feature bits, in bit order.
func litFeatures() []string {
	return []string{"UNLIT", "NORMAL_MAP", "ALPHA_MASK", "THIN_GLASS", "SURFACE_BUFFER", "EMISSION_ONLY", "NO_DIRECT", "DISPERSION", "DEEP_HAIR"}
}

// Formats of the renderer's own targets.
const (
	hdrFormat = gfx.FormatRGBA16Float // §6: linear HDR until tone mapping
	aoFormat  = gfx.FormatRGBA8Unorm  // r ambient occlusion, g contact shadow
)

// Buffer strides. A mesh vertex is position, normal, uv and tangent; an
// instance is the model matrix, the colour, and the room probe index.
const (
	meshVertexStride = gfx.MeshFullVertexFloats * 4
	instanceStride   = 100
)

// A mesh with a second UV set and vertex colours
// (gfx.MeshPosNormalUVTangentUV1Color) has extraBytes more per vertex,
// right after the standard ones (and before any skin): the UV set's two
// float32s, then the colour as two pack2x16unorm words, one uint32x4
// attribute. Every mesh program draws such meshes with its vertex layout
// 1 (extraLayout), where the shader sees extraSwitch defined; all 16
// vertex attribute locations are taken in the worst case, so one
// attribute is all they can get.
const (
	extraBytes  = 16
	extraStride = meshVertexStride + extraBytes
	extraSwitch = "TROGON_VERTEX_EXTRA"
)

// extraLayout is layout v for a mesh with the extra attributes, read at
// location loc, or not at all when loc is 0.
func extraLayout(v []gfx.VertexBufferLayout, loc uint32) []gfx.VertexBufferLayout {
	out := slices.Clone(v)
	attrs := slices.Clone(v[0].Attributes)
	for i := range attrs {
		if attrs[i].Offset >= meshVertexStride {
			attrs[i].Offset += extraBytes // skin influences
		}
	}
	if loc != 0 {
		attrs = append(attrs, gfx.VertexAttribute{Format: gfx.VertexUint32x4, Offset: meshVertexStride, Location: loc})
	}
	out[0].Attributes, out[0].Stride = attrs, v[0].Stride+extraBytes
	return out
}

// extraLocation is where program name reads the extra attributes: 13,
// free in every mesh program once picking reads its code at 9, except in
// the motion programs, which hold the previous transform there. Those
// read them at 15, free unless morphed; morphed, they do without.
func extraLocation(name string, morphed bool) uint32 {
	if name != motionShader {
		return 13
	}
	if morphed {
		return 0
	}
	return 15
}

// meshLayouts are a mesh program's two vertex layouts: the standard one,
// and the one with the extra attributes.
func meshLayouts(name string, v []gfx.VertexBufferLayout, morphed bool) [][]gfx.VertexBufferLayout {
	return [][]gfx.VertexBufferLayout{v, extraLayout(v, extraLocation(name, morphed))}
}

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
	airFilterPass, temporalPass                                                               gfx.BindGroupLayoutID
	airSamples                                                                                gfx.BindGroupLayoutID
	skin                                                                                      gfx.BindGroupLayoutID
	morph, skinMorph                                                                          gfx.BindGroupLayoutID // created with the first mesh that has targets
	frame, litPass, material, shadowPass, aoPass, postPass, envPass, bloomPass                gfx.BindGroupLayoutID
	caustics, causticsDraw                                                                    gfx.BindGroupLayoutID
	path, pathResolve, pixelGI, rtCompute, rtResolvePass, cullCompute                         gfx.BindGroupLayoutID
	hzbCompute, occlusionCompute, blitPass, decalPass, lensPass, outlinePass                  gfx.BindGroupLayoutID
	particleLook, particleScene, reducePass, portalPass                                       gfx.BindGroupLayoutID
	skyAir, skyAirDepth, fogVolume, cloudPass, cloudDepth, opticsPass, auroraPass, layersPass gfx.BindGroupLayoutID
	seaSurface, plumePass, liquidPass, liquidLook                                             gfx.BindGroupLayoutID
	lookPass, lookLightPass, heatPass, stylePass                                              gfx.BindGroupLayoutID
	shadingRatePass                                                                           gfx.BindGroupLayoutID
}

func (l *layouts) create(dev gfx.Device) error {
	for _, e := range []struct {
		dst  *gfx.BindGroupLayoutID
		desc gfx.BindGroupLayoutDesc
	}{
		{&l.skin, layoutSkin()}, {&l.frame, layoutFrame()}, {&l.litPass, layoutLitPass()}, {&l.material, layoutMaterial()},
		{&l.shadowPass, layoutShadowPass()}, {&l.aoPass, layoutAoPass()}, {&l.postPass, layoutPostPass()},
		{&l.envPass, layoutEnvPass()}, {&l.bloomPass, layoutBloomPass()},
		{&l.caustics, layoutCausticsCompute()}, {&l.causticsDraw, layoutCausticsPass()}, {&l.path, layoutPathCompute()}, {&l.pathResolve, layoutPathResolvePass()}, {&l.pixelGI, layoutPixelGiCompute()}, {&l.rtCompute, layoutRtCompute()}, {&l.rtResolvePass, layoutRtResolvePass()}, {&l.cullCompute, layoutCullCompute()},
		{&l.hzbCompute, layoutHzbCompute()}, {&l.occlusionCompute, layoutOcclusionCompute()},
		{&l.blitPass, layoutBlitPass()}, {&l.airSamples, layoutAirSamples()}, {&l.airFilterPass, layoutAirFilterPass()}, {&l.temporalPass, layoutTemporalPass()}, {&l.decalPass, layoutDecalPass()}, {&l.lensPass, layoutLensPass()}, {&l.outlinePass, layoutOutlinePass()},
		{&l.particleLook, layoutParticleLook()}, {&l.particleScene, layoutParticleScene()},
		{&l.reducePass, layoutReducePass()}, {&l.portalPass, layoutPortalPass()},
		{&l.skyAir, layoutSkyAirPass()}, {&l.skyAirDepth, layoutSkyAirDepth()}, {&l.fogVolume, layoutFogVolumePass()}, {&l.cloudPass, layoutCloudPass()}, {&l.cloudDepth, layoutCloudDepth()}, {&l.opticsPass, layoutOpticsPass()}, {&l.auroraPass, layoutAuroraPass()}, {&l.layersPass, layoutLayersPass()},
		{&l.plumePass, layoutPlumePass()}, {&l.liquidPass, layoutLiquidPass()}, {&l.liquidLook, layoutLiquidLook()},
		{&l.lookPass, layoutLookPass()}, {&l.lookLightPass, layoutLookLightPass()}, {&l.heatPass, layoutHeatPass()}, {&l.stylePass, layoutStylePass()},
		{&l.shadingRatePass, layoutShadingRatePass()},
	} {
		if e.dst == &l.frame {
			e.desc.Entries[1].Visibility = gfx.StageVertex
		}
		if e.dst == &l.shadingRatePass {
			e.desc.Entries[4].Visibility = gfx.StageFragment
		}
		var err error
		if *e.dst, err = dev.CreateBindGroupLayout(&e.desc); err != nil {
			return err
		}
	}
	return nil
}

func (l *layouts) release(r *Renderer) {
	for _, id := range []*gfx.BindGroupLayoutID{&l.skin, &l.morph, &l.skinMorph, &l.frame, &l.litPass, &l.material, &l.shadowPass, &l.aoPass, &l.postPass, &l.envPass, &l.bloomPass, &l.caustics, &l.causticsDraw, &l.path, &l.pathResolve, &l.pixelGI, &l.rtCompute, &l.rtResolvePass, &l.cullCompute, &l.hzbCompute, &l.occlusionCompute, &l.blitPass, &l.airSamples, &l.decalPass, &l.airFilterPass, &l.temporalPass, &l.lensPass, &l.outlinePass, &l.particleLook, &l.particleScene, &l.reducePass, &l.portalPass, &l.skyAir, &l.skyAirDepth, &l.fogVolume, &l.cloudPass, &l.cloudDepth, &l.opticsPass, &l.auroraPass, &l.layersPass, &l.seaSurface, &l.plumePass, &l.liquidPass, &l.liquidLook, &l.lookPass, &l.lookLightPass, &l.heatPass, &l.stylePass, &l.shadingRatePass} {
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
	portalGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.portalPass} }
	lensGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.lensPass} }
	rtGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.rtResolvePass} }
	causticGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.causticsDraw} }
	postGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.postPass} }
	cloudGroups := func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.cloudPass, l.cloudDepth}
	}
	cloudSkyGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.envPass, l.cloudPass} }
	opticsGroups := func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.opticsPass, l.cloudDepth}
	}
	opticsSkyGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.envPass, l.opticsPass} }
	auroraGroups := func(l *layouts) []gfx.BindGroupLayoutID {
		return []gfx.BindGroupLayoutID{l.frame, l.auroraPass, l.cloudDepth}
	}
	auroraSkyGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.envPass, l.auroraPass} }
	airGroups := func(l *layouts) []gfx.BindGroupLayoutID { return []gfx.BindGroupLayoutID{l.frame, l.skyAir} }
	return append(slices.Concat(lookPrograms(), lightPrograms(), heatPrograms(), stylePrograms()), []builtinProgram{
		{LitShader, "lit.wgsl", "vs_main", "fs_main", meshGroups, true, litFeatures()},
		{motionShader, "motion.wgsl", "vs_main", "fs_main", meshGroups, true, []string{"WEIGHTED_MOTION"}},
		{pickShader, "pick.wgsl", "vs_main", "fs_main", meshGroups, true, nil},
		{pickMaskShader, "pick.wgsl", "vs_main", "fs_mask", meshGroups, true, nil},
		{depthShader, "depth.wgsl", "vs_main", "", meshGroups, true, nil},
		{depthMaskShader, "depth.wgsl", "vs_main", "fs_mask", meshGroups, true, nil},
		{shadowShader, "shadow.wgsl", "vs_main", "", shadowGroups, true, nil},
		{shadowMask, "shadow.wgsl", "vs_main", "fs_mask", shadowGroups, true, []string{"CABLE"}},
		{shadowClear, "shadow_clear.wgsl", "vs_main", "", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.shadowPass}
		}, false, nil},
		{outlineShader, "outline.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.outlinePass}
		}, false, []string{"LINEAR_OUT"}},
		{ssaoShader, "ssao.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.aoPass}
		}, false, []string{"OBLIQUE"}},
		{skyShader, "sky.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.litPass}
		}, false, nil},
		{airFilterShader, "air_filter.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.airFilterPass}
		}, false, nil},
		{motionResolveShader, "motion_resolve.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, nil},
		{layerShader, "temporal_layers.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.layersPass, l.layersPass}
		}, false, []string{"COMPOSE", "DUAL", "RESET_LAYER", "MERGE_MOTION", "EXTRA_PAIR"}},
		{opticalShader, "optical.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, nil},
		{refractionShader, "refraction.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, nil},
		{volumeShader, "volume.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, nil},
		{tonemapShader, "post.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, []string{"SRGB_OUT", "FXAA", "EDGE_INPUT", "SUPERSAMPLE", "LENS", "FSR_INPUT"}},
		{tonemapMSShader, "post.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass, l.airSamples}
		}, false, []string{"SRGB_OUT", "AIR_SAMPLES", "EDGE_INPUT", "SUPERSAMPLE", "LENS"}},
		{interpolateShader, "interpolate.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.temporalPass}
		}, false, nil},
		{fidelityShader, "fidelity.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.temporalPass}
		}, false, []string{"DEPTH", "MOTION", "MIDPOINT"}},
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
		{pixelGIResolve, "pixel_gi_resolve.wgsl", "vs_main", "fs_main", rtGroups, false, nil},
		{pathResolveShader, "path_resolve.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.pathResolve}
		}, false, []string{"GLASS"}},
		{causticShader, "caustics.wgsl", "vs_main", "fs_main", causticGroups, false, nil},
		{causticSplat, "caustics.wgsl", "vs_splat", "fs_splat", causticGroups, false, nil},
		{fogVolumeShader, "fog_volume.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.fogVolume}
		}, false, nil},
		{fogLightShader, "fog_volume_light.wgsl", "vs_main", "fs_light", postGroups, false, nil},
		{fogSumShader, "fog_volume_light.wgsl", "vs_main", "fs_sum", postGroups, false, nil},
		{fogDrawShader, "fog_volume_light.wgsl", "vs_main", "fs_draw", postGroups, false, nil},
		{cloudMarchShader, "cloud_draw.wgsl", "vs_main", "fs_march", cloudGroups, false, nil},
		{cloudBlendShader, "cloud_draw.wgsl", "vs_main", "fs_blend", cloudGroups, false, nil},
		{cloudDrawShader, "cloud_draw.wgsl", "vs_main", "fs_draw", cloudGroups, false, nil},
		{cloudShadeShader, "cloud_shade.wgsl", "vs_main", "fs_main", cloudSkyGroups, false, nil},
		{auroraShapeShader, "aurora_shape.wgsl", "vs_main", "fs_main", auroraSkyGroups, false, nil},
		{auroraShader, "aurora_draw.wgsl", "vs_main", "fs_march", auroraGroups, false, nil},
		{auroraDrawShader, "aurora_draw.wgsl", "vs_main", "fs_draw", auroraGroups, false, nil},
		{auroraEnvShader, "aurora_env.wgsl", "vs_face", "fs_aurora", auroraSkyGroups, false, nil},
		{haloShader, "optics_draw.wgsl", "vs_main", "fs_halo", opticsGroups, false, nil},
		{rainbowShader, "optics_draw.wgsl", "vs_main", "fs_rainbow", opticsGroups, false, nil},
		{haloEnvShader, "optics_env.wgsl", "vs_face", "fs_halo", opticsSkyGroups, false, nil},
		{rainbowEnvShader, "optics_env.wgsl", "vs_face", "fs_rainbow", opticsSkyGroups, false, nil},
		{plainSkyShader, "sky_plain.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame}
		}, false, nil},
		{cloudEnvShader, "cloud_env.wgsl", "vs_face", "fs_clouds", cloudSkyGroups, false, nil},
		{boltShader, "bolt.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame}
		}, false, nil},
		{skyAirShader, "sky_air_draw.wgsl", "vs_main", "fs_main", airGroups, false, nil},
		{skyAirView, "sky_air_tables.wgsl", "vs_main", "fs_view", airGroups, false, nil},
		{skyAirFar, "sky_air_tables.wgsl", "vs_main", "fs_far", airGroups, false, nil},
		{skyAirVeil, "sky_air_veil.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.skyAir, l.skyAirDepth}
		}, false, nil},
		{skyAirEnv, "sky_air_env.wgsl", "vs_face", "fs_air", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.envPass, l.skyAir}
		}, false, nil},
		{envSkyShader, "env.wgsl", "vs_face", "fs_sky", envGroups, false, nil},
		{envSpecShader, "env.wgsl", "vs_face", "fs_prefilter", envGroups, false, nil},
		{envIrrShader, "env.wgsl", "vs_face", "fs_irradiance", envGroups, false, nil},
		{errorShader, "error.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame}
		}, true, nil},
		{fogShader, "fog_pass.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.aoPass}
		}, false, nil},
		{particleDepthShader, "particle_depth.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.aoPass}
		}, false, nil},
		{capsuleShader, "capsule_shadow.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.aoPass}
		}, false, nil},
		{shadingRateShader, "shading_rate.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.shadingRatePass}
		}, false, nil},
		{plumeShader, "plume_march.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.litPass, l.plumePass}
		}, false, nil},
		{liquidNearShader, "liquid_spheres.wgsl", "vs_near", "fs_near", liquidGroups, false, nil},
		{liquidThickShader, "liquid_spheres.wgsl", "vs_thick", "fs_thick", liquidGroups, false, nil},
		{liquidAcrossShader, "liquid_smooth.wgsl", "vs_main", "fs_across", liquidGroups, false, nil},
		{liquidDownShader, "liquid_smooth.wgsl", "vs_main", "fs_down", liquidGroups, false, nil},
		{liquidTidyShader, "liquid_smooth.wgsl", "vs_main", "fs_tidy", liquidGroups, false, nil},
		{liquidShader, "liquid_shade.wgsl", "vs_main", "fs_main", liquidShadeGroups, false, nil},
		{liquidDepthShader, "liquid_shade.wgsl", "vs_main", "fs_depth", liquidShadeGroups, false, nil},
		{plumeShadowShader, "plume_shadow.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.aoPass, l.plumePass}
		}, false, nil},
		{decalShader, "decal.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.litPass, l.material, l.decalPass}
		}, false, append(litFeatures()[:2], "FILTER_RECEIVERS")},
		{exposureTiles, "lens.wgsl", "vs_main", "fs_tiles", lensGroups, false, nil},
		{exposureShader, "lens.wgsl", "vs_main", "fs_measure", lensGroups, false, nil},
		{exposureKeep, "lens.wgsl", "vs_main", "fs_keep", lensGroups, false, nil},
		{gatherShader, "lens.wgsl", "vs_main", "fs_gather", lensGroups, false, nil},
		{focusShader, "lens.wgsl", "vs_main", "fs_focus", lensGroups, false, nil},
		{blitShader, "blit.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.blitPass}
		}, false, nil},
		{reduceShader, "reduce.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.reducePass}
		}, false, nil},
		{portalShader, "portal.wgsl", "vs_main", "fs_main", portalGroups, false, nil},
		{portalDepthShader, "portal.wgsl", "vs_main", "fs_depth", portalGroups, false, nil},
		{portalAirShader, "portal_air.wgsl", "vs_main", "fs_main", func(l *layouts) []gfx.BindGroupLayoutID {
			return []gfx.BindGroupLayoutID{l.frame, l.postPass}
		}, false, []string{"CLIPPED_VIEW"}},
	}...)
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

func shadowClearKey() gfx.PipelineKey {
	return gfx.PipelineKey{Shader: shadowClear, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Depth: gfx.DepthState{Format: gfx.DepthFormatDefault, Compare: gfx.CompareAlways, Write: true}}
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
	k := tonemapKey(out, r.aa == AAFXAA)
	if r.spatial() {
		f := k.Features & 1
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
	return r.scenePostKey(k.Features, out)
}

func tonemapKey(out gfx.TextureFormat, fxaa bool) gfx.PipelineKey {
	var f uint32
	if !out.IsSRGB() && out != hdrFormat && out != gfx.FormatRGB10A2Unorm {
		f = 1 // SRGB_OUT: encode in the shader
	}
	if fxaa {
		f |= 2 // FXAA before compositing the HUD
	}
	return fullscreenKey(tonemapShader, f, out)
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
