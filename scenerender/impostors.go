package scenerender

import (
	"cmp"
	"context"
	"sync/atomic"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
)

// impostorFade is where the picture has replaced the mesh, as a multiple of
// gfx.SceneImpostor.Distance. The two cross-fade up to there.
const impostorFade = 1.1

// Optional extension of gfx.Renderer. Without it every mesh draws in full.
type impostorUploader interface {
	CreateImpostor(*render.ImpostorData) (render.Impostor, error)
	DestroyImpostor(render.Impostor) error
}

// impostorKey is what a picture shows: a mesh and the material that
// replaces its own ones, or the nil GUID.
type impostorKey struct{ mesh, material uuid.UUID }

type impostorEntry struct {
	use   uploadUse
	stamp uint64 // the asset revisions of image, or of the bake that failed
	image render.Impostor
}

// impostorBake runs on a worker. Only one runs at a time: it uses every
// processor.
type impostorBake struct {
	key   impostorKey
	stamp uint64
	data  *render.ImpostorData
	err   error
	done  atomic.Bool
}

// impostorFor returns the picture of a mesh to draw at pos and how much of
// it shows: 0 is the mesh alone and 1 the picture alone.
func (p *Plugin) impostorFor(e world.Entity, mi *gfx.MeshInstance, me *meshEntry, pos mgl32.Vec3) (*impostorEntry, float32) {
	c := p.pictures.Get(e)
	if c == nil || !(c.Distance > 0) || !p.hasEye || me.skinned || len(me.morphs.defaults) != 0 {
		return nil, 0
	}
	if _, ok := p.r.(impostorUploader); !ok {
		return nil, 0
	}
	p.snapshot.impostors = true
	key := impostorKey{mi.Mesh, mi.Material}
	i := p.impostors[key]
	if i == nil {
		i = &impostorEntry{}
		p.impostors[key] = i
	}
	i.use.touch(p)
	stamp, ready := p.impostorStamp(mi, me)
	if !ready || i.stamp != stamp {
		p.pending++ // keep the frames coming until the picture is there
		if ready && p.bake == nil {
			p.startBake(key, stamp, mi, me)
		}
	}
	if i.image.Mesh == 0 {
		return nil, 0
	}
	near := c.Distance
	return i, min(1, max(0, (pos.Sub(p.eye).Len()-near)/(near*(impostorFade-1))))
}

// impostorStamp mixes the revisions of everything a picture shows. It
// reports false until all of it has loaded or failed.
func (p *Plugin) impostorStamp(mi *gfx.MeshInstance, me *meshEntry) (uint64, bool) {
	stamp := uint64(14695981039346656037)
	ready := true
	add := func(h assets.Handle, rev uint32) {
		ready = ready && !p.loading(h)
		stamp = (stamp ^ uint64(rev+1)) * 1099511628211
	}
	add(me.h, me.rev)
	for _, own := range me.mats {
		g := cmp.Or(mi.Material, own)
		if g == (uuid.UUID{}) {
			add(0, 0)
			continue
		}
		p.materialFor(g)
		m := p.materials[g]
		add(m.h, p.revision(m.h))
		for _, guid := range m.wanted {
			if !guid.IsZero() {
				h := p.requestTexture(guid).h
				add(h, p.revision(h))
			}
		}
	}
	return stamp, ready
}

func (p *Plugin) revision(h assets.Handle) uint32 {
	if h == 0 {
		return 0
	}
	return p.reg.Status(h).Revision
}

func (p *Plugin) startBake(key impostorKey, stamp uint64, mi *gfx.MeshInstance, me *meshEntry) {
	b := &impostorBake{key: key, stamp: stamp}
	p.bake = b
	parts, err := p.impostorParts(mi, me)
	if err != nil {
		b.err = err
		b.done.Store(true)
		return
	}
	work := func(context.Context) error {
		b.data, b.err = render.BakeImpostor(parts, render.ImpostorConfig{})
		b.done.Store(true)
		return nil
	}
	if p.tasks == nil {
		_ = work(context.Background())
	} else if err := p.tasks.Go("impostor", work); err != nil {
		b.err = err
		b.done.Store(true)
	}
}

func (p *Plugin) impostorParts(mi *gfx.MeshInstance, me *meshEntry) ([]render.ImpostorPart, error) {
	mesh, ok := p.reg.Mesh(me.h)
	if !ok {
		return nil, core.Codef(core.CodeNotFound, "the mesh is gone")
	}
	data, err := mesh.MeshData()
	if err != nil {
		return nil, err
	}
	// One copy per texture, so that parts sharing it decode it once.
	pixels := map[assets.GUID]*gfx.TextureData{}
	parts := make([]render.ImpostorPart, len(me.mats))
	for i, own := range me.mats {
		part := &parts[i]
		part.Mesh, part.Submesh = &data, i
		part.Material.Params = gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .6}
		entry := p.materials[cmp.Or(mi.Material, own)]
		if entry == nil {
			continue
		}
		m, ok := p.reg.Material(entry.h)
		if !ok {
			continue
		}
		part.Material = m.MaterialDesc(func(assets.GUID) gfx.TextureID { return 0 })
		load := func(slot assets.TextureSlot) *gfx.TextureData {
			g := m.Textures[slot].Texture
			if t := p.textures[g]; !g.IsZero() && pixels[g] == nil && t != nil {
				if source, ok := p.reg.Texture(t.h); ok {
					d := source.TextureData()
					pixels[g] = &d
				}
			}
			return pixels[g]
		}
		part.Textures = render.ImpostorTextures{
			BaseColor: load(assets.SlotBaseColor), MetallicRoughness: load(assets.SlotMetallicRoughness),
			Normal: load(assets.SlotNormal), Occlusion: load(assets.SlotOcclusion), Emissive: load(assets.SlotEmissive),
		}
	}
	return parts, nil
}

// finishBake uploads a finished picture. It reports whether one changed.
func (p *Plugin) finishBake() bool {
	b := p.bake
	if b == nil || !b.done.Load() {
		return false
	}
	p.bake = nil
	i := p.impostors[b.key]
	r, ok := p.r.(impostorUploader)
	if i == nil || !ok {
		return false // the object left the scene meanwhile
	}
	var image render.Impostor
	err := b.err
	if err == nil {
		image, err = r.CreateImpostor(b.data)
	}
	// A failed bake keeps the mesh, until one of its assets changes.
	i.stamp = b.stamp
	p.freeImpostor(i)
	i.image = image
	if err != nil {
		p.log.Warn("scenerender: no impostor", "mesh", b.key.mesh, "err", err)
	}
	return true
}

func (p *Plugin) freeImpostor(i *impostorEntry) {
	if r, ok := p.r.(impostorUploader); ok && i.image.Mesh != 0 {
		if err := r.DestroyImpostor(i.image); err != nil {
			p.log.Error("scenerender: releasing impostor", "err", err)
		}
	}
	i.image = render.Impostor{}
}

func (p *Plugin) sweepImpostors(published uint64) {
	for key, i := range p.impostors {
		if i.use.expired(published) {
			p.freeImpostor(i)
			delete(p.impostors, key)
		}
	}
}
