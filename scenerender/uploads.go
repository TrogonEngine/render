package scenerender

import (
	"uuid"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/virtualtexture"
)

// A failed upload gets one immediate retry, then increasingly spaced retries.
// A new asset revision bypasses the delay. Only successful uploads own a rev.
type uploadRetry struct {
	revision    uint32
	delay, skip uint8
}

func (r *uploadRetry) wait(rev uint32) bool {
	if r.revision != rev {
		*r = uploadRetry{revision: rev}
	}
	if r.skip == 0 {
		return false
	}
	r.skip--
	return true
}

// fail schedules another attempt and reports whether to log the error.
func (r *uploadRetry) fail() bool {
	r.skip = r.delay
	r.delay = min(60, 2*r.delay+1)
	return r.skip == 0
}

// An upload cache entry: the asset the plugin's scope holds, the asset
// revision its GPU copy was made from, and the GPU copy (0 until made).
// logged keeps a broken asset to one log line.

type meshEntry struct {
	motion  motionBounds
	skinned bool
	joints  int
	blocks  [][2][]uvBlock
	stream  *streamedMesh
	use     uploadUse
	retry   uploadRetry
	h       assets.Handle
	rev     uint32
	id      gfx.MeshID
	logged  bool
	// mats is each submesh's default material, from the mesh asset; the
	// zero GUID is the renderer's default material.
	mats     []uuid.UUID
	morphs   meshMorphs
	clips    meshClips
	capsules fittedCapsules
}

// Optional extension of gfx.Renderer. Simple renderers can continue to
// provide only UploadTexture and keep their own residency policy.
type mipUploader interface {
	UploadTextureLevels(*gfx.TextureData, int) (gfx.TextureID, int, error)
}

type textureEntry struct {
	paged, pagesOnly bool
	nextLevels       int // zero if no more levels can be restored
	promotionRetry   uploadRetry

	used   bool
	retry  uploadRetry
	h      assets.Handle
	rev    uint32
	id     gfx.TextureID
	logged bool
}

type materialEntry struct {
	fallback uint32 // texture revision that failed to page
	pages    *streamedColor
	use      uploadUse
	wanted   [assets.NumTextureSlots]assets.GUID
	retry    uploadRetry
	h        assets.Handle
	rev      uint32
	tex      gfx.MaterialTextures // the textures id was built with
	id       gfx.MaterialID
	logged   bool
}

// renderer switches to a new renderer: the old one was closed with every
// upload on it, so the uploads are forgotten (not destroyed) and made again
// on r from the loaded assets.
func (p *Plugin) renderer(r gfx.Renderer) {
	p.r = r
	p.geometry, p.virtual = false, false
	p.mips = mipSchedule{}
	p.retired = p.retired[:0]
	for _, e := range p.meshes {
		e.stream, e.blocks = nil, nil
		e.retry = uploadRetry{}
		e.id, e.rev = 0, 0
	}
	for _, e := range p.textures {
		e.nextLevels = 0
		e.retry = uploadRetry{}
		e.id, e.rev = 0, 0
	}
	for _, e := range p.materials {
		e.pages, e.fallback = nil, 0
		e.retry = uploadRetry{}
		e.id, e.rev, e.tex = 0, 0, gfx.MaterialTextures{}
	}
	p.cloths.forget()
	clear(p.screenPictures)
	for _, f := range p.films {
		f.screen, f.mat, f.failed = nil, 0, false
	}
	for _, e := range p.clips {
		clear(e.frames) // they went with the device
	}
	for _, e := range p.skies.tables {
		e.rev, e.set = 0, false
	}
	for _, i := range p.impostors {
		i.image, i.stamp = render.Impostor{}, 0
	}
	p.resetShaders()
}

// refresh brings every upload up to date with its asset: a load that
// finished is uploaded, a hot reload is uploaded again and the old GPU copy
// freed. Textures go first, so a material sees its textures this frame. It
// reports whether any upload changed. Bound shaders are sent to the
// renderer too; a shader swap does not change the packet (the renderer
// draws the kept packet with the new pipelines).
func (p *Plugin) refresh() bool {
	p.updateShaders()
	changed := p.refreshPolicy()
	for g, e := range p.textures {
		if !e.pagesOnly {
			changed = p.updateTexture(g, e) || changed
		}
	}
	for g, e := range p.meshes {
		changed = p.updateMesh(g, e) || changed
	}
	if p.capture == nil && !p.mips.pending.IsZero() {
		changed = p.promoteMip() || changed
	}
	for g, e := range p.materials {
		changed = p.updateMaterial(g, e) || changed
	}
	return p.finishBake() || changed
}

// meshFor returns the upload entry for a mesh GUID, requesting the mesh
// on first sight; its id is 0 until the mesh is uploaded. It returns nil
// for the nil GUID.
func (p *Plugin) meshFor(g uuid.UUID) *meshEntry {
	if g == (uuid.UUID{}) {
		return nil
	}
	e := p.meshes[g]
	if e != nil {
		e.use.touch(p)
		return e
	}
	e = &meshEntry{}
	e.use.touch(p)
	p.meshes[g] = e
	h, err := p.reg.Request(p.scope, assets.GUID(g), assets.KindMesh)
	if err != nil {
		e.logged = true
		p.log.Error("scenerender: requesting mesh", "guid", g, "err", err)
		return e
	}
	e.h = h
	p.updateMesh(g, e)
	return e
}

// materialFor returns the uploaded material for a material GUID, or 0 (the
// default material) for the nil GUID and until it is uploaded.
func (p *Plugin) materialFor(g uuid.UUID) gfx.MaterialID {
	if g == (uuid.UUID{}) {
		return 0
	}
	e := p.materials[g]
	if e != nil {
		e.use.touch(p)
		return e.id
	}
	e = &materialEntry{}
	e.use.touch(p)
	p.materials[g] = e
	h, err := p.reg.Request(p.scope, assets.GUID(g), assets.KindMaterial)
	if err != nil {
		e.logged = true
		p.log.Error("scenerender: requesting material", "guid", g, "err", err)
		return 0
	}
	e.h = h
	p.updateMaterial(g, e)
	return e.id
}

// uploadedTexture resolves a material's texture GUID: the uploaded
// texture, or 0 until it is uploaded. It requests the texture on first
// sight.
func (p *Plugin) uploadedTexture(g assets.GUID) gfx.TextureID {
	e := p.requestTexture(g)
	if e.pagesOnly {
		e.pagesOnly = false
		p.updateTexture(g, e)
	}
	return e.id
}

func (p *Plugin) requestTexture(g assets.GUID) *textureEntry {
	e := p.textures[g]
	if e == nil {
		e = &textureEntry{pagesOnly: true}
		p.textures[g] = e
		h, err := p.reg.Request(p.scope, g, assets.KindTexture)
		if err != nil {
			e.logged = true
			p.log.Error("scenerender: requesting texture", "guid", uuid.UUID(g), "err", err)
			return e
		}
		e.h = h
	}
	return e
}

// loadingMesh and loadingMaterial report whether an asset is still
// loading. One that is ready but has no upload failed to upload: refresh
// and the first request upload a ready asset at once.
func (p *Plugin) loadingMesh(g uuid.UUID) bool {
	e := p.meshes[g]
	return e != nil && e.id == 0 && p.loading(e.h)
}

func (p *Plugin) loadingMaterial(g uuid.UUID) bool {
	e := p.materials[g]
	return e != nil && e.id == 0 && p.loading(e.h)
}

func (p *Plugin) loading(h assets.Handle) bool {
	if h == 0 {
		return false
	}
	return p.reg.Status(h).State == assets.StatePending
}

// ready reports whether h has contents newer than rev, logging a failed
// load once.
func (p *Plugin) ready(h assets.Handle, rev uint32, logged *bool, what string, g uuid.UUID) (uint32, bool) {
	if h == 0 {
		return 0, false
	}
	st := p.reg.Status(h)
	switch st.State {
	case assets.StateReady:
		if st.Err != nil && !*logged { // a reload failed; the last good contents stay
			*logged = true
			p.log.Error("scenerender: reloading "+what, "guid", g, "err", st.Err)
		}
		return st.Revision, st.Revision != rev
	case assets.StateFailed:
		if !*logged {
			*logged = true
			p.log.Error("scenerender: loading "+what, "guid", g, "err", st.Err)
		}
	}
	return 0, false
}

func (p *Plugin) updateMesh(g uuid.UUID, e *meshEntry) bool {
	rev, changed := p.ready(e.h, e.rev, &e.logged, "mesh", g)
	if !changed || e.retry.wait(rev) {
		return false
	}
	m, ok := p.reg.Mesh(e.h)
	if !ok {
		return false
	}
	data, err := m.MeshData()
	if err != nil {
		if e.retry.fail() {
			p.log.Error("scenerender: mesh", "guid", g, "err", err)
		}
		return false
	}
	joints := 0
	if p.cfg.Skin != nil && p.cfg.Pose != nil {
		data.Skin = p.cfg.Skin(g)
		for _, inf := range data.Skin {
			for _, index := range inf.Joints {
				// The vertex shader fetches all four matrices before weighting.
				joints = max(joints, int(index)+1)
			}
		}
	}
	stream := p.pageMesh(&data)
	var id gfx.MeshID
	if stream == nil {
		id, err = p.r.CreateMesh(&data)
	}
	if err != nil {
		if e.retry.fail() {
			p.log.Error("scenerender: uploading mesh", "guid", g, "err", err)
		}
		return false
	}
	p.freeMesh(e)
	e.stream, e.blocks = stream, nil
	e.skinned, e.joints = len(data.Skin) > 0, joints
	e.id, e.logged, e.rev, e.retry = id, false, rev, uploadRetry{}
	e.morphs.load(m)
	e.clips.load(m)
	if p.cfg.MotionRadius == 0 {
		e.motion = meshBounds(&data, joints)
	}
	e.mats = e.mats[:0]
	for _, s := range m.Submeshes {
		e.mats = append(e.mats, uuid.UUID(m.Materials[s.Material]))
	}
	if len(e.mats) == 0 {
		e.mats = append(e.mats, uuid.UUID{})
	}
	return true
}

func (p *Plugin) updateTexture(g assets.GUID, e *textureEntry) bool {
	rev, changed := p.ready(e.h, e.rev, &e.logged, "texture", uuid.UUID(g))
	if !changed || e.retry.wait(rev) {
		return false
	}
	t, ok := p.reg.Texture(e.h)
	if !ok {
		return false
	}
	data := t.TextureData()
	var id gfx.TextureID
	var err error
	var levels int
	if r, ok := p.r.(mipUploader); ok {
		id, levels, err = r.UploadTextureLevels(&data, 0)
	} else {
		id, err = p.r.UploadTexture(&data)
	}
	if err != nil {
		if e.retry.fail() {
			p.log.Error("scenerender: uploading texture", "guid", uuid.UUID(g), "err", err)
		}
		return false
	}
	e.nextLevels = p.nextLevels(levels, &data)
	e.promotionRetry = uploadRetry{}
	if e.id != 0 {
		p.retired = append(p.retired, e.id)
	}
	e.id, e.logged, e.rev, e.retry = id, false, rev, uploadRetry{}
	return true
}

// updateMaterial builds the material when it loads or reloads, and again
// when one of its textures is uploaded or replaced: until a texture
// arrives, the material draws without it.
func (p *Plugin) updateMaterial(g uuid.UUID, e *materialEntry) bool {
	rev, changed := p.ready(e.h, e.rev, &e.logged, "material", g)
	if rev == 0 && !changed {
		rev = e.rev // not ready, or unchanged: still check its textures
	}
	if rev == 0 {
		return false
	}
	m, ok := p.reg.Material(e.h)
	if !ok {
		return false
	}
	// p.desc, not a local: a local whose address reaches CreateMaterial
	// would be allocated on every call, and this runs every frame.
	data, colorRev := p.virtualBase(m)
	base := m.Textures[assets.SlotBaseColor].Texture
	var detail detailMaps
	if colorRev != 0 {
		var ok bool
		detail, ok = p.virtualDetail(m, data.Width)
		if !ok {
			colorRev = 0
		}
	}
	if changed || e.wanted[assets.SlotBaseColor] != base {
		e.fallback = 0
	}
	if colorRev != 0 && colorRev == e.fallback {
		colorRev = 0
	}
	// Keep the source CPU-only until its dimensions and format are known.
	pendingBase := p.virtual && !base.IsZero() && p.textures[base] != nil && p.textures[base].pagesOnly && p.loading(p.textures[base].h)
	if colorRev != 0 || pendingBase || detail.pending {
		plain := *m
		plain.Textures[assets.SlotBaseColor].Texture = assets.GUID{}
		if colorRev != 0 || detail.pending {
			plain.Textures[assets.SlotNormal].Texture = assets.GUID{}
			plain.Textures[assets.SlotMetallicRoughness].Texture = assets.GUID{}
		}
		p.desc = plain.MaterialDesc(p.textureID)
		// The virtual binding supplies the atlas after material extraction.
		// Keep its authored UV selector while suppressing the full-size upload.
		if m.Textures[assets.SlotBaseColor].TexCoord == 1 {
			p.desc.Textures.UV1 |= gfx.TexBaseColor
		}
	} else {
		p.desc = m.MaterialDesc(p.textureID)
	}
	sameColor := colorRev == 0 && e.pages == nil || e.pages != nil && e.pages.guid == base && e.pages.rev == colorRev && e.pages.detail == detail.key
	for i, ref := range m.Textures {
		e.wanted[i] = ref.Texture
	}
	if !changed && sameColor && p.desc.Textures == e.tex {
		return false
	}
	if e.retry.wait(rev) {
		return false
	}
	var id gfx.MaterialID
	var err error
	var pages *streamedColor
	if colorRev != 0 {
		pages, err = p.bindMaps(base, &data, colorRev, detail)
		if err == nil {
			id = pages.binding.Material()
		} else if err == virtualtexture.ErrAtlasBudget {
			// Retain the previous material under pressure. New materials
			// keep their authored tint without allocating a full-size copy.
			if e.id != 0 {
				e.retry.fail()
				return false
			}
		} else {
			p.log.Warn("scenerender: falling back to a regular base color texture", "guid", g, "err", err)
			e.fallback = colorRev
			p.desc = m.MaterialDesc(p.textureID)
		}
	}
	if pages == nil {
		id, err = p.r.CreateMaterial(&p.desc)
	}
	if err != nil {
		if e.retry.fail() {
			p.log.Error("scenerender: creating material", "guid", g, "err", err)
		}
		return false
	}
	p.freeMaterial(e)
	e.pages = pages
	e.id, e.tex, e.logged = id, p.desc.Textures, false
	e.rev, e.retry = rev, uploadRetry{}
	return true
}
