package scenerender

import (
	"encoding/binary"
	"image"
	"log/slog"
	"math"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/virtualtexture"
)

type streamingAssets struct {
	roomAssets
	pending bool
}

func (r *streamingAssets) Status(h assets.Handle) assets.Status {
	if h == 3 && r.pending {
		return assets.Status{State: assets.StatePending}
	}
	return r.meshes.Status(h)
}

func (r *streamingAssets) Texture(h assets.Handle) (*assets.Texture, bool) {
	if r.pending {
		return nil, false
	}
	return &r.tex, true
}

func gridAsset(n int) *assets.Mesh {
	m := &assets.Mesh{Name: "terrain", Layout: assets.StandardLayout, VertexCount: uint32((n + 1) * (n + 1)), IndexFormat: assets.Index32}
	for y := 0; y <= n; y++ {
		for x := 0; x <= n; x++ {
			u, v := float32(x)/float32(n), float32(y)/float32(n)
			for _, f := range [...]float32{2*u - 1, 2*v - 1, 0, 0, 0, 1, u, v, 1, 0, 0, 1} {
				m.Vertices = binary.LittleEndian.AppendUint32(m.Vertices, math.Float32bits(f))
			}
		}
	}
	for y := range n {
		for x := range n {
			a := uint32(y*(n+1) + x)
			b := a + uint32(n+1)
			for _, i := range [...]uint32{a, a + 1, b + 1, a, b + 1, b} {
				m.Indices = binary.LittleEndian.AppendUint32(m.Indices, i)
			}
		}
	}
	return m
}

func TestVisibleUV(t *testing.T) {
	for _, size := range []int{1, 64} {
		m := gridAsset(size)
		blocks := uvBlocks(m, 0)
		for _, c := range []struct {
			model mgl32.Mat4
			want  image.Rectangle
		}{
			{mgl32.Ident4(), image.Rect(0, 0, 2048, 2048)},
			{mgl32.Translate3D(3, 0, 0), image.Rectangle{}},
			{mgl32.Translate3D(0, 0, -1), image.Rectangle{}},
			{mgl32.Scale3D(4, 4, 1), image.Rect(768, 768, 1281, 1281)},
			{mgl32.Translate3D(-1, 0, 0), image.Rect(1024, 0, 2048, 2048)},
		} {
			if got := visibleUV(m, blocks, c.model, 2048); got != c.want {
				t.Errorf("grid %d, got %v, want %v", size, got, c.want)
			}
		}
	}
}

// TestVisibleUVExtendedLayout: meshes with a second UV set and vertex
// colours page their textures from the same UV set 0 as standard ones.
func TestVisibleUVExtendedLayout(t *testing.T) {
	for _, l := range []assets.VertexLayout{assets.StandardLayout, assets.StandardLayout | assets.AttrUV1, assets.StandardLayout | assets.AttrColor, assets.StandardLayout | assets.AttrUV1 | assets.AttrColor} {
		if !pagedLayout(l) {
			t.Errorf("layout %b not paged", l)
		}
	}
	if pagedLayout(assets.AttrPosition | assets.AttrNormal) {
		t.Error("layout without UVs paged")
	}
	std := gridAsset(64)
	ext := &assets.Mesh{Name: std.Name, Layout: assets.StandardLayout | assets.AttrUV1 | assets.AttrColor, VertexCount: std.VertexCount, IndexFormat: std.IndexFormat, Indices: std.Indices}
	for v := range int(std.VertexCount) {
		ext.Vertices = append(ext.Vertices, std.Vertices[v*48:(v+1)*48]...)
		for _, f := range [...]float32{0.5, 0.25, 1, 0, 0, 1} { // UV1, colour
			ext.Vertices = binary.LittleEndian.AppendUint32(ext.Vertices, math.Float32bits(f))
		}
	}
	sb, eb := uvBlocks(std, 0), uvBlocks(ext, 0)
	offset, ok := ext.Layout.Offset(assets.AttrUV1)
	if !ok {
		t.Fatal("missing UV1")
	}
	second := blocksForUV(ext, 0, int(offset))
	for _, model := range []mgl32.Mat4{mgl32.Ident4(), mgl32.Scale3D(4, 4, 1), mgl32.Translate3D(-1, 0, 0)} {
		if got, want := visibleUV(ext, second, model, 2048), image.Rect(1024, 512, 1025, 513); got != want {
			t.Errorf("UV1 pages after clipping: got %v want %v", got, want)
		}
		if got, want := visibleUV(ext, eb, model, 2048), visibleUV(std, sb, model, 2048); got != want {
			t.Errorf("extended layout %v, standard %v", got, want)
		}
	}
}

func TestSceneStreamingSwitchAndResidency(t *testing.T) {
	dev := null.New(null.Config{Lag: 2})
	defer dev.Close()
	r, err := render.New(dev, render.Config{VirtualTextures: true, ShadowSize: 64, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m := gridAsset(80)
	reg := &streamingAssets{roomAssets: roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{mesh: m, rev: 1}, mat: assets.DefaultMaterial(), tex: assets.Texture{Name: "ground", Format: assets.TexRGBA8SRGB, Width: 2048, Height: 2048, Mips: [][]byte{make([]byte, 2048*2048*4)}}}, pending: true}
	texture := assets.GUID{15: 3}
	reg.mat.Textures[assets.SlotBaseColor].Texture = texture
	_, _, store := morphScene(t, m)
	mesh, material := uuid.UUID{15: 1}, uuid.UUID{15: 2}
	obj := gfx.DefaultMeshInstance()
	obj.Mesh, obj.Material = mesh, material
	e := store.at(mgl32.Vec3{}, gfx.MeshInstanceComponentID, &obj)
	transform := e[world.GlobalTransformComponentID].(*world.GlobalTransform)
	transform.Scale = mgl32.Vec3{4, 4, 1}
	p := New(Config{})
	p.reg, p.log, p.r, p.publishing = reg, slog.New(slog.DiscardHandler), r, 1
	defer p.Shutdown(nil)
	packet := &gfx.FramePacket{}
	draw := func() {
		packet.Reset()
		packet.Views = append(packet.Views, gfx.View{Width: 512, Height: 512, Proj: mgl32.Ident4(), View: mgl32.Ident4()})
		p.draw(nil, r, store, packet)
		p.sweep(1)
		if len(packet.Instances) == 0 || packet.Instances[0].Material == 0 || packet.Instances[0].Mesh == 0 {
			t.Fatal("missing fallback or streamed draw")
		}
	}
	draw()
	if p.pending == 0 || !p.textures[texture].pagesOnly || p.textures[texture].id != 0 {
		t.Fatal("load did not defer texture upload")
	}
	reg.pending = false
	draw()
	mat := p.materials[material]
	if mat.pages == nil || p.pending == 0 {
		t.Fatal("ready texture did not start paging")
	}
	for range 12 {
		draw()
	}
	st, err := mat.pages.cache.Update(image.Rect(768, 768, 1281, 1281), 0, 0)
	if err != nil || st.Mip != 0 || st.Resident != 26 || st.Pending != 0 || p.pending != 0 {
		t.Fatal("visible UVs did not settle", st, p.pending, err)
	}
	if err := r.SetGraphicsFeatures(false, true, false); err != nil {
		t.Fatal(err)
	}
	draw()
	if p.meshes[mesh].stream == nil || mat.pages != nil || p.textures[texture].id == 0 || mat.tex.BaseColor != p.textures[texture].id {
		t.Fatal("failed switching on mesh streaming or restoring ordinary material")
	}
	if p.pending == 0 {
		t.Error("expected deferred fine pages")
	}
	for range 12 {
		draw()
	}
	if p.pending != 0 || len(packet.Instances) < 2 {
		t.Fatal("mesh pages did not settle", p.pending, len(packet.Instances))
	}
	if err := r.SetGraphicsFeatures(false, false, true); err != nil {
		t.Fatal(err)
	}
	draw()
	if p.meshes[mesh].stream != nil || len(packet.Instances) != 1 || mat.pages == nil || p.textures[texture].id != 0 {
		t.Fatal("old residency survived live policy change")
	}
	p.sweep(2)
	p.sweep(2)
	if len(reg.held) != 0 || len(p.materials)+len(p.textures)+len(p.meshes) != 0 {
		t.Fatal("eviction retained scene assets", reg.held)
	}
}

func TestVirtualShaderConflictUsesOrdinaryUpload(t *testing.T) {
	dev := null.New(null.Config{})
	defer dev.Close()
	r, err := render.New(dev, render.Config{VirtualTextures: true, ShadowSize: 64, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// The shared shader name is already reserved by another plugin.
	if err := virtualtexture.Register(r); err != nil {
		t.Fatal(err)
	}
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{rev: 1}, mat: assets.DefaultMaterial(), tex: assets.Texture{Name: "art", Format: assets.TexRGBA8SRGB, Width: 1024, Height: 1024, Mips: [][]byte{make([]byte, 1024*1024*4)}}}
	texture := assets.GUID{15: 3}
	reg.mat.Textures[assets.SlotBaseColor].Texture = texture
	p := New(Config{})
	p.reg, p.log, p.r = reg, slog.New(slog.DiscardHandler), r
	defer p.Shutdown(nil)
	p.refresh()
	guid := uuid.UUID{15: 2}
	id := p.materialFor(guid)
	mat := p.materials[guid]
	if id == 0 || mat.tex.BaseColor == 0 || mat.pages != nil || mat.fallback != 1 {
		t.Fatal("ordinary fallback failed")
	}
	if p.refresh() || mat.id != id {
		t.Fatal("stable fallback was rebuilt")
	}
}

func TestRepeatedUV(t *testing.T) {
	m := gridAsset(1)
	b := uvBlocks(m, 0)
	b[0].uv = uvBounds{mgl32.Vec2{-1.25, 1.5}, mgl32.Vec2{-.75, 1.75}}
	if got := visibleUV(m, b, mgl32.Ident4(), 128); got != image.Rect(0, 64, 128, 97) {
		t.Fatal(got)
	}
}

// The material retains its selector when the virtual binding replaces
// the source image. Uploading an ordinary copy would defeat paging.
func TestVirtualBaseColorUsesUV1(t *testing.T) {
	dev := null.New(null.Config{})
	defer dev.Close()
	r, err := render.New(dev, render.Config{VirtualTextures: true, ShadowSize: 64, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{rev: 1}, mat: assets.DefaultMaterial(), tex: assets.Texture{Name: "art", Format: assets.TexRGBA8SRGB, Width: 1024, Height: 1024, Mips: [][]byte{make([]byte, 1024*1024*4)}}}
	texture := assets.GUID{15: 3}
	reg.mat.Textures[assets.SlotBaseColor] = assets.TextureRef{Texture: texture, TexCoord: 1}
	p := New(Config{})
	p.reg, p.log, p.r = reg, slog.New(slog.DiscardHandler), r
	defer p.Shutdown(nil)
	p.refresh()
	guid := uuid.UUID{15: 2}
	id := p.materialFor(guid)
	mat := p.materials[guid]
	if id == 0 || mat.pages == nil || !mat.pages.uv1 || mat.tex.BaseColor != 0 || mat.tex.UV1 != gfx.TexBaseColor {
		t.Fatalf("UV1 base colour: pages %v, textures %+v", mat.pages != nil, mat.tex)
	}
}

func TestAtlasBudgetRecovery(t *testing.T) {
	dev := null.New(null.Config{})
	defer dev.Close()
	r, err := render.New(dev, render.Config{VirtualTextures: true, ShadowSize: 64, ProbeSize: 16, VRAMBudget: 32 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	p := New(Config{})
	p.r = r
	data := &gfx.TextureData{Width: 1024, Height: 1024, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{make([]byte, 4<<20)}}
	reserve := func(left uint64) gfx.BufferID {
		t.Helper()
		id, err := dev.CreateBuffer(&gfx.BufferDesc{Label: "ray pressure", Size: r.StreamingHeadroom() - left, Usage: gfx.BufferStorage, Tag: gfx.MemInstance})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := reserve(128 << 10)
	if b, err := p.bindColor(assets.GUID{1}, data, 1); b != nil || err != virtualtexture.ErrAtlasBudget {
		t.Fatal(b, err)
	}
	if err = dev.Release(id.Resource()); err != nil {
		t.Fatal(err)
	}
	id = reserve(400 << 10)
	b, err := p.bindColor(assets.GUID{1}, data, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer b.binding.Close()
	st, err := b.cache.Update(image.Rect(0, 0, 1024, 1024), 0, 10)
	if err != nil || st.Resident > 4 || st.Mip != 3 {
		t.Fatal(st, err)
	}
	if err = dev.Release(id.Resource()); err != nil {
		t.Fatal(err)
	}
}
