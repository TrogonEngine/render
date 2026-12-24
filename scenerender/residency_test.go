package scenerender

import (
	"log/slog"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// Exercise the cache against the optional mip upload contract. The device
// side of the contract is covered by the testscene integration tests.
type residencyRenderer struct {
	reloadRenderer
	available, attempts int
	reject              bool
}

func (*residencyRenderer) Caps() gfx.Caps { return gfx.Caps{} }
func (r *residencyRenderer) UploadTextureLevels(_ *gfx.TextureData, levels int) (gfx.TextureID, int, error) {
	if levels == 0 {
		levels = 1
	}
	if levels > r.available {
		return 0, 0, nil
	}
	r.attempts++
	if r.reject {
		return 0, 0, gfx.ErrClosed
	}
	return gfx.TextureID(levels), levels, nil
}

func TestViewportMipRecovery(t *testing.T) {
	r := &residencyRenderer{available: 1}
	log := slog.New(slog.DiscardHandler)
	p := New(Config{})
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{rev: 1}, mat: assets.DefaultMaterial(),
		tex: assets.Texture{Width: 4, Height: 4, Format: assets.TexRGBA8SRGB, Mips: [][]byte{make([]byte, 64), make([]byte, 16), make([]byte, 4)}}}
	p.log, p.reg, p.r, p.publishing = log, reg, r, 1
	defer func() {
		if err := p.Shutdown(nil); err != nil {
			t.Error(err)
		}
	}()
	g := assets.GUID{15: 7}
	reg.mat.Textures[assets.SlotBaseColor].Texture = g
	reg.mat.Features = reg.mat.DerivedFeatures()
	a, b := uuid.UUID{15: 1}, uuid.UUID{15: 2}

	p.materialFor(a)
	p.materialFor(b)
	tx := p.textures[g]
	check := func(levels int, allocs int) {
		t.Helper()
		if r.attempts != allocs || int(tx.id) != levels || p.materials[a].tex.BaseColor != tx.id || p.materials[b].tex.BaseColor != tx.id {
			t.Fatalf("want %d levels and %d allocations, got %d levels and %d allocations with bindings %v and %v", levels, allocs, tx.id, r.attempts, p.materials[a].tex.BaseColor, p.materials[b].tex.BaseColor)
		}
	}
	advance := func(n int) {
		for range n {
			p.sweep(1)
			p.scheduleMip()
			p.refresh()
		}
	}
	advance(80)
	check(1, 1)
	r.available = 2
	r.reject = true
	advance(8)
	check(1, 2)
	r.reject = false
	advance(8)
	check(2, 3)
	advance(80)
	check(2, 3)
	r.available = 3
	// Borrowed capture material must survive until it is returned.
	p.materials[b].use.captures = map[*core.World]uint64{nil: 1}
	p.mips.pending = g
	if p.refresh() {
		t.Fatal("replaced a borrowed texture")
	}
	p.materials[b].use.captures = nil
	check(2, 3)
	advance(8)
	check(3, 4)
	advance(160)
	check(3, 4)
	if len(p.retired) > 0 || tx.nextLevels != 0 || len(r.freed) != 2 || r.freed[0] != 1 || r.freed[1] != 2 {
		t.Fatal("unexpected resident state", tx, p.retired)
	}
}

func TestMipScheduleRotatesInGUIDOrder(t *testing.T) {
	p := New(Config{})
	for _, n := range []byte{5, 1, 4} {
		p.textures[assets.GUID{15: n}] = &textureEntry{nextLevels: 2, id: gfx.TextureID(n)}
		p.bound[gfx.TextureID(n)] = true
	}
	for _, n := range []byte{1, 4, 5, 1} {
		for range 8 {
			p.scheduleMip()
		}
		if p.mips.pending[15] != n {
			t.Fatalf("got %v want %d", p.mips.pending, n)
		}
	}
}
