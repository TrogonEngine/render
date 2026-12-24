package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// EnvironmentSize returns the face width required by a baked IBL map.
// It matches the room probes sharing the same cube array.
func (r *Renderer) EnvironmentSize() uint32 { return r.cfg.ProbeSize }

// envMips is the length of the specular environment's mip chain: roughness
// 0 at mip 0 up to 1 at the last.
func (r *Renderer) envMips() uint32 { return ibl.Mips(r.cfg.ProbeSize) }

const (
	// Samples per texel of the GGX prefilter and the irradiance
	// convolution.
	prefilterSamples  = 32
	irradianceSamples = 128
)

// shared are the GPU objects every view and material uses.
type shared struct {
	smoke                                               smokeField
	ground                                              groundField
	airNoise                                            gfx.TextureID
	joints                                              gfx.BufferID
	skinGroup                                           gfx.BindGroupID
	jointCap                                            uint32 // matrices that joints holds
	matSampler, clampSampler, shadowSampler, envSampler gfx.SamplerID

	white, whiteLinear, flatNormal gfx.TextureID // 1x1 material defaults
	brdf                           gfx.TextureID // split-sum BRDF table
	ltc                            gfx.BufferID  // LTC entries, projector maps, optional ground grid, light images
	images                         lightImages
	shadowMap                      gfx.TextureID // 2D array: cascades, then spots

	// Environment: cube arrays, cube 0 the sky and cube 1+i probe slot i.
	envSpec, envIrr gfx.TextureID
	// Capture: a cube rendered into and then filtered, its depth, and a
	// 1x1 cube bound while the sky is drawn into the capture cube.
	capCube, capDepth, dummyCube gfx.TextureID

	envSpecU, envIrrU          gfx.BufferID
	envSkyG, envSpecG, envIrrG gfx.BindGroupID
	capFrameU                  [6]gfx.BufferID
	capFrameG                  [6]gfx.BindGroupID
	capShadowU                 gfx.BufferID
	capShadowG                 gfx.BindGroupID
	capLitG                    gfx.BindGroupID // lit group with a white AO map
	capLights                  lightBuffers    // a capture's lights, all in one cluster

	defaultBRDF []byte   // restored when switching back from a baked sky
	envIBL      *ibl.Map // immutable baked map in cube zero, or nil for procedural
	envReady    bool     // cube zero and BRDF agree with the cached environment
	envSky      gfx.Sky  // the sky captured
	envFrame    uint64   // last submitted procedural cube
}

func (r *Renderer) createShared() error {
	s := &r.shared
	dev := r.dev
	var err error
	if err = s.smoke.init(r); err != nil {
		return err
	}
	if r.cfg.TemporalAtmosphere {
		if s.airNoise, err = dev.CreateTexture(&gfx.TextureDesc{Label: "atmosphere.noise", Width: noiseSize, Height: noiseSize, Format: gfx.FormatR8Unorm, Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}); err != nil {
			return err
		}
		if err = dev.WriteTexture(s.airNoise, 0, 0, blueNoise()); err != nil {
			return err
		}
	}
	for _, e := range []struct {
		dst  *gfx.SamplerID
		desc gfx.SamplerDesc
	}{
		{&s.matSampler, gfx.SamplerDesc{Label: "material", Anisotropy: r.cfg.MaterialAnisotropy, Filter: gfx.FilterLinear, MipFilter: gfx.FilterLinear, Address: gfx.AddressRepeat}},
		{&s.clampSampler, gfx.SamplerDesc{Label: "clamp", Filter: gfx.FilterLinear, MipFilter: gfx.FilterLinear, Address: gfx.AddressClamp}},
		// Reverse-Z: a receiver is lit when its depth is at least the
		// caster's (see pbr.wgsl).
		{&s.shadowSampler, gfx.SamplerDesc{Label: "shadow", Filter: gfx.FilterLinear, MipFilter: gfx.FilterNearest,
			Address: gfx.AddressClamp, Compare: gfx.CompareGreaterEqual}},
		{&s.envSampler, gfx.SamplerDesc{Label: "env", Filter: gfx.FilterLinear, MipFilter: gfx.FilterLinear, Address: gfx.AddressClamp}},
	} {
		if *e.dst, err = dev.CreateSampler(&e.desc); err != nil {
			return err
		}
	}
	for _, e := range []struct {
		dst    *gfx.TextureID
		label  string
		format gfx.TextureFormat
		px     [4]byte
	}{
		{&s.white, "white", gfx.FormatRGBA8UnormSRGB, [4]byte{255, 255, 255, 255}},
		{&s.whiteLinear, "white-linear", gfx.FormatRGBA8Unorm, [4]byte{255, 255, 255, 255}},
		{&s.flatNormal, "flat-normal", gfx.FormatRGBA8Unorm, [4]byte{128, 128, 255, 255}},
	} {
		if *e.dst, err = dev.CreateTexture(&gfx.TextureDesc{Label: e.label, Width: 1, Height: 1, Format: e.format,
			Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}); err != nil {
			return err
		}
		if err = dev.WriteTexture(*e.dst, 0, 0, e.px[:]); err != nil {
			return err
		}
	}
	if s.brdf, err = dev.CreateTexture(&gfx.TextureDesc{Label: "brdf", Width: ibl.BRDFSize, Height: ibl.BRDFSize,
		Format: gfx.FormatRGBA16Float, Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}); err != nil {
		return err
	}
	s.defaultBRDF = ibl.BRDFTable(ibl.BRDFSize)
	if err = dev.WriteTexture(s.brdf, 0, 0, s.defaultBRDF); err != nil {
		return err
	}
	ltc, err := appendProjectors(ltcCells(), r.cfg.Projectors)
	if err != nil {
		return err
	}
	if err = s.ground.init(r, len(ltc)); err != nil {
		return err
	}
	if err = s.images.init(r.cfg.LightImages, len(ltc)+len(s.ground.data)); err != nil {
		return err
	}
	tables := uint64(len(ltc) + len(s.ground.data) + s.images.bytes())
	if s.images.bytes() > 0 && tables > r.cullLimit() {
		return fmt.Errorf("render: light images: %w", gfx.ErrUnsupported)
	}
	if s.ltc, err = dev.CreateBuffer(&gfx.BufferDesc{Label: "ltc", Size: tables,
		Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemProbe}); err != nil {
		return err
	}
	if err = dev.WriteBuffer(s.ltc, 0, ltc); err != nil {
		return err
	}
	if err = s.images.upload(r); err != nil {
		return err
	}
	if s.shadowMap, err = dev.CreateTexture(&gfx.TextureDesc{Label: "shadows", Width: r.cfg.ShadowSize, Height: r.cfg.ShadowSize,
		Format: gfx.FormatDepth32Float, Usage: gfx.TextureRenderTarget | gfx.TextureSampled,
		Dimension: gfx.TextureDim2DArray, Layers: r.shadowLayers(), Tag: gfx.MemShadow}); err != nil {
		return err
	}
	size, cubes := r.cfg.ProbeSize, uint32(1+MaxProbes)
	rt := gfx.TextureRenderTarget | gfx.TextureSampled
	for _, e := range []struct {
		dst  *gfx.TextureID
		desc gfx.TextureDesc
	}{
		{&s.envSpec, gfx.TextureDesc{Label: "env.specular", Width: size, Height: size, Format: hdrFormat, Usage: rt | gfx.TextureCopyDst,
			Dimension: gfx.TextureDimCubeArray, Layers: 6 * cubes, MipLevels: r.envMips(), Tag: gfx.MemProbe}},
		{&s.envIrr, gfx.TextureDesc{Label: "env.irradiance", Width: ibl.IrradianceSize, Height: ibl.IrradianceSize, Format: hdrFormat,
			Usage: rt | gfx.TextureCopyDst, Dimension: gfx.TextureDimCubeArray, Layers: 6 * cubes, Tag: gfx.MemProbe}},
		{&s.capCube, gfx.TextureDesc{Label: "capture", Width: size, Height: size, Format: hdrFormat, Usage: rt,
			Dimension: gfx.TextureDimCube, Tag: gfx.MemProbe}},
		{&s.capDepth, gfx.TextureDesc{Label: "capture.depth", Width: size, Height: size, Format: gfx.DepthFormatDefault,
			Usage: gfx.TextureRenderTarget, Tag: gfx.MemProbe}},
		{&s.dummyCube, gfx.TextureDesc{Label: "dummy-cube", Width: 1, Height: 1, Format: hdrFormat,
			Usage: gfx.TextureSampled, Dimension: gfx.TextureDimCube, Tag: gfx.MemProbe}},
	} {
		if *e.dst, err = dev.CreateTexture(&e.desc); err != nil {
			return err
		}
	}
	for _, u := range []*gfx.BufferID{&s.envSpecU, &s.envIrrU} {
		if *u, err = dev.CreateBuffer(&gfx.BufferDesc{Label: "env", Size: gpuEnvPassSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	for _, e := range []struct {
		dst *gfx.BindGroupID
		b   envPassBindings
	}{
		{&s.envSkyG, envPassBindings{Env: s.envSpecU, EnvSource: s.dummyCube, EnvSampler: s.envSampler}},
		{&s.envSpecG, envPassBindings{Env: s.envSpecU, EnvSource: s.capCube, EnvSampler: s.envSampler}},
		{&s.envIrrG, envPassBindings{Env: s.envIrrU, EnvSource: s.capCube, EnvSampler: s.envSampler}},
	} {
		if *e.dst, err = dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "env", Layout: r.lay.envPass, Entries: e.b.entries()}); err != nil {
			return err
		}
	}
	if err = r.writeEnvUniforms(gfx.Sky{}); err != nil {
		return err
	}
	for f := range 6 {
		if s.capFrameU[f], err = dev.CreateBuffer(&gfx.BufferDesc{Label: fmt.Sprintf("capture%d.frame", f), Size: gpuFrameSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
		fb := frameBindings{Frame: s.capFrameU[f]}
		if s.capFrameG[f], err = dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "capture.frame", Layout: r.lay.frame,
			Entries: fb.entries()}); err != nil {
			return err
		}
	}
	if s.capShadowU, s.capShadowG, err = r.shadowUniform("capture.shadow"); err != nil {
		return err
	}
	if err = s.capLights.create(dev, "capture", r.cfg.LocalLights); err != nil {
		return err
	}
	if s.capLitG, err = r.litGroup("capture", s.whiteLinear, &s.capLights, s.whiteLinear); err != nil {
		return err
	}
	return r.createDefaultMaterial()
}

// writeEnvUniforms writes the environment passes' uniforms: the sky's
// colours, the sample counts, and the roughness of each specular mip.
func (r *Renderer) writeEnvUniforms(sky gfx.Sky) error {
	var e gpuEnvPass
	e.SkyZenith = sky.Zenith.Vec4(1)
	e.SkyHorizon = sky.Horizon.Vec4(1)
	e.SkyGround = sky.Ground.Vec4(1)
	mips := r.envMips()
	for m := range mips {
		if mips > 1 {
			e.Roughness[m][0] = float32(m) / float32(mips-1)
		}
	}
	b := r.smallData[:gpuEnvPassSize]
	e.Params[1] = prefilterSamples
	e.Encode(b)
	if err := r.dev.WriteBuffer(r.shared.envSpecU, 0, b); err != nil {
		return err
	}
	e.Params[1] = irradianceSamples
	e.Encode(b)
	return r.dev.WriteBuffer(r.shared.envIrrU, 0, b)
}

func (s *shared) free(r *Renderer) {
	s.smoke.free(r)
	for _, id := range []gfx.SamplerID{s.matSampler, s.clampSampler, s.shadowSampler, s.envSampler} {
		r.Defer(id.Resource())
	}
	for _, g := range []gfx.BindGroupID{s.skinGroup, s.envSkyG, s.envSpecG, s.envIrrG, s.capShadowG, s.capLitG} {
		r.Defer(g.Resource())
	}
	s.capLights.free(r)
	for f := range 6 {
		r.Defer(s.capFrameG[f].Resource())
		r.Defer(s.capFrameU[f].Resource())
	}
	for _, b := range []gfx.BufferID{s.joints, s.ltc, s.envSpecU, s.envIrrU, s.capShadowU} {
		r.Defer(b.Resource())
	}
	for _, t := range []gfx.TextureID{s.airNoise, s.white, s.whiteLinear, s.flatNormal, s.brdf, s.shadowMap, s.envSpec, s.envIrr,
		s.capCube, s.capDepth, s.dummyCube} {
		r.Defer(t.Resource())
	}
	*s = shared{images: s.images} // for a renderer that replaces this one
}
