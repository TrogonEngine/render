package render_test

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

const impostorPixels = 128

type impostorFixture struct {
	t     *testing.T
	r     *render.Renderer
	parts []render.ImpostorPart
	mesh  []gfx.Instance // the real parts at the origin
	quad  gfx.Instance
	floor gfx.Instance
	k     gfx.FramePacket
	name  string
}

// lopsided is an object that looks different from every side.
func lopsided(t *testing.T) []render.ImpostorPart {
	box := func(at, half mgl32.Vec3, c mgl32.Vec4) render.ImpostorPart {
		return render.ImpostorPart{Mesh: testscene.CubeMesh(), Color: c,
			Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2])),
			Material:  gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .8}}}
	}
	crown, err := render.PalmCrown(3, 14, 12)
	if err != nil {
		t.Fatal(err)
	}
	return []render.ImpostorPart{
		box(mgl32.Vec3{0, .5, 0}, mgl32.Vec3{.18, .5, .18}, mgl32.Vec4{.5, .3, .15, 1}),
		box(mgl32.Vec3{.45, .3, 0}, mgl32.Vec3{.2, .3, .12}, mgl32.Vec4{.8, .1, .1, 1}),
		box(mgl32.Vec3{0, .2, .5}, mgl32.Vec3{.12, .2, .25}, mgl32.Vec4{.1, .2, .8, 1}),
		{Mesh: crown, Transform: mgl32.Translate3D(0, 1, 0).Mul4(mgl32.Scale3D(.7, .7, .7)),
			Material: gfx.MaterialDesc{DoubleSided: true, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.15, .5, .12, 1}, Roughness: .7}}},
	}
}

func newImpostorFixture(t *testing.T, cfg render.Config) *impostorFixture {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	cfg.ShadowSize, cfg.ProbeSize, cfg.TargetBucket = 1024, 16, 32
	cfg.Logger = slog.New(slog.NewTextHandler(new(bytes.Buffer), nil))
	r, err := render.New(dev, cfg)
	if err != nil {
		dev.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	f := &impostorFixture{t: t, r: r, parts: lopsided(t)}
	white := mgl32.Vec4{1, 1, 1, 1}
	for i, p := range f.parts {
		mesh, err := r.CreateMesh(p.Mesh)
		if err != nil {
			t.Fatal(err)
		}
		material, err := r.CreateMaterial(&p.Material)
		if err != nil {
			t.Fatal(err)
		}
		c := p.Color
		if c == (mgl32.Vec4{}) {
			c = white
		}
		f.mesh = append(f.mesh, gfx.Instance{Entity: uuid.UUID{15: byte(i + 1)}, Mesh: mesh, Material: material, Transform: p.Transform, Color: c})
	}
	data, err := render.BakeImpostor(f.parts, render.ImpostorConfig{})
	if err != nil {
		t.Fatal(err)
	}
	made, err := r.CreateImpostor(data)
	if err != nil {
		t.Fatal(err)
	}
	f.quad = gfx.Instance{Entity: uuid.UUID{15: 100}, Mesh: made.Mesh, Material: made.Material, Transform: mgl32.Ident4(), Color: white}
	cube, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	f.floor = gfx.Instance{Entity: uuid.UUID{15: 200}, Mesh: cube, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(4, .1, 4)), Color: mgl32.Vec4{.6, .6, .6, 1}}
	sun := testscene.Sun()
	sun.Shadows = true
	sun.Direction = mgl32.Vec3{-.6, -.7, -.35}.Normalize()
	f.k = gfx.FramePacket{Sun: sun, Views: []gfx.View{{Width: impostorPixels, Height: impostorPixels}}}
	return f
}

func (f *impostorFixture) look(from mgl32.Vec3, ortho bool) {
	at, up := mgl32.Vec3{0, .8, 0}, mgl32.Vec3{0, 1, 0}
	if from.Normalize()[1] > .99 {
		up = mgl32.Vec3{0, 0, -1}
	}
	v := &f.k.Views[0]
	v.View = mgl32.LookAtV(from.Normalize().Mul(12).Add(at), at, up)
	v.Proj = gfx.PerspectiveReverseZ(mgl32.DegToRad(14), 1, .1)
	if ortho {
		// Reverse depth: one at the near plane, zero at the far one.
		v.Proj = mgl32.Mat4{1 / 1.5, 0, 0, 0, 0, 1 / 1.5, 0, 0, 0, 0, 1. / 30, 0, 0, 0, 1, 1}
	}
}

func (f *impostorFixture) draw(list ...gfx.Instance) *image.NRGBA {
	f.t.Helper()
	f.k.Instances = list
	start := time.Now()
	for {
		f.k.Frame++
		f.k.Revision++
		if err := f.r.Render(&f.k); err != nil {
			f.t.Fatal(err)
		}
		if !f.r.Settled(f.k.Revision).Incomplete {
			break
		}
		if time.Since(start) > time.Minute {
			f.t.Fatal("the frame never completes")
		}
		time.Sleep(time.Millisecond) // pipelines build in the background
	}
	img := image.NewNRGBA(image.Rect(0, 0, impostorPixels, impostorPixels))
	if err := f.r.ReadView(0, img.Pix); err != nil {
		f.t.Fatal(err)
	}
	return img
}

func (f *impostorFixture) empty() *image.NRGBA { return f.draw() }

func (f *impostorFixture) save(name string, imgs ...*image.NRGBA) {
	dir := os.Getenv("TROGON_IMPOSTOR_OUT")
	if dir == "" {
		return
	}
	out := image.NewNRGBA(image.Rect(0, 0, impostorPixels*len(imgs), impostorPixels))
	for i, m := range imgs {
		for y := range impostorPixels {
			copy(out.Pix[out.PixOffset(i*impostorPixels, y):], m.Pix[m.PixOffset(0, y):m.PixOffset(0, y)+4*impostorPixels])
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, out); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), b.Bytes(), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func placed(list []gfx.Instance, m mgl32.Mat4) []gfx.Instance {
	out := make([]gfx.Instance, len(list))
	for i, in := range list {
		in.Transform = m.Mul4(in.Transform)
		out[i] = in
	}
	return out
}

// cover is where b differs from the empty picture, and its mean colour.
func cover(empty, b *image.NRGBA) (on []bool, n int, mean [3]float64) {
	on = make([]bool, len(b.Pix)/4)
	for i := range on {
		d := 0
		for c := range 3 {
			d += abs(int(b.Pix[i*4+c]) - int(empty.Pix[i*4+c]))
		}
		if d > 12 {
			on[i] = true
			n++
			for c := range 3 {
				mean[c] += float64(b.Pix[i*4+c])
			}
		}
	}
	for c := range mean {
		mean[c] /= float64(max(n, 1))
	}
	return on, n, mean
}

func abs(x int) int { return max(x, -x) }

func overlap(a, b []bool) float64 {
	both, any := 0, 0
	for i := range a {
		if a[i] && b[i] {
			both++
		}
		if a[i] || b[i] {
			any++
		}
	}
	return float64(both) / float64(max(any, 1))
}

func TestImpostorMatchesMesh(t *testing.T) {
	render.SideBySide(t)
	f := newImpostorFixture(t, render.Config{})
	turn := mgl32.HomogRotate3DY(1.1).Mul4(mgl32.Scale3D(.8, 1.1, .8))
	flip := mgl32.Scale3D(-1, 1, 1)
	for _, c := range []struct {
		name  string
		from  mgl32.Vec3
		ortho bool
		at    mgl32.Mat4
	}{
		{"front", mgl32.Vec3{0, 0, 1}, false, mgl32.Ident4()},
		{"side", mgl32.Vec3{1, 0, 0}, false, mgl32.Ident4()},
		{"back", mgl32.Vec3{-.4, .2, -1}, false, mgl32.Ident4()},
		{"high", mgl32.Vec3{.6, .8, .5}, false, mgl32.Ident4()},
		{"top", mgl32.Vec3{0, 1, 0}, false, mgl32.Ident4()},
		{"between", mgl32.Vec3{.32, .12, 1}, false, mgl32.Ident4()},
		{"turned", mgl32.Vec3{.2, .1, 1}, false, turn},
		{"mirrored", mgl32.Vec3{1, .1, .6}, false, flip},
		{"ortho", mgl32.Vec3{1, .3, .2}, true, turn},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.t = t
			f.look(c.from, c.ortho)
			empty := f.draw()
			mesh := f.draw(placed(f.mesh, c.at)...)
			quad := f.draw(placed([]gfx.Instance{f.quad}, c.at)...)
			f.save("match-"+c.name, mesh, quad)
			a, n, wantColor := cover(empty, mesh)
			b, m, gotColor := cover(empty, quad)
			o := overlap(a, b)
			t.Logf("overlap %.3f, area %d and %d, colour %.0f and %.0f", o, n, m, wantColor, gotColor)
			if n < 500 || o < .70 || math.Abs(float64(m)/float64(n)-1) > .15 {
				t.Errorf("the outlines differ")
			}
			// The impostor holds the average shade over the day, not the
			// shadows of this sun. Without it the gap reaches 27.
			for k := range 3 {
				if math.Abs(wantColor[k]-gotColor[k]) > 20 {
					t.Errorf("colour %.0f, want %.0f", gotColor, wantColor)
					break
				}
			}
		})
	}
}

func TestImpostorShadow(t *testing.T) {
	f := newImpostorFixture(t, render.Config{})
	f.look(mgl32.Vec3{.5, 1.2, 1}, false)
	empty := f.draw(f.floor)
	mesh := f.draw(append([]gfx.Instance{f.floor}, f.mesh...)...)
	quad := f.draw(f.floor, f.quad)
	f.save("shadow", empty, mesh, quad)
	a, n, _ := cover(empty, mesh)
	b, _, _ := cover(empty, quad)
	// Most of this area is the shadow on the floor.
	if o := overlap(a, b); n < 1500 || o < .75 {
		t.Fatalf("%d pixels, overlap %.3f", n, o)
	}
	// The picture facing the sun must not cut through the one drawn: the
	// object's own shadow is soft and takes no part of it away.
	shaded := f.draw(f.quad)
	f.k.Sun.Shadows = false
	lit := f.draw(f.quad)
	on, _, _ := cover(f.draw(), lit)
	dark, n := 0, 0
	for i := range on {
		if on[i] {
			n++
			if int(shaded.Pix[i*4+1])*2 < int(lit.Pix[i*4+1]) {
				dark++
			}
		}
	}
	if dark*20 > n {
		t.Fatalf("its own shadow blacks out %d of %d pixels", dark, n)
	}
}

// The depth prepass, colour, motion and picking passes must agree on the
// picture, so other objects cover it and picking finds its outline.
func TestImpostorPasses(t *testing.T) {
	render.SideBySide(t)
	for name, cfg := range map[string]render.Config{"plain": {}, "temporal": {AntiAliasing: render.AATemporal}} {
		t.Run(name, func(t *testing.T) {
			f := newImpostorFixture(t, cfg)
			f.look(mgl32.Vec3{.4, .2, 1}, false)
			empty := f.draw()
			quad := f.draw(f.quad)
			seen, n, _ := cover(empty, quad)
			ids, err := f.r.ReadIDs(&f.k)
			if err != nil {
				t.Fatal(err)
			}
			picked := make([]bool, len(seen))
			for i := range picked {
				picked[i] = ids.At(i%impostorPixels, i/impostorPixels) == f.quad.Entity
			}
			if o := overlap(seen, picked); n < 500 || o < .85 {
				t.Fatalf("picking overlaps %.3f of %d pixels", o, n)
			}
			wall := f.floor
			wall.Transform = mgl32.Translate3D(0, 0, 0).Mul4(mgl32.Scale3D(4, .8, .01))
			wall.Transform = mgl32.HomogRotate3DY(.38).Mul4(mgl32.Translate3D(0, 0, 2)).Mul4(wall.Transform)
			f.save("covered-"+name, f.draw(wall), f.draw(f.quad, wall))
			if ids, err = f.r.ReadIDs(&f.k); err != nil {
				t.Fatal(err)
			}
			if ids.At(impostorPixels/2, impostorPixels-10) != wall.Entity || ids.At(impostorPixels/2, impostorPixels/3) != f.quad.Entity {
				t.Fatal("the wall must cover the lower part only")
			}
		})
	}
}

func TestImpostorCell(t *testing.T) {
	render.SideBySide(t)
	f := newImpostorFixture(t, render.Config{})
	cell, err := f.r.NewStaticCell(f.mesh, render.CellLOD{Near: 8, Far: 10, CrossFade: true, Instances: []gfx.Instance{f.quad}})
	if err != nil {
		t.Fatal(err)
	}
	cell.ShadowLOD = true
	f.look(mgl32.Vec3{.4, .2, 1}, false)
	for _, c := range []struct {
		dist float32
		want int
	}{{5, len(f.mesh)}, {10, len(f.mesh) + 1}, {14, 1}} {
		f.k.Instances = f.k.Instances[:0]
		v := &f.k.Views[0]
		v.View = mgl32.LookAtV(mgl32.Vec3{0, .8, c.dist}, mgl32.Vec3{0, .8, 0}, mgl32.Vec3{0, 1, 0})
		if _, err := f.r.AppendCells(&f.k, []render.CellPlacement{{Cell: cell}}); err != nil {
			t.Fatal(err)
		}
		if len(f.k.Instances) != c.want {
			t.Fatalf("at %g: %d instances, want %d", c.dist, len(f.k.Instances), c.want)
		}
		f.save(fmt.Sprintf("cell-%g", c.dist), f.draw(f.k.Instances...))
	}
}

func TestBakeImpostorErrors(t *testing.T) {
	good := lopsided(t)
	for name, c := range map[string]struct {
		edit func(*render.ImpostorPart)
		cfg  render.ImpostorConfig
	}{
		"no mesh":     {edit: func(p *render.ImpostorPart) { p.Mesh = nil }},
		"transparent": {edit: func(p *render.ImpostorPart) { p.Material.Alpha = gfx.AlphaBlend }},
		"submesh":     {edit: func(p *render.ImpostorPart) { p.Submesh = 3 }},
		"flat":        {edit: func(p *render.ImpostorPart) { p.Transform = mgl32.Scale3D(1, 0, 1) }},
		"texture":     {edit: func(p *render.ImpostorPart) { p.Textures.BaseColor = &gfx.TextureData{} }},
		"size":        {edit: func(*render.ImpostorPart) {}, cfg: render.ImpostorConfig{Size: 100}},
		"views":       {edit: func(*render.ImpostorPart) {}, cfg: render.ImpostorConfig{Views: 17}},
	} {
		p := good[0]
		c.edit(&p)
		if _, err := render.BakeImpostor([]render.ImpostorPart{p}, c.cfg); err == nil {
			t.Error(name, "was accepted")
		}
	}
	if _, err := render.BakeImpostor(nil, render.ImpostorConfig{}); err == nil {
		t.Error("no parts were accepted")
	}
}

// Maps, a cutout and glow reach the atlas.
func TestBakeImpostorTextures(t *testing.T) {
	quad := testscene.QuadMesh()
	if quad.Format != gfx.MeshPosNormalUVTangent {
		// Position, normal, UV, tangent: a unit square facing +Z.
		quad = &gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}}
		for _, q := range [][2]float32{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
			quad.Vertices = append(quad.Vertices, q[0], q[1], 0, 0, 0, 1, (q[0]+1)/2, (1-q[1])/2, 1, 0, 0, 1)
		}
	}
	// The left half is a hole. The right half is orange.
	base := &gfx.TextureData{Width: 2, Height: 1, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{{255, 128, 0, 0, 255, 128, 0, 255}}}
	one := func(r, g, b byte) *gfx.TextureData {
		return &gfx.TextureData{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{r, g, b, 255}}}
	}
	d, err := render.BakeImpostor([]render.ImpostorPart{{Mesh: quad,
		Material: gfx.MaterialDesc{Alpha: gfx.AlphaMask, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .5, Metallic: 1, Emissive: mgl32.Vec3{0, 4, 0}}},
		Textures: render.ImpostorTextures{BaseColor: base, Normal: one(218, 128, 218), MetallicRoughness: one(0, 255, 51), Occlusion: one(102, 0, 0)}}},
		render.ImpostorConfig{Views: 3, Size: 32})
	if err != nil {
		t.Fatal(err)
	}
	// Picture (2, 0) of three looks along +Z.
	texel := func(m *gfx.TextureData, x, y int) [4]byte { return [4]byte(m.Mips[0][((y)*96+64+x)*4:]) }
	near := func(name string, got [4]byte, want ...int) {
		t.Helper()
		for i, w := range want {
			if w >= 0 && abs(int(got[i])-w) > 3 {
				t.Errorf("%s is %v, want %v", name, got, want)
				return
			}
		}
	}
	near("hole", texel(d.BaseColor, 9, 16), -1, -1, -1, 0)
	near("cloth", texel(d.BaseColor, 22, 16), 255, 128, 0, 255)
	near("normal", texel(d.Normal, 22, 16), 218, 128, 218)
	near("orm", texel(d.Orm, 22, 16), 102, 128, 51)
	near("glow", texel(d.Emissive, 22, 16), 0, 255, 0)
	if d.Glow != 4 {
		t.Error("glow", d.Glow)
	}
	for i := 3; i < len(d.BaseColor.Mips[0]); i += 4 {
		if p := d.BaseColor.Mips[0][i-3 : i+1]; p[3] == 0 && p[0] == 0 {
			// The back of the quad is empty in the pictures from behind.
			x, y := i/4%96/32, i/4/96/32
			if x == 2 && y == 0 {
				t.Fatal("black behind the outline")
			}
		}
	}
}

func BenchmarkBakeImpostor(b *testing.B) {
	crown, err := render.PalmCrown(3, 24, 40)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(crown.Indices)/3), "triangles")
	for b.Loop() {
		if _, err := render.BakeImpostor([]render.ImpostorPart{{Mesh: crown, Material: gfx.MaterialDesc{DoubleSided: true}}}, render.ImpostorConfig{}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkImpostorForest draws 4,096 palms as meshes and as impostors.
func BenchmarkImpostorForest(b *testing.B) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan})
	if err != nil {
		b.Skip(err)
	}
	defer dev.Close()
	r, err := render.New(dev, render.Config{})
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	if err := r.PrewarmBuiltins(); err != nil {
		b.Fatal(err)
	}
	crown, err := render.PalmCrown(3, 24, 40)
	if err != nil {
		b.Fatal(err)
	}
	desc := gfx.MaterialDesc{DoubleSided: true, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.15, .5, .12, 1}, Roughness: .7}}
	mesh, err := r.CreateMesh(crown)
	if err != nil {
		b.Fatal(err)
	}
	leaf, err := r.CreateMaterial(&desc)
	if err != nil {
		b.Fatal(err)
	}
	data, err := render.BakeImpostor([]render.ImpostorPart{{Mesh: crown, Material: desc}}, render.ImpostorConfig{})
	if err != nil {
		b.Fatal(err)
	}
	made, err := r.CreateImpostor(data)
	if err != nil {
		b.Fatal(err)
	}
	if err := r.PrewarmMaterials(); err != nil {
		b.Fatal(err)
	}
	for _, c := range []struct {
		name string
		in   gfx.Instance
	}{{"mesh", gfx.Instance{Mesh: mesh, Material: leaf}}, {"impostor", gfx.Instance{Mesh: made.Mesh, Material: made.Material}}} {
		b.Run(c.name, func(b *testing.B) {
			k := gfx.FramePacket{Sun: testscene.Sun(), Views: []gfx.View{{Width: 1920, Height: 1080,
				View: mgl32.LookAtV(mgl32.Vec3{0, 12, 60}, mgl32.Vec3{0, 0, -40}, mgl32.Vec3{0, 1, 0}),
				Proj: gfx.PerspectiveReverseZ(mgl32.DegToRad(60), 16./9, .1)}}}
			for i := range 4096 {
				in := c.in
				in.Color = mgl32.Vec4{1, 1, 1, 1}
				in.Transform = mgl32.Translate3D(float32(i%64-32)*3, 0, -float32(i/64)*3)
				k.Instances = append(k.Instances, in)
			}
			pix := make([]byte, 1920*1080*4)
			for b.Loop() {
				k.Frame++
				if err := r.Render(&k); err != nil {
					b.Fatal(err)
				}
			}
			// Wait for the GPU inside the measured time's last frame.
			if err := r.ReadView(0, pix); err != nil {
				b.Fatal(err)
			}
		})
	}
}
