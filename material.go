package render

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/bc"
	"github.com/trogonengine/render/virtualtexture"
)

// material is a material's GPU side: its uniform and group-2 bind group,
// and the pipeline keys it draws with.
type material struct {
	mirror                      *oceanMirror
	coatingFactors, coatingGlow mgl32.Vec4
	cutoff                      float32
	maps                        materialBindings // borrowed by pre-lighting projections
	uniform                     gfx.BufferID
	group                       gfx.BindGroupID
	neuralGroup                 gfx.BindGroupID // colour passes only, with the compressed base map
	proxyGroup                  gfx.BindGroupID // lazy RGBA binding for neural decal projectors
	blend, refractive           bool
	disperses                   bool    // glass with an Abbe number
	strandShadow                float32 // of hair that shades itself
	glass                       *rayGlass
	mask                        bool // alpha-tested: the masked depth and shadow programs
	wind                        gfx.WindBend
	margin                      float32
	rigid                       bool       // declared safe to cull against the original mesh bounds
	noCast                      bool       // left out of shadow maps
	shadowless                  bool       // its descriptor says so
	base                        mgl32.Vec4 // base colour, for ray-traced reflections
	rayMaps                     gfx.MaterialTextures
	virtualBase, clampBase      bool
	emission                    mgl32.Vec4        // RGB emission and metallic weight for ray hits
	rough                       float32           // roughness, for ray-traced reflections
	lit                         gfx.PipelineKey   // opaque pass
	capture                     gfx.PipelineKey   // room-probe capture
	relief                      *displacedSurface // nil for a surface that keeps its shape
	extra                       gfx.BindGroupID   // group 3 of a wind sea, which owns it
	table                       uint32            // its place in the material table, 0 for none
	tableAdded                  uint64
	tableClass                  uint16 // the materials that can share a draw sort together
	tableMaps                   [5]uint32
	rate                        gfx.ShadingRate
	cuts                        bool // its shader discards pixels
}

func materialHandle(id gfx.MaterialID) core.Handle[material] { return core.Handle[material](id) }

func (m *material) builtinPBR() bool {
	return m.lit.Shader == LitShader || m.lit.Shader == neuralShader
}

func (m *material) colorGroup(failed bool) gfx.BindGroupID {
	if !failed && m.neuralGroup != 0 {
		return m.neuralGroup
	}
	return m.group
}

func (m *material) free(r *Renderer) {
	r.table.remove(r, m)
	r.decals.surface.drop(r, m.uniform)
	r.Defer(m.proxyGroup.Resource())
	r.Defer(m.neuralGroup.Resource())
	r.Defer(m.group.Resource())
	if m.mirror != nil {
		m.mirror.free(r)
		m.mirror = nil
	}
	r.Defer(m.uniform.Resource())
	m.group, m.neuralGroup, m.proxyGroup, m.uniform = 0, 0, 0, 0
}

func (m *material) depthKey(fading bool) gfx.PipelineKey {
	k := depthKey(m.mask || fading)
	k.Cull = m.lit.Cull
	return k
}

func (m *material) casterKey(clip bool) gfx.PipelineKey {
	if m.lit.Shader == cableShader {
		k := shadowKey(true)
		k.Features = 1 // CABLE in shadowMask
		return k
	}
	return shadowKey(m.mask || m.blend || clip)
}

// A cable's coverage follows its geometry. Unlike an alpha texture, it
// cannot change without an instance update or a new mesh or material.
func (m *material) texturedShadow() bool {
	return m.mask || m.blend && m.lit.Shader != cableShader
}

// keys returns every pipeline key the material can draw with.
func (m *material) keys() []gfx.PipelineKey {
	return []gfx.PipelineKey{m.lit, m.capture, m.depthKey(false), m.casterKey(false)}
}

// defaultMaterialDesc is material 0: white, dielectric, roughness 0.6,
// tinted by each instance's colour.
func defaultMaterialDesc() gfx.MaterialDesc {
	return gfx.MaterialDesc{Label: "default", Params: gfx.MaterialParams{
		BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 0.6,
	}}
}

func (r *Renderer) createDefaultMaterial() error {
	d := defaultMaterialDesc()
	m, err := r.makeMaterial(&d, false)
	if err != nil {
		return err
	}
	r.defMat = m
	return nil
}

// material returns the material of id: material 0 is the default. ok is
// false for a destroyed material.
func (r *Renderer) material(id gfx.MaterialID) (*material, bool) {
	if id == 0 {
		return &r.defMat, true
	}
	return r.materials.Get(materialHandle(id))
}

// PrewarmMaterials waits for the current scene's material pipelines, including
// cutouts, both sides of fading transitions, and the active sample count.
// Call at a loading boundary after creating materials, alongside PrewarmBuiltins.
// This covers unskinned draws in either winding, with the extra vertex
// attributes too once a mesh has them. Skinned variants remain on demand.
func (r *Renderer) PrewarmMaterials() error {
	if r.closed {
		return gfx.ErrClosed
	}
	seen := make(map[gfx.PipelineKey]bool)
	var keys []gfx.PipelineKey
	add := func(m *material) {
		needed := append(m.keys(), m.depthKey(true), shadowKey(true), r.sceneKey(m.lit, !m.blend))
		if m.table != 0 {
			needed = append(needed, r.sceneKey(tableKey(m.lit), true))
		}
		if r.ratesWanted() && !m.blend {
			rated := r.sceneKey(m.lit, true)
			rated.ShadingRate = true
			needed = append(needed, rated)
			if m.table != 0 {
				needed = append(needed, tableKey(rated))
			}
		}
		if r.extras.rigid {
			for _, key := range needed {
				key.VertexLayout = 1
				needed = append(needed, key)
			}
		}
		for _, key := range needed {
			if mirrored := mirrorKey(key); !seen[mirrored] {
				keys = append(keys, mirrored)
				seen[mirrored] = true
			}
			if !seen[key] {
				keys = append(keys, key)
				seen[key] = true
			}
		}
	}
	add(&r.defMat)
	for _, m := range r.materials.All() {
		add(m)
	}
	return r.cache.Prewarm(keys...)
}

// CreateMaterial implements [gfx.Renderer]. The material's pipelines are
// queued for the background builder; until they are built, draws with it
// are left out and the frame is not settled.
func (r *Renderer) CreateMaterial(d *gfx.MaterialDesc) (gfx.MaterialID, error) {
	return r.createMaterial(d, false)
}

func (r *Renderer) createMaterial(d *gfx.MaterialDesc, impostor bool) (gfx.MaterialID, error) {
	if r.closed {
		return 0, gfx.ErrClosed
	}
	m, err := r.makeMaterial(d, impostor)
	if err != nil {
		return 0, err
	}
	r.cache.Request(m.keys()...)
	r.cache.Request(r.morphKeys(m.keys()...)...)
	r.cache.Request(r.extraKeys(m.keys()...)...)
	if r.msaa() || r.anyMSAA() {
		r.requestSamples(m.lit)
	}
	if r.ratesWanted() {
		r.requestRates(&m)
	}
	id := gfx.MaterialID(r.materials.Insert(m))
	r.autoGI.material(id, d)
	return id, nil
}

func (r *Renderer) makeMaterial(d *gfx.MaterialDesc, impostor bool) (material, error) {
	shader := d.Shader
	if shader == "" {
		shader = LitShader
	}
	resident := r.neural.resident
	neural := resident[d.Textures.BaseColor]
	if resident != nil {
		t := d.Textures
		if resident[t.Normal].encoded != 0 || resident[t.MetallicRoughness].encoded != 0 || resident[t.Occlusion].encoded != 0 || resident[t.Emissive].encoded != 0 {
			return material{}, fmt.Errorf("render: resident neural textures require the base color slot")
		}
	}
	if neural.encoded != 0 {
		if shader != LitShader || d.Surface != nil {
			return material{}, fmt.Errorf("render: resident neural textures require a built-in PBR or unlit material: %w", gfx.ErrUnsupported)
		}
		shader = neuralShader
	} else if shader == neuralShader {
		return material{}, fmt.Errorf("render: use UploadNeuralBaseColor to select the neural shader")
	}
	if d.Surface != nil {
		if shader != LitShader {
			return material{}, fmt.Errorf("render: surface graph requires PBR")
		}
		if d.Alpha == gfx.AlphaMask && (d.Surface.Triplanar || d.Surface.Stochastic || d.Surface.Parallax > 0 || d.Surface.UVScale != 0 && d.Surface.UVScale != 1) {
			return material{}, fmt.Errorf("render: cutout projection must match shadow UVs")
		}
		var err error
		shader, err = r.surfaceShader(d.Surface)
		if err != nil {
			return material{}, err
		}
	}
	if shader == gfx.ShaderFuzz {
		if err := r.fuzzProgram(d); err != nil {
			return material{}, err
		}
	}
	names := slices.Clone(d.Features)
	if shader == gfx.ShaderFuzz {
		names = append(names, "FUZZ")
	}
	if neural.encoded != 0 {
		names = append(names, "NEURAL_BASE_COLOR")
	}
	// The renderer adds the features the textures and alpha mode imply,
	// when the program has them.
	if d.Textures.Normal != 0 {
		names = append(names, "NORMAL_MAP")
	}
	if d.Alpha == gfx.AlphaMask {
		names = append(names, "ALPHA_MASK")
	}
	features, err := r.cache.features(shader, names[:len(d.Features)])
	if err != nil {
		return material{}, fmt.Errorf("render: material %q: %w", d.Label, err)
	}
	for _, n := range names[len(d.Features):] {
		if f, err := r.cache.features(shader, []string{n}); err == nil {
			features |= f
		}
	}
	t := d.Textures
	s := &r.shared
	mb := materialBindings{
		BaseColorTex: pick(t.BaseColor, s.white), MetalRoughTex: pick(t.MetallicRoughness, s.whiteLinear),
		NormalTex: pick(t.Normal, s.flatNormal), OcclusionTex: pick(t.Occlusion, s.whiteLinear),
		EmissiveTex: pick(t.Emissive, s.white), MaterialSampler: s.matSampler,
	}
	for _, id := range []gfx.TextureID{t.BaseColor, t.MetallicRoughness, t.Normal, t.Occlusion, t.Emissive} {
		if _, ok := r.textures[id]; id != 0 && !ok {
			return material{}, fmt.Errorf("%w: material %q: texture %x", gfx.ErrInvalidHandle, d.Label, uint64(id))
		}
	}
	p := d.Params
	if !p.ValidSurface() {
		return material{}, fmt.Errorf("render: invalid optical parameters for material %q", d.Label)
	}
	for _, strength := range p.Scatter {
		if !(strength >= 0 && strength <= 1) {
			return material{}, fmt.Errorf("render: invalid scatter for material %q", d.Label)
		}
	}
	if d.Alpha > gfx.AlphaBlend || !(p.Clearcoat >= 0 && p.Clearcoat <= 1) ||
		p.GlassIOR != 0 && (d.Alpha != gfx.AlphaBlend || !(p.GlassIOR >= 1 && p.GlassIOR <= 3)) {
		return material{}, fmt.Errorf("render: invalid alpha mode, clearcoat or glass IOR for material %q", d.Label)
	}
	if (shader == LitShader || shader == neuralShader || d.Surface != nil) && features&LitThinGlass != 0 {
		if features&(LitUnlit|LitAlphaMask) != 0 || d.Alpha != gfx.AlphaBlend || p.GlassIOR < 1 ||
			p.Thickness != 0 || p.Absorption != (mgl32.Vec3{}) || p.Clearcoat != 0 || p.Optics.SolidGlass {
			return material{}, fmt.Errorf("render: thin glass %q needs lit alpha blend and a glass IOR without slab thickness, absorption or clearcoat", d.Label)
		}
	}
	bend := d.Wind
	margin := bend.Sway + bend.Bend + bend.Flutter
	if bend.Push > 0 {
		margin++ // the bent metre lies down at most
	}
	if !(bend.Push >= 0 && bend.Push <= 100 && bend.Sway >= 0 && bend.Bend >= 0 && bend.Flutter >= 0 && margin <= 10000) {
		return material{}, fmt.Errorf("render: invalid wind displacement for material %q", d.Label)
	}
	o := p.Optics
	if o.Strand || o.IrisDepth != 0 {
		if (shader != LitShader && d.Surface == nil) || features&LitUnlit != 0 || p.GlassIOR != 0 {
			return material{}, fmt.Errorf("render: material %q needs lit PBR without glass for strand or iris optics", d.Label)
		}
	}
	sin, cos := math.Sincos(float64(o.AnisotropyRotation))
	u := gpuMaterial{
		Dielectric:   o.DielectricF0.Vec4(orOne(o.Transmission)),
		Fibre:        o.SheenTint.Vec4(o.SheenRoughness),
		Coating:      mgl32.Vec4{float32(cos), float32(sin), o.CoatRoughness, 0},
		Transmission: p.Absorption.Vec4(p.Thickness),
		Surface:      mgl32.Vec4{p.Wetness, p.Anisotropy, p.Sheen, p.Clearcoat},
		Subsurface:   p.Subsurface.Vec4(max(p.Subsurface[0], p.Subsurface[1], p.Subsurface[2])),
		Scatter:      p.Scatter.Vec4(max(p.Scatter[0], p.Scatter[1], p.Scatter[2])),
		WindBend:     mgl32.Vec4{bend.Sway, bend.Bend, bend.Flutter, margin},
		BaseColor:    p.BaseColor,
		Emissive:     p.Emissive.Vec4(p.Clearcoat),
		Params:       mgl32.Vec4{p.Metallic, p.Roughness, orOne(p.NormalScale), orOne(p.Occlusion)},
		Alpha:        mgl32.Vec4{p.AlphaCutoff, 0, 0, p.GlassIOR},
		UvSets:       [4]uint32{uint32(d.Textures.UV1)},
		Push:         mgl32.Vec4{bend.Push},
	}
	if o.Film > 0 {
		u.Film = mgl32.Vec4{o.Film, o.FilmIOR, o.FilmThickness, 0}
		if o.FilmIOR == 0 {
			u.Film[1] = 1.3
		}
	}
	if p.GlassIOR > 1 && o.AbbeNumber > 0 && features&LitThinGlass == 0 {
		u.Film[3] = glassSpread(p)
	}
	if o.UseDielectricF0 {
		u.Coating[3] = 1
	} else {
		u.Dielectric[0], u.Dielectric[1], u.Dielectric[2] = .04, .04, .04
	}
	if d.DoubleSided {
		u.UvSets[2] = 1
	}
	if o.PackedCoat {
		u.UvSets[3] |= 1
	}
	if o.PackedGlass {
		u.UvSets[3] |= 2
	}
	if o.Strand {
		u.UvSets[3] |= 4
	}
	if impostor {
		u.UvSets[3] |= 16
	}
	useCoverage := neural.coverage != 0 && d.Alpha != gfx.AlphaOpaque
	if useCoverage {
		u.UvSets[3] |= 8
	}
	// The high half of the mode word stores the iris recess in UV units.
	// These are uniform branches so skinned and morphed meshes reuse PBR.
	if o.IrisDepth > 0 {
		u.UvSets[3] |= max(1, uint32(o.IrisDepth*65535+0.5)) << 16
	}
	// A BC5 normal has no Z channel, including after software decode.
	if d.NormalXY {
		u.Alpha[1] = 2
	} else if r.textures[t.Normal] == gfx.FormatBC5RGUnorm {
		u.Alpha[1] = 1
	}
	if u.Alpha[0] == 0 {
		u.Alpha[0] = 0.5
	}
	if d.Alpha == gfx.AlphaMask {
		u.Alpha[2] = 1
	} else if d.Alpha == gfx.AlphaBlend {
		u.Alpha[2] = -1
	}
	// The virtual texture page table occupies the metallic slot only in
	// the raster bindings. Reflection tiles sample the pinned root page.
	virtual := shader == virtualtexture.Shader
	rayMaps := t
	if virtual {
		u.UvSets[1] = uint32(p.AlphaCutoff)
		rayMaps.MetallicRoughness = 0
	}
	var data [gpuMaterialSize]byte
	u.Encode(data[:])
	m := material{coatingFactors: u.Params, coatingGlow: p.Emissive.Vec4(u.Alpha[1]), cutoff: u.Alpha[0], wind: bend, margin: margin, rigid: shader == LitShader || d.Surface != nil || slices.Contains(r.cfg.RigidShaders, shader), mask: d.Alpha == gfx.AlphaMask, noCast: d.NoCastShadows, shadowless: d.NoCastShadows, base: p.BaseColor, rough: p.Roughness, rayMaps: rayMaps, virtualBase: virtual, clampBase: virtual && !slices.Contains(names, "VIRTUAL_REPEAT"), emission: p.Emissive.Vec4(p.Metallic),
		lit: materialKey(shader, features, hdrFormat), capture: captureKey(shader, features)}
	m.relief = r.displaced.surface(d)
	if !d.ShadingRate.Valid() {
		return material{}, fmt.Errorf("render: material %q: %d is not a shading rate", d.Label, d.ShadingRate)
	}
	m.rate, m.cuts = d.ShadingRate, r.cutsPixels(&m, d.Surface != nil)
	if o.Strand && !d.NoCastShadows && m.builtinPBR() {
		m.strandShadow = o.StrandShadow
	}
	if d.Alpha == gfx.AlphaBlend {
		m.blend, m.lit.Blend = true, gfx.BlendAlpha
		// Solid cables blend the pixel footprint of a physical wire.
		m.noCast = d.NoCastShadows || shader != cableShader && !r.cfg.TransparentShadows
		if p.GlassIOR > 0 {
			m.glass = newRayGlass(p)
			m.refractive = p.Thickness > 0
			m.disperses = u.Film[3] > 0 && m.builtinPBR()
		}
	}
	if d.DoubleSided {
		m.lit.Cull, m.capture.Cull = gfx.CullNone, gfx.CullNone
	}
	if m.uniform, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: d.Label + ".material", Size: gpuMaterialSize,
		Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
		return material{}, err
	}
	mb.Material = m.uniform
	m.maps = mb
	// Preserve the public texture handle for ray coverage and GI. Only
	// the raster groups sample the internal single-channel texture.
	if useCoverage {
		mb.BaseColorTex = neural.coverage
	}
	if err = r.dev.WriteBuffer(m.uniform, 0, data[:]); err == nil {
		m.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: d.Label + ".material", Layout: r.lay.material,
			Entries: mb.entries()})
	}
	if err != nil {
		_ = r.dev.Release(m.uniform.Resource())
		return material{}, err
	}
	if neural.encoded != 0 {
		m.rigid = true
		b := neuralSampleBindings{Encoded: neural.encoded}
		m.neuralGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: d.Label + ".neural", Layout: r.neural.sampleLayout,
			Entries: append(mb.entries(), b.entries()...)})
		if err != nil {
			m.free(r)
			return material{}, err
		}
	}
	r.table.add(r, &m, &u)
	return m, nil
}

func pick(id, def gfx.TextureID) gfx.TextureID {
	if id != 0 {
		return id
	}
	return def
}

func orOne(v float32) float32 {
	if v == 0 {
		return 1
	}
	return v
}

// DestroyMaterial implements [gfx.Renderer].
func (r *Renderer) DestroyMaterial(id gfx.MaterialID) error {
	m, ok := r.materials.Get(materialHandle(id))
	if !ok || id == 0 {
		return fmt.Errorf("%w: material %x", gfx.ErrInvalidHandle, uint64(id))
	}
	if r.decals.surface.material == id {
		r.decals.surface.release(r)
	}
	m.free(r)
	r.invalidateResident()
	r.materials.Remove(materialHandle(id))
	delete(r.autoGI.src.Materials, id)
	delete(r.autoGI.src.Absorption, id)
	return nil
}

// UploadTexture implements [gfx.Renderer]. Block-compressed data is
// decoded to RGBA8 when the device has no BC support (decision 0003).
// Larger than the device's MaxTextureDimension2D, over the VRAM budget, or
// when the device cannot allocate the texture, the top mip levels are
// dropped, down to one level; a texture with no level within the device's
// size limit is refused with [gfx.ErrUnsupported] (§15.12).
func (r *Renderer) UploadTexture(t *gfx.TextureData) (gfx.TextureID, error) {
	id, _, err := r.UploadTextureLevels(t, 0)
	return id, err
}

// UploadTextureLevels returns the texture and its actual resident mip count.
// Zero requests the normal adaptive upload. A positive count requests exactly
// that many levels, starting from the smallest. If the dimension or memory
// limit prevents an upgrade, the result is (0, 0, nil) with no GPU allocation.
func (r *Renderer) UploadTextureLevels(t *gfx.TextureData, levels int) (gfx.TextureID, int, error) {
	if r.closed {
		return 0, 0, gfx.ErrClosed
	}
	f := t.Format
	switch {
	case t.Width == 0 || t.Height == 0 || len(t.Mips) == 0:
		return 0, 0, fmt.Errorf("render: texture %q: size %dx%d, %d levels", t.Label, t.Width, t.Height, len(t.Mips))
	case f == gfx.FormatUndefined || f >= gfx.NumTextureFormats || f.IsDepth():
		return 0, 0, fmt.Errorf("render: texture %q: format %s cannot be uploaded", t.Label, f)
	case len(t.Mips) > int(gfx.MipCount(t.Width, t.Height)):
		return 0, 0, fmt.Errorf("render: texture %q: %d levels for %dx%d", t.Label, len(t.Mips), t.Width, t.Height)
	case t.Width%f.BlockSize() != 0 || t.Height%f.BlockSize() != 0:
		return 0, 0, fmt.Errorf("render: texture %q: %s needs a size in whole %dx%d blocks, not %dx%d", t.Label, f, f.BlockSize(), f.BlockSize(), t.Width, t.Height)
	}
	for i, m := range t.Mips {
		if want := gfx.LevelBytes(f, t.Width, t.Height, uint32(i)); uint64(len(m)) != want {
			return 0, 0, fmt.Errorf("render: texture %q: level %d has %d bytes, want %d", t.Label, i, len(m), want)
		}
	}
	// A residency upgrade competes with the still-live lower-resolution texture.
	// Refuse it before decoding or allocating if both cannot fit.
	first := 0
	if levels != 0 {
		if levels < 1 || levels > len(t.Mips) {
			return 0, 0, fmt.Errorf("render: invalid requested mip count %d", levels)
		}
		first = len(t.Mips) - levels
		w, h := gfx.MipSize(t.Width, t.Height, uint32(first))
		caps := r.dev.Caps()
		if limit := caps.Limits.MaxTextureDimension2D; limit > 0 && uint64(max(w, h)) > limit {
			return 0, 0, nil
		}
		format := f
		if f.IsCompressed() {
			if !caps.Features.Samples(f) {
				format = bc.DecodedFormat(f)
			} else if w%f.BlockSize() != 0 || h%f.BlockSize() != 0 {
				return 0, 0, nil
			}
		}
		desc := gfx.TextureDesc{Width: w, Height: h, Format: format, MipLevels: uint32(levels)}
		if desc.Bytes() > r.StreamingHeadroom() {
			return 0, 0, nil
		}
	}
	// A device without the format's compression gets RGBA8 decoded here.
	mips := t.Mips
	if !r.dev.Caps().Features.Samples(f) {
		mips = make([][]byte, len(t.Mips))
		for i := first; i < len(t.Mips); i++ {
			m := t.Mips[i]
			w, h := gfx.MipSize(t.Width, t.Height, uint32(i))
			d, err := bc.Decode(f, w, h, m)
			if err != nil {
				return 0, 0, fmt.Errorf("render: texture %q: level %d: %w", t.Label, i, err)
			}
			mips[i] = d
		}
		f = bc.DecodedFormat(f)
	}
	// Drop top levels while larger than the device allows, then while over
	// the budget; a compressed base stays in whole blocks.
	canDrop := func() bool {
		if levels != 0 || first+1 >= len(mips) {
			return false
		}
		w, h := gfx.MipSize(t.Width, t.Height, uint32(first+1))
		return w%f.BlockSize() == 0 && h%f.BlockSize() == 0
	}
	if limit := r.dev.Caps().Limits.MaxTextureDimension2D; levels == 0 && limit > 0 {
		for w, h := t.Width, t.Height; uint64(max(w, h)) > limit; w, h = gfx.MipSize(t.Width, t.Height, uint32(first)) {
			if !canDrop() {
				return 0, 0, fmt.Errorf("render: texture %q: %dx%d with %d levels has none within the device's %d texels: %w",
					t.Label, t.Width, t.Height, len(mips), limit, gfx.ErrUnsupported)
			}
			first++
		}
		if first > 0 {
			r.log.Warn("render: texture over the device's size limit; dropping its top mip levels",
				"texture", t.Label, "width", t.Width, "height", t.Height, "limit", limit, "dropped", first)
		}
	}
	if levels == 0 {
		available := r.StreamingHeadroom()
		for canDrop() && levelsBytes(mips[first:]) > available {
			first++
		}
		if levelsBytes(mips[first:]) > available {
			r.stats.Memory.OverBudget++
		}
	}
	for {
		w, h := gfx.MipSize(t.Width, t.Height, uint32(first))
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: t.Label, Width: w, Height: h, Format: f,
			Usage: gfx.TextureSampled | gfx.TextureCopyDst, MipLevels: uint32(len(mips) - first), Tag: gfx.MemTexture})
		if err != nil {
			if canDrop() && !errors.Is(err, gfx.ErrClosed) {
				r.log.Warn("render: texture allocation failed; dropping a mip level", "texture", t.Label, "err", err)
				first++
				continue
			}
			return 0, 0, fmt.Errorf("render: texture %q: %w", t.Label, err)
		}
		if levels == 0 {
			r.stats.Memory.DroppedMips += uint64(first) + uint64(t.OmittedMips)
		}
		for i, m := range mips[first:] {
			if err := r.dev.WriteTexture(id, uint32(i), 0, m); err != nil {
				_ = r.dev.Release(id.Resource())
				return 0, 0, fmt.Errorf("render: texture %q: level %d: %w", t.Label, first+i, err)
			}
		}
		r.textures[id] = t.Format
		r.displaced.remember(id, w, h)
		r.rememberAlpha(id, f, w, h, mips[first])
		r.autoGI.texture(id, f, w, h, mips[first:])
		return id, len(mips) - first, nil
	}
}

// StreamingHeadroom reports the bytes available for additional texture,
// geometry and ray allocations. Retired resources count until reclaimed.
// A device with no heap report and no user cap returns MaxUint64.
func (r *Renderer) StreamingHeadroom() uint64 {
	return streamingHeadroom(r.dev.Stats(), r.cfg.VRAMBudget)
}

func streamingHeadroom(stats gfx.DeviceStats, limit uint64) uint64 {
	free := ^uint64(0)
	if limit != 0 {
		free = limit - min(limit, stats.Memory.Total())
	}
	if heap := stats.HeapBudget; heap != 0 {
		free = min(free, heap-min(heap, max(stats.Memory.Total(), stats.HeapUsage)))
	}
	return free
}

func levelsBytes(mips [][]byte) uint64 {
	var n uint64
	for _, m := range mips {
		n += uint64(len(m))
	}
	return n
}

// DestroyTexture implements [gfx.Renderer]. Destroy the materials that use
// the texture first.
func (r *Renderer) DestroyTexture(id gfx.TextureID) error {
	if _, ok := r.textures[id]; !ok {
		return fmt.Errorf("%w: texture %x", gfx.ErrInvalidHandle, uint64(id))
	}
	r.invalidateResident()
	r.table.drop(r, id)
	delete(r.textures, id)
	delete(r.displaced.sizes, id)
	r.live.forget(r, id)
	r.looks.forget(r, id)
	delete(r.autoGI.src.Textures, id)
	delete(r.rt.alpha, id)
	if texture, ok := r.neural.resident[id]; ok {
		delete(r.neural.resident, id)
		texture.free(r)
	}
	r.Defer(id.Resource())
	return nil
}

// HasTexture reports whether id is a texture of UploadTexture not yet
// destroyed: the 2D scene's particles ask before drawing one.
func (r *Renderer) HasTexture(id gfx.TextureID) bool {
	_, ok := r.textures[id]
	return ok
}
