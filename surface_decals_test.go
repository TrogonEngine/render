package render

import (
	"bytes"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Compare with the result of editing the receiver's own material. A
// shaded overlay would replace the receiver's green albedo and emission.
func TestSurfaceDecals(t *testing.T) {
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff})
	white := mgl32.Vec4{1, 1, 1, 1}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.28, -1, .1}, Color: mgl32.Vec3{1, 1, 1}}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 10, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.45, 1, .1)
	makeMat := func(p gfx.MaterialParams) gfx.MaterialID {
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: p})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	original := gfx.MaterialParams{BaseColor: mgl32.Vec4{.05, .65, .2, 1}, Metallic: .25, Roughness: .9, Emissive: mgl32.Vec3{0, .02, .02}}
	paint := gfx.MaterialParams{BaseColor: mgl32.Vec4{.8, 0, 0, 1}, Roughness: .1, Metallic: .95, Emissive: mgl32.Vec3{.15, 0, 0}}
	receiver, coat := makeMat(original), makeMat(paint)
	box := s.mesh(solid())
	floor := gfx.Instance{Mesh: box, Material: receiver, Color: white, Transform: mgl32.Translate3D(-2, -1, -2).Mul4(mgl32.Scale3D(4, 1, 4))}
	s.p.Instances = []gfx.Instance{floor}
	d := gfx.Decal{Transform: mgl32.HomogRotate3DX(-math.Pi / 2).Mul4(mgl32.Scale3D(5, 5, .2)), Color: white, Material: coat}
	d.Color[3] = .5
	before := s.draw()
	if err := s.r.SetSurfaceDecals(func(d gfx.Decal) bool { return d.Order >= 0 }); err != nil {
		t.Fatal(err)
	}
	for _, c := range []DecalChannels{DecalRoughness, DecalMetallic, DecalBaseColor, DecalEmissive, DecalMetallic | DecalRoughness} {
		if err := s.r.SetDecalChannels(func(gfx.Decal) DecalChannels { return c }); err != nil {
			t.Fatal(err)
		}
		s.p.Decals = []gfx.Decal{d}
		s.p.Instances[0].Material = receiver
		got := s.draw()
		if s.r.stats.Decals.Drawn != 1 || s.r.decals.buf != 0 {
			t.Fatal("projection drawn twice")
		}
		want := original
		if c&DecalRoughness != 0 {
			want.Roughness = (want.Roughness + paint.Roughness) * .5
		}
		if c&DecalMetallic != 0 {
			want.Metallic = (want.Metallic + paint.Metallic) * .5
		}
		if c&DecalBaseColor != 0 {
			want.BaseColor = want.BaseColor.Add(paint.BaseColor).Mul(.5)
		}
		if c&DecalEmissive != 0 {
			want.Emissive = want.Emissive.Add(paint.Emissive).Mul(.5)
		}
		s.p.Instances[0].Material = makeMat(want)
		s.p.Decals = nil
		ref := s.draw()
		if bytes.Equal(ref.Pix, before.Pix) {
			t.Fatalf("ineffective fixture for %d", c)
		}
		for i, v := range got.Pix {
			if delta := int(v) - int(ref.Pix[i]); delta > 1 || delta < -1 {
				t.Fatalf("channels %d pixel byte %d got %d want %d", c, i, v, ref.Pix[i])
			}
		}
	}
	// A normal-only decal with no base map must sample the two halves
	// of its own texture independently. Mirroring the light changes the
	// bright side while leaving emission and base color intact.
	tex, err := s.r.UploadTexture(&gfx.TextureData{Width: 2, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{24, 128, 202, 255, 232, 128, 202, 255}}})
	if err != nil {
		t.Fatal(err)
	}
	normal, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: paint, Textures: gfx.MaterialTextures{Normal: tex}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.r.SetDecalChannels(func(gfx.Decal) DecalChannels { return DecalNormal }); err != nil {
		t.Fatal(err)
	}
	normalDecal := d
	normalDecal.Material = normal
	normalDecal.Color[3] = 1
	s.p.Decals = []gfx.Decal{normalDecal}
	s.p.Instances[0] = floor
	s.p.Sun.Direction = mgl32.Vec3{1, -1, 0}
	leftLit := s.draw()
	s.p.Sun.Direction[0] = -1
	rightLit := s.draw()
	if leftLit.NRGBAAt(8, 24).G <= leftLit.NRGBAAt(40, 24).G || rightLit.NRGBAAt(8, 24).G >= rightLit.NRGBAAt(40, 24).G {
		t.Fatalf("projected normals not lit independently: %v %v %v %v", leftLit.NRGBAAt(8, 24), leftLit.NRGBAAt(40, 24), rightLit.NRGBAAt(8, 24), rightLit.NRGBAAt(40, 24))
	}
	if err := s.r.DestroyMaterial(normal); err != nil || len(s.r.decals.surface.groups) != 0 {
		t.Fatal("stale projection", err)
	}
	if err := s.r.DestroyTexture(tex); err != nil {
		t.Fatal(err)
	}
	s.p.Sun.Direction = mgl32.Vec3{.28, -1, .1}
	// Two instances in one batch, only the first gets the restricted layer.
	floor.Transform = mgl32.Translate3D(-2, -1, -2).Mul4(mgl32.Scale3D(2, 1, 4))
	right := floor
	right.Transform[12] = 0
	right.MotionID = 1
	s.p.Instances = []gfx.Instance{floor, right}
	if err := s.r.SetDecalFilter(DecalFilter{Receiver: func(_ int, i gfx.Instance) bool { return i.MotionID == 0 }, Projector: func(d gfx.Decal) bool { return d.Order == 1 }}); err != nil {
		t.Fatal(err)
	}
	if err := s.r.SetDecalChannels(func(d gfx.Decal) DecalChannels {
		if d.Order == 1 {
			return DecalBaseColor
		}
		return DecalRoughness
	}); err != nil {
		t.Fatal(err)
	}
	s.p.Decals = []gfx.Decal{d}
	first := s.draw()
	top := d
	top.Order = 1
	s.p.Decals = []gfx.Decal{top, d}
	mixed := s.draw()
	if first.NRGBAAt(36, 24) != mixed.NRGBAAt(36, 24) || first.NRGBAAt(12, 24) == mixed.NRGBAAt(12, 24) {
		t.Fatal("receiver selection lost")
	}
	s.p.Decals[0].Material = receiver
	if err := s.r.Render(s.p); err != nil {
		t.Fatal("mixed source materials", err)
	}
	s.p.Decals = make([]gfx.Decal, MaxSurfaceDecals+1)
	for i := range s.p.Decals {
		s.p.Decals[i] = d
	}
	if err := s.r.Render(s.p); err == nil {
		t.Fatal("overflow accepted")
	}
	if err := s.r.SetSurfaceDecals(nil); err != nil || len(s.r.decals.surface.groups) != 0 || s.r.decals.surface.buffer != 0 {
		t.Fatal("reset", err)
	}
}

func TestSurfaceDecalLimitsAndRecovery(t *testing.T) {
	s := newStage(t, 32, 32, Config{AntiAliasing: AAOff})
	all := func(gfx.Decal) bool { return true }
	if err := s.r.SetSurfaceDecals(all); err != nil {
		t.Fatal(err)
	}
	coat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .4}})
	if err != nil {
		t.Fatal(err)
	}
	d := gfx.Decal{Transform: mgl32.Ident4(), Color: mgl32.Vec4{1, 1, 1, 1}, Material: coat}
	for range MaxSurfaceDecals + 1 {
		s.p.Decals = append(s.p.Decals, d)
	}
	if err := s.r.prepareDecals(s.p); err == nil {
		t.Fatal("too many projectors accepted")
	}
	s.p.Decals = s.p.Decals[:MaxSurfaceDecals]
	s.p.Decals[0].Material = 0 // the renderer's default material
	if err := s.r.prepareDecals(s.p); err != nil {
		t.Fatal(err)
	}
	s.p.Decals[0].Region = mgl32.Vec4{.5, .5, .6, .5}
	if err := s.r.prepareDecals(s.p); err == nil {
		t.Fatal("out of bounds atlas accepted")
	}
	s.p.Decals[0] = d
	for range 3 {
		if err := s.r.SetSurfaceDecals(all); err != nil {
			t.Fatal(err)
		}
		if err := s.r.prepareDecals(s.p); err != nil || s.r.decals.surface.count != MaxSurfaceDecals || len(s.r.decals.order) != 0 {
			t.Fatal("projectors did not recover", err)
		}
		if err := s.r.SetSurfaceDecals(nil); err != nil {
			t.Fatal(err)
		}
		if err := s.r.prepareDecals(s.p); err != nil || s.r.decals.surface.count != 0 || len(s.r.decals.order) != MaxSurfaceDecals {
			t.Fatal("conventional pass did not resume", err)
		}
	}
}

func TestAnimatedGraphDecals(t *testing.T) {
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff, DisableRayTracing: true})
	white := mgl32.Vec4{1, 1, 1, 1}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	mesh := solid()
	mesh.Skin = make([]gfx.Influence, len(mesh.Vertices)/mesh.Format.Floats())
	for i := range mesh.Skin {
		mesh.Skin[i].Weights[0] = 1
	}
	mesh.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0}, Position: [][3]float32{{.02, 0, 0}}}}
	pal, j := s.p.AddPalette(1)
	j[0] = mgl32.Translate3D(.02, 0, 0)
	d := defaultMaterialDesc()
	d.Surface = &gfx.SurfaceGraph{Detail: .2}
	mat, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(mesh), Material: mat, Color: white, Palette: pal, Morphs: s.p.AddMorphs([]float32{.5}), Transform: mgl32.Translate3D(-2, -1, -2).Mul4(mgl32.Scale3D(4, 1, 4))}}
	if err = s.r.SetSurfaceDecals(func(gfx.Decal) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err = s.r.SetDecalChannels(func(gfx.Decal) DecalChannels { return DecalEmissive }); err != nil {
		t.Fatal(err)
	}
	before := s.draw().NRGBAAt(24, 24)
	paint := s.surface(gfx.MaterialParams{BaseColor: white, Roughness: 1, Emissive: mgl32.Vec3{2, 0, 0}})
	s.p.Decals = []gfx.Decal{{Transform: mgl32.HomogRotate3DX(-math.Pi / 2).Mul4(mgl32.Scale3D(2, 2, .2)), Color: white, Material: paint}}
	after := s.draw().NRGBAAt(24, 24)
	if int(after.R) < int(before.R)+40 || after.G != before.G || len(s.r.decals.surface.groups) != 1 {
		t.Fatal("animated decal", before, after)
	}
}
