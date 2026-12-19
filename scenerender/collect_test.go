package scenerender

import (
	"log/slog"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

type roomAssets struct {
	core.BasePlugin
	meshes
	held map[assets.Handle]bool
	mat  assets.Material
	tex  assets.Texture
	t    *testing.T
}

func (r *roomAssets) ID() string                  { return "roomassets" }
func (r *roomAssets) Provides() []core.Capability { return []core.Capability{assets.CapAssets} }
func (r *roomAssets) Init(a *core.App) error      { a.SetResource[assets.Registry](r); return nil }
func (r *roomAssets) Request(_ assets.ScopeID, g assets.GUID, _ assets.Kind) (assets.Handle, error) {
	h := assets.Handle(g[15])
	if h == 0 || r.held[h] {
		r.t.Fatalf("duplicate or zero handle %d", h)
	}
	r.held[h] = true
	return h, nil
}
func (r *roomAssets) Release(_ assets.ScopeID, h assets.Handle) error {
	if !r.held[h] {
		r.t.Fatalf("double release %d", h)
	}
	delete(r.held, h)
	return nil
}
func (r *roomAssets) Material(assets.Handle) (*assets.Material, bool) { return &r.mat, true }
func (r *roomAssets) Texture(assets.Handle) (*assets.Texture, bool)   { return &r.tex, true }

type reloadRenderer struct {
	retryRenderer
	freed []gfx.TextureID
}

func (r *reloadRenderer) DestroyTexture(id gfx.TextureID) error {
	r.freed = append(r.freed, id)
	return nil
}

func TestReplacedTextureSurvivesFailedRebind(t *testing.T) {
	p := New(Config{})
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{7: true}, meshes: meshes{rev: 2}, mat: assets.DefaultMaterial()}
	g := assets.GUID{15: 7}
	reg.mat.Textures[assets.SlotBaseColor].Texture = g
	r := &reloadRenderer{}
	p.reg, p.r = reg, r
	p.log = slog.New(slog.DiscardHandler)
	tx := &textureEntry{id: 6, rev: 1, h: 7}
	p.textures[g] = tx
	guid := uuid.UUID{15: 1}
	mat := &materialEntry{h: 1, rev: 1, id: 1, tex: gfx.MaterialTextures{BaseColor: 6}, use: uploadUse{published: 1}}
	p.materials[guid] = mat
	if !p.updateTexture(g, tx) || tx.id != 8 {
		t.Fatal("texture not replaced")
	}
	r.fail = true
	if p.updateMaterial(guid, mat) {
		t.Fatal("failed rebind succeeded")
	}
	p.sweep(1)
	if len(r.freed) != 0 || mat.tex.BaseColor != 6 || len(p.textures) != 1 {
		t.Fatal("failed rebind lost the old binding or the requested replacement", r.freed)
	}
	r.fail = false
	if !p.updateMaterial(guid, mat) {
		t.Fatal("rebind failed")
	}
	p.sweep(1)
	if len(r.freed) != 1 || r.freed[0] != 6 || mat.tex.BaseColor != 8 || len(p.retired) != 0 {
		t.Fatal("binding did not switch and retire", r.freed)
	}
}
func (*reloadRenderer) DestroyMaterial(gfx.MaterialID) error { return nil }
