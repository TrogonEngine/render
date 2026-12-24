package render

import (
	"image"
	"math"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestMaterialTableSource(t *testing.T) {
	src, err := expand("lit.wgsl", mustBuiltin(t, "lit.wgsl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := tableSource(src.text, 77)
	if err != nil {
		t.Fatal(err)
	}
	for what, bad := range map[string]bool{
		"the array has another length":       !strings.Contains(text, "binding_array<texture_2d<f32>, 77>"),
		"a use of the material's group":      strings.Contains(text, " material."),
		"a use of a picture of the group":    tableTexture.MatchString(text),
		"the slot is not passed on":          strings.Count(text, "table_slot") != 3,
		"the group is declared twice":        strings.Contains(text, "var<uniform> material:"),
		"the vertex stage does not set slot": !strings.Contains(text, "material_slot = (raw.probe >> 8u)"),
	} {
		if bad {
			t.Error(what)
		}
	}
	if _, err := tableSource(strings.ReplaceAll(src.text, "@surface_uv", ""), 77); err == nil {
		t.Error("a changed built-in material was accepted")
	}
}

func mustBuiltin(t *testing.T, name string) string {
	t.Helper()
	text, ok := builtinFile(name)
	if !ok {
		t.Fatalf("no %s", name)
	}
	return text
}

// tableScene is a wall of things that differ in their material: numbers,
// pictures, cut-outs, unlit ones, ones that sway and mirrored ones.
func tableScene(t testing.TB, s *stage) (mats []gfx.MaterialID, maps []gfx.TextureID) {
	t.Helper()
	m, err := testscene.Upload(s.r)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		maps = append(maps, tableTile(t, s.r, i))
	}
	for i := range 96 {
		f := float32(i)
		d := &gfx.MaterialDesc{Label: "wall", Params: gfx.MaterialParams{
			BaseColor: mgl32.Vec4{.3 + .7*frac(f*.37), .3 + .7*frac(f*.61), .3 + .7*frac(f*.83), 1}, Roughness: .15 + .8*frac(f*.21), Metallic: float32(i % 3 / 2)}}
		if i%4 != 0 {
			d.Textures.BaseColor = maps[i%len(maps)]
		}
		switch i % 8 {
		case 1:
			d.Textures.Normal = maps[(i+7)%len(maps)]
		case 3:
			d.Alpha, d.Params.AlphaCutoff = gfx.AlphaMask, .5
		case 5:
			d.Features = []string{"UNLIT"}
		case 6:
			d.Wind = gfx.WindBend{Sway: .05, Bend: .1}
		case 7:
			d.Params.Emissive, d.Textures.Emissive = mgl32.Vec3{.4, .3, .2}, maps[(i+3)%len(maps)]
		}
		id, err := s.r.CreateMaterial(d)
		if err != nil {
			t.Fatal(err)
		}
		mats = append(mats, id)
	}
	for i := range 192 {
		x, y := float32(i%16)-7.5, float32(i/16)-5.5
		mesh, size := m.Cube, float32(.36)
		if i%5 == 0 {
			mesh = m.Sphere
		}
		tr := mgl32.Translate3D(x, y, -14+.8*float32(math.Sin(float64(i)))).Mul4(mgl32.HomogRotate3DY(float32(i))).Mul4(mgl32.Scale3D(size, size, size))
		if i%11 == 0 {
			tr = tr.Mul4(mgl32.Scale3D(-1, 1, 1))
		}
		s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: mesh, Material: mats[(i*7)%len(mats)], Transform: tr, Color: mgl32.Vec4{1, 1, 1, 1}})
	}
	s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: m.Cube, Transform: mgl32.Translate3D(0, 0, -16).Mul4(mgl32.Scale3D(9, 7, .1)), Color: mgl32.Vec4{.6, .6, .6, 1}})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.4, -.5, -.8}, Color: mgl32.Vec3{3, 2.8, 2.5}, Shadows: true, Ambient: .2}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.1, .2, .4}, Horizon: mgl32.Vec3{.6, .6, .6}, Ground: mgl32.Vec3{.1, .1, .1}}
	s.p.Environment.Wind.Velocity = mgl32.Vec2{2, 1}
	return mats, maps
}

func frac(x float32) float32 { return x - float32(math.Floor(float64(x))) }

func tableTile(t testing.TB, r *Renderer, i int) gfx.TextureID {
	t.Helper()
	const n = 8
	pix := make([]byte, n*n*4)
	for k := range n * n {
		on := (k%n/2+k/n/2+i)%2 == 0
		c := [4]byte{byte(40 + i*5), byte(230 - i*4), byte(90 + i*17), 255}
		if on {
			c = [4]byte{235, 230, byte(200 + i), 20}
		}
		copy(pix[k*4:], c[:])
	}
	id, err := r.UploadTexture(&gfx.TextureData{Label: "tile", Width: n, Height: n, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pix}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// drawTable draws until the table's pipelines are there, where the device
// has the table at all.
func drawTable(s *stage) *image.NRGBA {
	s.t.Helper()
	img := s.draw()
	if !s.r.MaterialTable().On {
		return img
	}
	for range 4 {
		waitSettled(s.t, s.r.Pipelines())
		img = s.draw()
	}
	return img
}

// The picture is the same to the last bit with and without the table, while
// materials and pictures come and go.
func TestMaterialTablePicture(t *testing.T) {
	const w, h = 320, 240
	plain, table := newStage(t, w, h, Config{}), newStage(t, w, h, Config{MaterialTextures: 256})
	pm, pt := tableScene(t, plain)
	tm, tt := tableScene(t, table)
	same := func(what string) {
		t.Helper()
		a, b := plain.draw(), drawTable(table)
		worst, count := 0, 0
		for i := range a.Pix {
			if d := max(int(a.Pix[i]), int(b.Pix[i])) - min(int(a.Pix[i]), int(b.Pix[i])); d > 0 {
				worst, count = max(worst, d), count+1
			}
		}
		if count > 0 {
			t.Errorf("%s: %d values differ, by up to %d", what, count, worst)
		}
	}
	same("at first")
	s := table.r.MaterialTable()
	if !table.r.Caps().Features.Has(gfx.FeatureBindlessTextures) {
		if s.On {
			t.Error("a table without the feature")
		}
		t.Log("the device has no bindless textures: only the ordinary draws were compared")
		return
	}
	if !s.On || s.Materials != len(tm)+1 || s.Draws == 0 || s.Joined < 60 {
		t.Fatalf("the table draws %+v", s)
	}
	draws := func(s *stage) (n int) {
		samples, err := s.r.ProfileFrame(s.p)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range samples {
			n += x.Draws
		}
		return n
	}
	a, b := draws(table), draws(plain)
	t.Logf("%+v, %d draws in the frame against %d", s, a, b)
	if a > b/2 {
		t.Errorf("%d draws with the table, %d without", a, b)
	}

	// New materials draw at once, by themselves, and join the table later.
	change := func(s *stage, mats []gfx.MaterialID, maps []gfx.TextureID) {
		for i := range s.p.Instances {
			if s.p.Instances[i].Material == mats[1] || s.p.Instances[i].Material == mats[41] {
				s.p.Instances[i].Material = mats[2]
			}
		}
		if err := s.r.DestroyMaterial(mats[1]); err != nil {
			t.Fatal(err)
		}
		if err := s.r.DestroyMaterial(mats[41]); err != nil {
			t.Fatal(err)
		}
		fresh := tableTile(t, s.r, 50)
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "new", Textures: gfx.MaterialTextures{BaseColor: fresh}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .4}})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(s.p.Instances); i += 9 {
			s.p.Instances[i].Material = id
		}
	}
	change(plain, pm, pt)
	change(table, tm, tt)
	same("after a change of materials")

	// A picture that goes takes its materials with it, and the group.
	destroy := func(s *stage, mats []gfx.MaterialID, maps []gfx.TextureID) {
		gone := map[gfx.MaterialID]bool{}
		for i := range mats {
			if i%len(maps) == 9 || (i+7)%len(maps) == 9 || (i+3)%len(maps) == 9 {
				gone[mats[i]] = true
			}
		}
		for i := range s.p.Instances {
			if gone[s.p.Instances[i].Material] {
				s.p.Instances[i].Material = 0
			}
		}
		for id := range gone {
			if id != mats[1] && id != mats[41] {
				if err := s.r.DestroyMaterial(id); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.r.DestroyTexture(maps[9]); err != nil {
			t.Fatal(err)
		}
	}
	builds := table.r.MaterialTable().Builds
	destroy(plain, pm, pt)
	destroy(table, tm, tt)
	same("after a picture went")
	if s := table.r.MaterialTable(); s.Builds <= builds || s.Draws == 0 {
		t.Errorf("after a picture went the table draws %+v", s)
	}
	// A reload of the built-in material is drawn as it is.
	if err := table.r.ReloadShader(LitShader, mustBuiltin(t, "lit.wgsl")); err != nil {
		t.Fatal(err)
	}
	same("after a reload")
	if s := table.r.MaterialTable(); s.Draws != 0 {
		t.Error("the table still draws the old program after a reload")
	}
}

func TestMaterialTableLimits(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{MaterialTextures: 64})
	if r.MaterialTable().On {
		t.Error("the table is on without bindless textures")
	}
	if n := r.table.slot(r, 0); n != 0 {
		t.Errorf("slot %d without a table", n)
	}
	closeAll(t, r, dev)
	null := null.New(null.Config{})
	defer null.Close()
	for _, n := range []int{-1, MaxMaterialTextures + 1} {
		if r, err := New(null, Config{MaterialTextures: n, Logger: quietLogger()}); err == nil {
			_ = r.Close()
			t.Errorf("a table of %d pictures was accepted", n)
		}
	}
}

// tableRenderer has a table on a device that draws nothing, and shows one cube.
func tableRenderer(t *testing.T, textures int) (*Renderer, *gfx.FramePacket) {
	t.Helper()
	r, _ := newRenderer(t, null.Config{Features: gfx.FeatureBindlessTextures}, Config{MaterialTextures: textures})
	if !r.MaterialTable().On {
		t.Fatal("no table")
	}
	m, err := testscene.Upload(r)
	if err != nil {
		t.Fatal(err)
	}
	return r, &gfx.FramePacket{Views: []gfx.View{{View: mgl32.Ident4(), Proj: mgl32.Perspective(1, 1, .1, 100), Width: 64, Height: 64}},
		Instances: []gfx.Instance{{Mesh: m.Cube, Transform: mgl32.Translate3D(0, 0, -5), Color: mgl32.Vec4{1, 1, 1, 1}}}}
}

func tableMaterial(t *testing.T, r *Renderer, picture gfx.TextureID) gfx.MaterialID {
	t.Helper()
	id, err := r.CreateMaterial(&gfx.MaterialDesc{Textures: gfx.MaterialTextures{BaseColor: picture}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .5}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A picture that comes back takes another place than the one it had. Its old
// place may not name it any more once it is destroyed.
func TestMaterialTableReturningPicture(t *testing.T) {
	r, p := tableRenderer(t, 64)
	x, y := tableTile(t, r, 0), tableTile(t, r, 1)
	a, b := tableMaterial(t, r, x), tableMaterial(t, r, y)
	for _, id := range []gfx.MaterialID{a, b} {
		if err := r.DestroyMaterial(id); err != nil {
			t.Fatal(err)
		}
	}
	c := tableMaterial(t, r, x)
	if err := r.DestroyMaterial(c); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyTexture(x); err != nil {
		t.Fatal(err)
	}
	for range tableLateFrames + 1 {
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
}

// A picture may be destroyed before the materials that use it. The table then
// gives its place back as it does the other way round.
func TestMaterialTablePictureFirst(t *testing.T) {
	r, _ := tableRenderer(t, 64)
	keep := tableMaterial(t, r, tableTile(t, r, 0))
	before := r.MaterialTable()
	white := r.table.places[r.shared.white]
	for i := range 5 {
		x := tableTile(t, r, i+1)
		m := tableMaterial(t, r, x)
		if err := r.DestroyTexture(x); err != nil {
			t.Fatal(err)
		}
		if err := r.DestroyMaterial(m); err != nil {
			t.Fatal(err)
		}
	}
	if now := r.MaterialTable(); now != before {
		t.Errorf("the table went from %+v to %+v", before, now)
	}
	if place, ok := r.table.places[r.shared.white]; !ok || place != white {
		t.Errorf("white is at place %d, %t, and was at %d", place, ok, white)
	}
	if err := r.DestroyMaterial(keep); err != nil {
		t.Fatal(err)
	}
}

// The place of a destroyed picture stays taken while a material reads it, so
// the array may not grow past its end meanwhile.
func TestMaterialTableFullOfDestroyed(t *testing.T) {
	r, _ := tableRenderer(t, 64)
	r, p := tableRenderer(t, r.MaterialTable().Textures+1)
	x := tableTile(t, r, 0)
	first := tableMaterial(t, r, x)
	if err := r.DestroyTexture(x); err != nil {
		t.Fatal(err)
	}
	late := tableMaterial(t, r, tableTile(t, r, 1))
	for range tableLateFrames + 1 {
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	if a, _ := r.material(first); a.table == 0 {
		t.Error("the first material has no place")
	}
	if b, _ := r.material(late); b.table != 0 {
		t.Error("the array has no place for the second picture, and the table took it")
	}
}
