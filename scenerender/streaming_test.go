package scenerender

import (
	"encoding/binary"
	"image"
	"log/slog"
	"math"
	"os"
	"testing"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene/testdevice"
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

// Existing coverage checks compare the outer bounds of the requested regions.
func visibleUV(m *assets.Mesh, blocks []uvBlock, clip mgl32.Mat4, extent int) image.Rectangle {
	return visibleBlocks(m, blocks, clip, extent, nil)
}

func visibleBlocks(m *assets.Mesh, blocks []uvBlock, clip mgl32.Mat4, extent int, pixels []float32) image.Rectangle {
	s := streamedColor{extent: extent}
	s.visible(m, blocks, clipPlanes(clip), pixels)
	var outer image.Rectangle
	for _, r := range s.regions {
		outer = outer.Union(r)
	}
	return outer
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

func TestFeedbackRejectsHiddenUVBlocks(t *testing.T) {
	m := gridAsset(64)
	b := uvBlocks(m, 0)
	pixels := make([]float32, len(b))
	if got := visibleBlocks(m, b, mgl32.Ident4(), 1024, pixels); !got.Empty() {
		t.Fatal("occluded blocks requested", got)
	}
	pixels[0] = 10
	if got, want := visibleBlocks(m, b, mgl32.Ident4(), 1024, pixels), visibleUV(m, b[:1], mgl32.Ident4(), 1024); got.Empty() || got != want || got == image.Rect(0, 0, 1024, 1024) {
		t.Fatal("visible feedback", got, want)
	}
}

func animationDevice(t *testing.T) gfx.Device {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	switch backend {
	case gfx.BackendVulkan, gfx.BackendDX12, gfx.BackendMetal:
		dev, err := testdevice.Open()
		if err != nil {
			t.Fatal(err)
		}
		caps := dev.Caps()
		t.Log(caps.String())
		return dev
	default:
		return null.New(null.Config{})
	}
}

// Skinned pipelines compile on demand. Start the feedback frame count
// only once the driver has produced a complete depth buffer.
func renderAnimationFrame(t *testing.T, r *render.Renderer, out *gfx.FramePacket) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if err := r.PrewarmFrame(out); err != nil {
			t.Fatal(err)
		}
		state := r.Settled(out.Revision)
		if !state.Incomplete {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("incomplete animation frame", state)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAnimatedSubmeshStreaming(t *testing.T) {
	d := animationDevice(t)
	defer d.Close()
	r, err := render.New(d, render.Config{ShadowSize: 64, ProbeSize: 16, DisableRayTracing: true, AntiAliasing: render.AAOff})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = r.SetGraphicsFeatures(false, true, false); err != nil {
		t.Fatal(err)
	}
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	m := gridAsset(80)
	half := uint32(len(m.Indices) / 8)
	m.Materials = []assets.GUID{{15: 2}}
	m.Submeshes = []assets.Submesh{{IndexCount: half}, {FirstIndex: half, IndexCount: half}}
	deltas := make([][3]float32, m.VertexCount)
	deltas[0][0], deltas[len(deltas)-1][1] = .25, .125
	target, err := assets.NewMorphTarget("turn", .5, deltas, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Morphs = []assets.MorphTarget{target}
	skin := make([]gfx.Influence, m.VertexCount)
	for i := range skin {
		skin[i].Weights[0] = 1
	}
	_, _, s := morphScene(t, m)
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{mesh: m, rev: 1}, mat: assets.DefaultMaterial()}
	mi := gfx.DefaultMeshInstance()
	mi.Mesh[15], mi.Material[15] = 1, 2
	s.at(mgl32.Vec3{0, 0, -4}, gfx.MeshInstanceComponentID, &mi)
	pose := []mgl32.Mat4{mgl32.Ident4()}
	const budget = 32768
	p := New(Config{GeometryUploadBytes: budget, Skin: func(uuid.UUID) []gfx.Influence { return skin }, Pose: func(uuid.UUID) []mgl32.Mat4 { return pose }})
	p.reg, p.r, p.log = reg, r, slog.New(slog.DiscardHandler)
	defer p.Shutdown(nil)
	out := &gfx.FramePacket{}
	var frame uint64
	step := func(distance, shift float32) GeometryStats {
		t.Helper()
		out.Reset()
		frame++
		out.Frame, out.Revision = frame, 1
		out.Views = []gfx.View{{Width: 64, Height: 64, View: mgl32.Translate3D(0, 0, -distance), Proj: gfx.PerspectiveReverseZ(1, 1, .1)}}
		p.publishing++
		pose[0][12] = shift
		p.draw(nil, r, s, out)
		st := p.GeometryStats()
		if st.Resident < 2 || st.UploadedBytes > budget || len(out.Instances) < 2 || len(out.Joints) != 1 || out.Joints[0] != pose[0] {
			t.Fatal("missing streamed pose or exceeded budget", frame, st, len(out.Instances), len(out.Joints))
		}
		seen := map[uint64]bool{}
		for _, in := range out.Instances {
			if in.Material == 0 || in.Mesh == 0 || in.Palette == 0 || in.Morphs.Count != 1 || in.Submesh != 0 || in.MotionID == 0 || seen[in.MotionID] {
				t.Fatal("lost submesh attributes", in)
			}
			seen[in.MotionID] = true
		}
		if frame == 1 {
			if err := r.PrewarmMaterials(); err != nil {
				t.Fatal(err)
			}
		}
		renderAnimationFrame(t, r, out)
		return st
	}
	// Keep skin and morph animation active through both changes in distance.
	// A distant mesh should need only the pinned root of each submesh.
	for i := range 12 {
		st := step(2000, float32(i)*.01)
		if st.Resident != 2 || st.UploadedBytes != 0 || st.Pending != 0 || len(out.Instances) != 2 {
			t.Fatal("distant animation requested detail", i, st, len(out.Instances))
		}
	}
	total := 0
	for i := range 160 {
		st := step(0, float32(min(i, 8))*.01)
		total += st.UploadedBytes
		if total > 0 && p.pending == 0 {
			if total <= budget || st.Denied != 0 || len(out.Instances) <= 2 {
				t.Fatal("failed to refine", st)
			}
			t.Logf("near animation uploaded %d bytes across %d frames, drawing %d pages", total, i+1, len(out.Instances))
			for range 24 {
				if st = step(2000, -.125); p.pending == 0 && len(out.Instances) == 2 {
					return
				}
			}
			t.Fatal("distant animation did not return to its roots", st, len(out.Instances))
		}
	}
	t.Fatal("animated stream never settled", total, p.pending, len(out.Instances))
}

func TestSparseUVRequests(t *testing.T) {
	m := gridAsset(1)
	b := uvBlocks(m, 0)
	b[0].uv = uvBounds{mgl32.Vec2{-.03125, .96875}, mgl32.Vec2{.03125, 1.03125}}
	s := streamedColor{extent: 1024}
	s.visible(m, b, clipPlanes(mgl32.Ident4()), nil)
	if len(s.regions) != 4 {
		t.Fatal("expected four wrapped corners", s.regions)
	}
	var pages []virtualtexture.Page
	cache, err := virtualtexture.New(virtualtexture.Config{Tile: 128, Pages: 8, Side: 3, Read: func(p virtualtexture.Page, _ *image.NRGBA) error {
		pages = append(pages, p)
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	pages = pages[:0]
	// A second view includes the same corners. The middle stays hidden.
	b = append(b, b[0])
	b[1].uv = uvBounds{mgl32.Vec2{.25, .25}, mgl32.Vec2{.75, .75}}
	s.visible(m, b, clipPlanes(mgl32.Ident4()), []float32{1, 0})
	st, err := cache.UpdateRegions(s.regions, 0, 4)
	if err != nil || st.Mip != 0 || st.Loaded != 4 || st.Pending != 0 {
		t.Fatal(st, err, pages)
	}
	for i, p := range pages {
		if p.X != 7*(i%2) || p.Y != 7*(i/2) {
			t.Fatal("gap requested", pages)
		}
	}
}

func TestAnimationBoundsForUVs(t *testing.T) {
	d := null.New(null.Config{})
	defer d.Close()
	r, err := render.New(d, render.Config{ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	p := New(Config{})
	p.reg, p.r = &meshes{mesh: gridAsset(1), rev: 1}, r
	p.packet = &gfx.FramePacket{Views: []gfx.View{{View: mgl32.Ident4(), Proj: mgl32.Ident4()}}}
	me := meshEntry{rev: 1, mats: make([]uuid.UUID, 1)}
	request := func(in gfx.Instance) image.Rectangle {
		s := streamedColor{extent: 1024}
		in.Transform = mgl32.Translate3D(2.125, 0, 0).Mul4(mgl32.Scale3D(1, 2, 1))
		p.queueColor(&me, in, &s, p.motionFor(&me.motion, in.Palette, in.Morphs))
		var bounds image.Rectangle
		for _, r := range s.regions {
			bounds = bounds.Union(r)
		}
		return bounds
	}
	if got := request(gfx.Instance{}); !got.Empty() {
		t.Fatal("rest pose outside frustum", got)
	}
	for _, in := range []gfx.Instance{{Palette: 1}, {Morphs: gfx.MorphRange{Count: 1}}} {
		p.cfg.MotionRadius = 0
		if got := request(in); got != image.Rect(0, 0, 1024, 1024) {
			t.Fatal("unbounded", got)
		}
		p.cfg.MotionRadius = .125
		if got := request(in); got != image.Rect(0, 192, 65, 833) {
			t.Fatal("scaled animation", got)
		}
	}
}
