package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestAutomaticGISettings(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	defaults := GIConfig{Quality: "medium", Rays: 64, Bounces: 3, ProbeBudget: 32}
	if r.DynamicGI() != defaults || r.autoGI.src.Meshes != nil {
		t.Fatal("unexpected default cost", r.DynamicGI())
	}
	for _, bad := range []GIConfig{{Rays: 7}, {Rays: 4097}, {Bounces: 9}, {ProbeBudget: -1}, {Quality: "wrong"}} {
		if r.SetDynamicGI(bad) == nil || r.DynamicGI() != defaults {
			t.Fatalf("accepted %+v", bad)
		}
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if r.SetDynamicGI(GIConfig{Enabled: true}) == nil {
		t.Fatal("enabled without retained mesh")
	}
	if err := r.DestroyMesh(id); err != nil {
		t.Fatal(err)
	}
	if err := r.SetDynamicGI(GIConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(packet(nil, 0)); err != nil {
		t.Fatal(err)
	}
	if n, active := r.GIProgress(); active || n != 0 {
		t.Fatal("empty null frame reported active", n)
	}
}

func TestAutomaticGIAssets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{RetainGISources: true})
	defer closeAll(t, r, dev)
	m := cube()
	mesh, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	src := &r.autoGI.src
	m.Vertices[0], m.Indices[0] = 9, 1
	if src.Meshes[mesh].Vertices[0] != 0 || src.Meshes[mesh].Indices[0] != 0 {
		t.Fatal("borrowed mutable mesh")
	}
	pixel := []byte{10, 80, 255, 255}
	tex, err := r.UploadTexture(&gfx.TextureData{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pixel}})
	if err != nil {
		t.Fatal(err)
	}
	pixel[0] = 255
	if src.Textures[tex].Mips[0][0] != 10 {
		t.Fatal("borrowed mutable texture")
	}
	d := defaultMaterialDesc()
	d.Alpha = gfx.AlphaBlend
	d.Params.GlassIOR = 1.5
	d.Textures.BaseColor = tex
	mat, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	d.Textures.BaseColor = 0
	if src.Materials[mat].Textures.BaseColor != tex {
		t.Fatal("borrowed material")
	}
	if err := r.SetDynamicGI(GIConfig{Enabled: true, Specular: true}); err != nil {
		t.Fatal(err)
	}
	if r.SetGIAbsorption(mat, mgl32.Vec3{float32(math.NaN())}) == nil {
		t.Fatal("accepted NaN")
	}
	if err := r.SetGIAbsorption(mat, mgl32.Vec3{1, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if src.Absorption[mat][0] != 1 {
		t.Fatal("absorption not registered")
	}
	if err := r.Render(packet([]gfx.MeshID{mesh}, 1)); err != nil {
		t.Fatal(err)
	}
	if _, active := r.GIProgress(); active {
		t.Fatal("unsupported device")
	}
	if err := r.DestroyMaterial(mat); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyTexture(tex); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyMesh(mesh); err != nil {
		t.Fatal(err)
	}
	if len(src.Meshes)+len(src.Materials)+len(src.Textures)+len(src.Absorption) != 0 {
		t.Fatal("retained destroyed assets")
	}
}

func TestAutomaticGIGrid(t *testing.T) {
	p := packet(nil, 0)
	for quality, res := range map[string][3]int{"low": {7, 4, 7}, "medium": {11, 6, 11}, "high": {17, 9, 17}} {
		v := giGrid(p, quality)
		if v.Res != res {
			t.Fatal(quality, v.Res)
		}
		p.Views[0].View = mgl32.Translate3D(1, 0, 0)
		if giGrid(p, quality).Min != v.Min {
			t.Fatal("camera motion reset grid")
		}
	}
	baked := &gfx.IrradianceVolume{Max: mgl32.Vec3{2, 1, 2}, Res: [3]int{2, 1, 2}, SH: make([][4][3]float32, 4)}
	baked.SH[3][0][0] = 9
	p.Environment.Irradiance = baked
	v := giGrid(p, "medium")
	if v.Min != baked.Min || v.Max != baked.Max || v.SH != nil {
		t.Fatal("incorrect room bounds or doubled baseline")
	}
	last := v.Res[0]*v.Res[1]*v.Res[2] - 1
	if seedProbe(&v, baked, last)[0][0] != 9 || seedProbe(&v, baked, 0)[0][0] != 0 {
		t.Fatal("seed mapping")
	}
}
