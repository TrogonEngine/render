package scenerender

import (
	"bytes"
	"image"
	"log/slog"
	"os"
	"testing"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene/testdevice"
)

type materialAssets struct {
	roomAssets
	maps    [3]assets.Texture
	waiting bool
}

func (a *materialAssets) Texture(h assets.Handle) (*assets.Texture, bool) {
	return &a.maps[int(h)-3], true
}
func (a *materialAssets) Status(h assets.Handle) assets.Status {
	if h == 4 && a.waiting {
		return assets.Status{State: assets.StatePending}
	}
	return a.roomAssets.Status(h)
}
func texturedGrid(t *testing.T, r *render.Renderer) (*Plugin, *materialAssets) {
	reg := &materialAssets{roomAssets: roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{rev: 1, mesh: gridAsset(32)}, mat: assets.DefaultMaterial()}}
	for i, slot := range []assets.TextureSlot{assets.SlotBaseColor, assets.SlotNormal, assets.SlotMetallicRoughness} {
		reg.mat.Textures[slot] = assets.TextureRef{Texture: assets.GUID{15: byte(3 + i)}}
		pixel := [][]byte{{255, 64, 32, 255}, {128, 128, 255, 255}, {0, 204, 0, 255}}[i]
		reg.maps[i] = assets.Texture{Width: 1024, Height: 1024, Format: assets.TexRGBA8, Mips: [][]byte{bytes.Repeat(pixel, 1024*1024)}}
	}
	reg.maps[0].Format = assets.TexRGBA8SRGB
	p := New(Config{})
	p.reg, p.r, p.log, p.publishing = reg, r, slog.New(slog.DiscardHandler), 1
	return p, reg
}
func TestVirtualMapsAwaitAllSources(t *testing.T) {
	dev := null.New(null.Config{})
	defer dev.Close()
	r, err := render.New(dev, render.Config{ShadowSize: 64, ProbeSize: 16, VirtualTextures: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	p, reg := texturedGrid(t, r)
	defer p.Shutdown(nil)
	reg.waiting = true
	p.refresh()
	id := uuid.UUID{15: 2}
	p.materialFor(id)
	for _, e := range p.textures {
		if e.id != 0 || !e.pagesOnly {
			t.Fatal("temporary full map upload")
		}
	}
	reg.waiting = false
	p.refresh()
	p.sweep(1)
	pages := p.materials[id].pages
	if pages == nil || pages.detail.rev != ([2]uint32{1, 1}) || len(p.textures) != 3 {
		t.Fatal("lost packed detail")
	}
	for _, e := range p.textures {
		if e.id != 0 {
			t.Fatal("full-size side map")
		}
	}
}
func TestVulkanVirtualMapFeedback(t *testing.T) { checkVirtualMapFeedback(t, gfx.BackendVulkan) }
func TestDX12VirtualMapFeedback(t *testing.T)   { checkVirtualMapFeedback(t, gfx.BackendDX12) }
func TestMetalVirtualMapFeedback(t *testing.T)  { checkVirtualMapFeedback(t, gfx.BackendMetal) }

func checkVirtualMapFeedback(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	dev, err := testdevice.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	caps := dev.Caps()
	t.Log(caps.String())
	r, err := render.New(dev, render.Config{ShadowSize: 64, ProbeSize: 16, VirtualTextures: true, DisableRayTracing: true, AntiAliasing: render.AAOff})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p, reg := texturedGrid(t, r)
	defer p.Shutdown(nil)
	_, _, scene := morphScene(t, reg.mesh)
	obj := gfx.DefaultMeshInstance()
	obj.Mesh[15], obj.Material[15] = 1, 2
	scene.at(mgl32.Vec3{0, 0, -3}, gfx.MeshInstanceComponentID, &obj)
	out := &gfx.FramePacket{}
	for i := range 48 {
		out.Reset()
		out.Views = []gfx.View{{View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1), Width: 64, Height: 64}}
		out.Frame, out.Revision = uint64(i+1), 1
		p.draw(nil, r, scene, out)
		// Extraction creates the paged material. Feedback needs a complete
		// depth pass, so keep driver compilation outside its frame budget.
		if i == 0 {
			if err := r.PrewarmMaterials(); err != nil {
				t.Fatal(err)
			}
		}
		out.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{1, 1, 1}}
		if err = r.PrewarmFrame(out); err != nil {
			t.Fatal(err)
		}
		pages := p.materials[obj.Material].pages
		if pages == nil || len(pages.queries) != 1 {
			t.Fatal("missing query")
		}
		for _, q := range pages.queries {
			if q.feedback == nil {
				t.Fatal("missing depth feedback")
			}
			if q.ready && p.pending == 0 {
				visible := false
				for _, px := range q.pixels {
					visible = visible || px > 0
				}
				buf := make([]byte, 64*64*4)
				if err = r.ReadView(0, buf); err != nil {
					t.Fatal(err)
				}
				c := buf[4*(32*64+32):][:4]
				if !visible || c[0] < 100 || c[0] <= c[1] {
					t.Fatal("missing paged surface", visible, c)
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("virtual map feedback did not settle", p.pending, r.Settled(out.Revision))
}

// Neither the signed morph nor the joint alone can bring this surface
// inside the right edge. Together they expose only the first UV column.
func TestAnimatedMapFeedback(t *testing.T) {
	dev := animationDevice(t)
	defer dev.Close()
	r, err := render.New(dev, render.Config{ShadowSize: 64, ProbeSize: 16, VirtualTextures: true, DisableRayTracing: true, AntiAliasing: render.AAOff})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p, reg := texturedGrid(t, r)
	defer p.Shutdown(nil)
	deltas := make([][3]float32, reg.mesh.VertexCount)
	skin := make([]gfx.Influence, len(deltas))
	for i := range deltas {
		deltas[i][0] = .25
		skin[i].Weights[0] = 1
	}
	target, err := assets.NewMorphTarget("slide", -.5, deltas, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reg.mesh.Morphs = []assets.MorphTarget{target}
	pose := []mgl32.Mat4{mgl32.Ident4()}
	p.cfg.Skin = func(uuid.UUID) []gfx.Influence { return skin }
	p.cfg.Pose = func(uuid.UUID) []mgl32.Mat4 { return pose }
	_, _, scene := morphScene(t, reg.mesh)
	obj := gfx.DefaultMeshInstance()
	obj.Mesh[15], obj.Material[15] = 1, 2
	scene.at(mgl32.Vec3{2.8, 0, -3}, gfx.MeshInstanceComponentID, &obj)
	gpu := dev.Caps().Backend != gfx.BackendNull
	out := &gfx.FramePacket{}
	for i := range 48 {
		if i == 6 {
			pose[0][12] = -.125
		}
		out.Reset()
		out.Views = []gfx.View{{View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1), Width: 64, Height: 64}}
		out.Frame, out.Revision = uint64(i+1), 1
		p.draw(nil, r, scene, out)
		if i == 0 {
			if err := r.PrewarmMaterials(); err != nil {
				t.Fatal(err)
			}
		}
		out.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{1, 1, 1}}
		renderAnimationFrame(t, r, out)
		pages := p.materials[obj.Material].pages
		if pages == nil || gpu && len(pages.queries) != 1 {
			t.Fatal("animated surface bypassed virtual texture feedback")
		}
		if i == 5 {
			st, err := pages.cache.Update(image.Rect(0, 0, 128, 1024), 0, 0)
			if err != nil || st.Resident != 1 {
				t.Fatal("offscreen animation loaded detail", st, err)
			}
		}
		if i < 10 || p.pending != 0 {
			continue
		}
		for _, q := range pages.queries {
			if q.feedback == nil || !q.ready {
				t.Fatal("animated depth query unavailable")
			}
		}
		// A zero read budget lets us check residency without filling a miss.
		st, err := pages.cache.Update(image.Rect(0, 0, 128, 1024), 0, 0)
		if err != nil || st.Mip != 0 || st.Pending != 0 || st.Resident != 9 {
			t.Fatal("expected eight full-resolution tiles and the root", st, err)
		}
		if gpu {
			buf := make([]byte, 64*64*4)
			if err := r.ReadView(0, buf); err != nil {
				t.Fatal(err)
			}
			c := buf[4*(32*64+63):][:4]
			if c[0] < 100 || c[0] <= c[1] {
				t.Fatal("animated surface missing at viewport edge", c)
			}
			t.Log("visible edge pixel", c)
		}
		return
	}
	t.Fatal("animated map feedback never settled", p.pending)
}
