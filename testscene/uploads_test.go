package testscene_test

import (
	"errors"
	"log/slog"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	worldplugin "github.com/trogonengine/core/world"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/scenerender"
	"github.com/trogonengine/render/testscene"
)

// Three room meshes, each with its own material, share one texture.
type roomAssets struct {
	core.BasePlugin
	assets.Registry
	mesh *assets.Mesh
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

func (r *roomAssets) Mesh(assets.Handle) (*assets.Mesh, bool) { return r.mesh, true }
func (*roomAssets) NewScope(string) (assets.ScopeID, error)   { return 1, nil }
func (*roomAssets) ReleaseScope(assets.ScopeID) error         { return nil }
func (*roomAssets) Subscribe(func(assets.Event)) func()       { return func() {} }
func (*roomAssets) Status(assets.Handle) assets.Status {
	return assets.Status{State: assets.StateReady, Revision: 1}
}

func TestCollectRoomUploads(t *testing.T) {
	reg := &roomAssets{t: t, held: make(map[assets.Handle]bool), mesh: testscene.MeshAsset(testscene.CubeMesh()), mat: assets.DefaultMaterial(),
		tex: assets.Texture{Format: assets.TexRGBA8SRGB, Width: 1, Height: 1, Mips: [][]byte{{128, 128, 128, 255}}}}
	reg.mat.Textures[assets.SlotBaseColor].Texture = assets.GUID{15: 7}
	reg.mat.Features = reg.mat.DerivedFeatures()
	dev := null.NewPlugin(null.Config{Lag: 2})
	rp := render.NewPlugin(render.Config{NoBackgroundPrewarm: true})
	p := scenerender.New(scenerender.Config{Width: 64, Height: 36})
	app := core.NewApp(dev, rp, reg, worldplugin.New(), p)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
	}()
	var rooms [3]*core.World
	for i, name := range []string{"edit:a", "edit:b", "edit:preview"} {
		w, err := app.CreateWorld(core.WorldConfig{Name: name, Mode: core.WorldEdit})
		if err != nil {
			t.Fatal(err)
		}
		rooms[i] = w
		s, _ := world.StoreOf(w)
		for j, c := range []core.ComponentID{gfx.CameraComponentID, gfx.MeshInstanceComponentID} {
			e, err := s.Spawn(testscene.EntityID(j))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Add(e, world.TransformComponentID); err != nil {
				t.Fatal(err)
			}
			v, err := s.Add(e, c)
			if err != nil {
				t.Fatal(err)
			}
			if c == gfx.MeshInstanceComponentID {
				mi := v.(*gfx.MeshInstance)
				mi.Mesh = uuid.UUID{15: byte(i + 1)}
				mi.Material = uuid.UUID{15: byte(i + 4)}
			}
		}
	}
	frames := func(n int) {
		t.Helper()
		for range n {
			if err := app.Frame(0); err != nil {
				t.Fatal(err)
			}
			if err := rp.Err(); err != nil {
				t.Fatal(err)
			}
		}
	}
	frames(3)
	var preview gfx.FramePacket
	if pending, err := p.ExtractWorld(rooms[2], &preview); err != nil || pending != 0 || len(preview.Instances) != 1 {
		t.Fatal("preview", pending, err, len(preview.Instances))
	}
	// All three rooms use the same shader variants. Finish their pending
	// builds before measuring live handles across room changes.
	if err := rp.Renderer().PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := rp.Renderer().PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	var stable gfx.HandleCounts
	for i := range 100 {
		room := (i + 1) % 2
		p.SetWorld(rooms[room].Name())
		frames(6) // a new publication, then reuse, even as the previous room is reclaimed
		front, _ := app.MustResource[*gfx.Packets]().Front()
		if len(front.Instances) != 1 || len(reg.held) != 5 {
			t.Fatalf("switch %d: instances %d, held %v", i, len(front.Instances), reg.held)
		}
		for j, in := range []gfx.Instance{front.Instances[0], preview.Instances[0]} {
			id := byte(room + 1)
			if j == 1 {
				id = 3
			}
			if !reg.held[assets.Handle(id)] || !reg.held[assets.Handle(id+3)] || !reg.held[7] || in.Mesh == 0 || in.Material == 0 {
				t.Fatalf("switch %d: invalid instance %d", i, j)
			}
		}
		live := dev.Device().Counts().Live
		if i == 4 {
			stable = live
		}
		if i > 4 && live != stable {
			t.Fatalf("switch %d: live %v, want %v", i, live, stable)
		}
	}
	for _, w := range rooms {
		if err := app.DestroyWorld(w); err != nil {
			t.Fatal(err)
		}
	}
	frames(1)
	if len(reg.held) != 5 {
		t.Fatal("no grace period", reg.held)
	}
	frames(1)
	if len(reg.held) != 0 {
		t.Fatal("after last world", reg.held)
	}
}

type residencyDevice struct {
	*null.Device
	free   uint64
	allocs int
	reject bool
}

func (d *residencyDevice) Stats() gfx.DeviceStats {
	s := d.Device.Stats()
	s.HeapBudget = 1 << 30
	s.HeapUsage = s.HeapBudget - d.free
	return s
}

func (d *residencyDevice) CreateTexture(desc *gfx.TextureDesc) (gfx.TextureID, error) {
	if desc.Tag == gfx.MemTexture {
		d.allocs++
		if d.reject {
			return 0, errors.New("device busy")
		}
	}
	return d.Device.CreateTexture(desc)
}

// A device without BC support must reserve the decoded bytes and can
// restore a level smaller than one source block.
func TestMipUpgradeAfterDecode(t *testing.T) {
	dev := &residencyDevice{Device: null.New(null.Config{}), free: 1 << 30}
	r, err := render.New(dev, render.Config{Logger: slog.New(slog.DiscardHandler), NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(r.Close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	tex := assets.Texture{Width: 4, Height: 4, Format: assets.TexBC1, Mips: [][]byte{make([]byte, 8), make([]byte, 8), make([]byte, 8)}}
	data := tex.TextureData()
	dev.free = 19
	dev.allocs = 0
	if id, _, err := r.UploadTextureLevels(&data, 2); err != nil || id != 0 || dev.allocs != 0 {
		t.Fatal("accepted decoded chain over budget", id, err)
	}
	dev.free = 20
	id, n, err := r.UploadTextureLevels(&data, 2)
	if err != nil || id == 0 || n != 2 || dev.Bytes(id.Resource()) != 20 {
		t.Fatal(id, n, err)
	}
	if _, _, err := r.UploadTextureLevels(&data, 4); err == nil {
		t.Fatal("accepted missing source levels")
	}
}

// Exercise the renderer with a device that has room for the old level,
// then enough room to allocate a replacement while the old ID is live.
func TestMipUploadBudget(t *testing.T) {
	dev := &residencyDevice{Device: null.New(null.Config{}), free: 1 << 30}
	r, err := render.New(dev, render.Config{Logger: slog.New(slog.DiscardHandler), NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(r.Close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	tex := assets.Texture{Width: 4, Height: 4, Format: assets.TexRGBA8SRGB, Mips: [][]byte{make([]byte, 64), make([]byte, 16), make([]byte, 4)}}
	data := tex.TextureData()
	dev.free, dev.allocs = 4, 0
	old, n, err := r.UploadTextureLevels(&data, 0)
	if err != nil || old == 0 || n != 1 || dev.allocs != 1 || r.Stats().Memory.DroppedMips != 2 {
		t.Fatal(old, n, err)
	}
	dev.free = 16
	if id, _, err := r.UploadTextureLevels(&data, 2); err != nil || id != 0 || dev.allocs != 1 {
		t.Fatal(id, err)
	}
	dev.free, dev.reject = 20, true
	if id, _, err := r.UploadTextureLevels(&data, 2); err == nil || id != 0 || dev.allocs != 2 {
		t.Fatal(id, err)
	}
	dev.reject = false
	id, n, err := r.UploadTextureLevels(&data, 2)
	if err != nil || n != 2 || dev.Bytes(id.Resource()) != 20 || dev.Bytes(old.Resource()) != 4 || dev.allocs != 3 {
		t.Fatal(id, n, err)
	}
}
