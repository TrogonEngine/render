package scenerender

import (
	"log/slog"
	"testing"
	"uuid"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

type retryAssets struct{ meshes }

func (*retryAssets) Texture(assets.Handle) (*assets.Texture, bool)   { return &assets.Texture{}, true }
func (*retryAssets) Material(assets.Handle) (*assets.Material, bool) { return &assets.Material{}, true }

type retryRenderer struct {
	gfx.Renderer
	fail bool
}

func (r *retryRenderer) CreateMesh(*gfx.MeshData) (gfx.MeshID, error) {
	if r.fail {
		return 0, gfx.ErrClosed
	}
	return 7, nil
}
func (r *retryRenderer) UploadTexture(*gfx.TextureData) (gfx.TextureID, error) {
	if r.fail {
		return 0, gfx.ErrClosed
	}
	return 8, nil
}
func (r *retryRenderer) CreateMaterial(*gfx.MaterialDesc) (gfx.MaterialID, error) {
	if r.fail {
		return 0, gfx.ErrClosed
	}
	return 9, nil
}

func TestRetryFailedUploadsAtSameRevision(t *testing.T) {
	p := New(Config{Log: slog.New(slog.DiscardHandler)})
	r := &retryRenderer{fail: true}
	p.log, p.reg, p.r = p.cfg.Log, &retryAssets{meshes{mesh: face(t, nil, nil), rev: 2}}, r
	m, tx, mat := &meshEntry{h: 1}, &textureEntry{h: 2}, &materialEntry{h: 3}
	refresh := func() [3]bool {
		return [3]bool{p.updateMesh(uuid.UUID{1}, m), p.updateTexture(assets.GUID{2}, tx), p.updateMaterial(uuid.UUID{3}, mat)}
	}
	if refresh() != [3]bool{} || m.rev != 0 || tx.rev != 0 || mat.rev != 0 {
		t.Fatal("failed upload published a new revision")
	}
	r.fail = false
	if refresh() != [3]bool{true, true, true} || m.id != 7 || tx.id != 8 || mat.id != 9 {
		t.Fatal("upload did not retry the failed revision")
	}
	if refresh() != [3]bool{} {
		t.Fatal("successful upload repeated")
	}
}

func TestUploadRetryBackoff(t *testing.T) {
	var r uploadRetry
	if r.wait(1) || !r.fail() || r.wait(1) || r.fail() || !r.wait(1) || r.wait(1) {
		t.Fatal("expected one immediate retry, one logged failure, then a delay")
	}
	r.fail()
	if r.wait(2) {
		t.Fatal("new revision inherited delay")
	}
}
