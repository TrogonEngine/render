package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
)

// The first two levels have fine stripes. The remaining mips (including
// the colour proxy) are deliberately opaque to catch incorrect bindings.
func neuralStripes(t *testing.T) []byte {
	t.Helper()
	src := gfx.TextureData{Width: 512, Height: 512, Format: gfx.FormatRGBA8UnormSRGB}
	for i := range gfx.MipCount(src.Width, src.Height) {
		w, h := gfx.MipSize(src.Width, src.Height, i)
		p := bytes.Repeat([]byte{226, 104, 36, 255}, int(w*h))
		if i < 2 {
			for j := range w * h {
				p[4*j+3] = byte(((j >> (3 - i)) % 4) * 85)
			}
		}
		src.Mips = append(src.Mips, p)
	}
	data, err := neuraltexture.Compress(&src)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestResidentNeuralCoverage(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	const side = 96
	s := newStage(t, side, side, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true, MaterialAnisotropy: 1})
	r, p := s.r, s.p
	data := neuralStripes(t)
	id, err := r.UploadNeuralBaseColor("stripes", data)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := r.UploadNeuralTexture("reference", data)
	if err != nil {
		t.Fatal(err)
	}
	defer r.DestroyTexture(plain)
	n := r.neural.resident[id]
	total := r.dev.Bytes(n.encoded.Resource()) + r.dev.Bytes(n.coverage.Resource()) + r.dev.Bytes(id.Resource())
	expanded := r.dev.Bytes(plain.Resource())
	t.Logf("%s: %d bytes including alpha and proxy, %d expanded", r.Caps().Adapter, total, expanded)
	if total != uint64(len(data))+expanded/4+128*128*4 || total >= expanded {
		t.Fatal("unexpected coverage allocation")
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	sheet := gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(&sheet, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	// UV0 sees a constant texel. UV1 spans just over four stripe groups.
	for v := 0; v < len(sheet.Vertices); v += gfx.MeshExtraVertexFloats {
		sheet.Vertices[v+12] = (sheet.Vertices[v] + 1) * .16
		sheet.Vertices[v+13] = (1 - sheet.Vertices[v+1]) * .16
	}
	mesh := s.mesh(&sheet)
	p.Instances = []gfx.Instance{
		{Mesh: mesh, Color: white, Transform: mgl32.Translate3D(0, 0, -1.5)},
		{Mesh: mesh, Color: white, Material: s.unlit(mgl32.Vec4{.02, .1, .8, 1}), Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(2, 2, 1))},
	}
	for _, tc := range []struct {
		mode    gfx.AlphaMode
		optical bool
	}{{gfx.AlphaMask, false}, {gfx.AlphaBlend, false}, {gfx.AlphaBlend, true}} {
		r.cfg.OrderIndependentTransparency = tc.optical
		draw := func(texture gfx.TextureID) ([]byte, []byte) {
			t.Helper()
			d := defaultMaterialDesc()
			d.Alpha, d.Features = tc.mode, []string{"UNLIT"}
			d.Textures = gfx.MaterialTextures{BaseColor: texture, UV1: gfx.TexBaseColor}
			mat, err := r.CreateMaterial(&d)
			if err != nil {
				t.Fatal(err)
			}
			p.Instances[0].Material = mat
			p.Frame++
			img := s.draw()
			if (r.frame.OpticalBlend != 0) != tc.optical || r.Stats().Shaders.ErrorDraws != 0 {
				t.Fatal("unexpected fallback")
			}
			pick, err := r.ReadIDs(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.DestroyMaterial(mat); err != nil {
				t.Fatal(err)
			}
			return img.Pix, pick.Pixels
		}
		got, ids := draw(id)
		want, picks := draw(plain)
		if !bytes.Equal(ids, picks) {
			t.Fatal("picking disagrees with decoded texture", tc)
		}
		front, worst := 0, 0
		for i, v := range want {
			diff := int(v) - int(got[i])
			worst = max(worst, diff, -diff)
			if i%4 == 0 && ids[i] == 1 {
				front++
			}
		}
		t.Logf("mode %d, optical %t, %d foreground picks, max channel difference %d", tc.mode, tc.optical, front, worst)
		if front < side*side/4 || front > side*side*9/10 || worst > 2 {
			t.Fatal("incorrect coverage", tc)
		}
	}
	if err := r.DestroyTexture(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.rt.alpha[id]; ok || r.neural.resident[id].coverage != 0 {
		t.Fatal("coverage survived texture destruction")
	}
}

// A half-open sheet with a fully opaque proxy. Sampling the proxy would
// darken the left half of the wall and give empty space a motion vector.
func TestResidentNeuralVisibility(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, TransparentShadows: true, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	top := bytes.Repeat([]byte{255}, 8*4*4)
	for i := range 8 * 4 {
		if i%8 < 4 {
			top[i*4+3] = 0
		}
	}
	data, err := neuraltexture.Compress(&gfx.TextureData{Width: 8, Height: 4, Format: gfx.FormatRGBA8Unorm,
		Mips: [][]byte{top, bytes.Repeat([]byte{255}, 4*2*4), bytes.Repeat([]byte{255}, 2*4)}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.UploadNeuralBaseColor("pane", data)
	if err != nil {
		t.Fatal(err)
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	sheet := gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(&sheet, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	for v := 0; v < len(sheet.Vertices); v += gfx.MeshExtraVertexFloats {
		sheet.Vertices[v+6] = (sheet.Vertices[v] + 1) * .5
		sheet.Vertices[v+7] = (1 - sheet.Vertices[v+1]) * .5
	}
	mesh := s.mesh(standardOf(&sheet))
	var materials []gfx.MaterialID
	for _, mode := range []gfx.AlphaMode{gfx.AlphaMask, gfx.AlphaBlend} {
		d := defaultMaterialDesc()
		d.Textures.BaseColor, d.Alpha, d.DoubleSided = id, mode, true
		mat, err := r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		materials = append(materials, mat)
	}
	// Compile both lit variants at the loading boundary. Some drivers
	// take longer than a frame's settlement timeout on a cold cache.
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	p.Sun = gfx.DirectionalLight{Color: white.Vec3(), Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true, ShadowDistance: 12}
	p.Instances = []gfx.Instance{
		{Mesh: mesh, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, 1)), Color: white},
		{Mesh: mesh, Transform: mgl32.Translate3D(-3, 0, -3), Color: white},
	}
	for _, rays := range []bool{false, true} {
		p.Environment.RayTracing = rays
		for _, mat := range materials {
			p.Instances[1].Material = mat
			p.Frame++
			img := s.draw()
			lit, dark := img.NRGBAAt(27, 32).R, img.NRGBAAt(36, 32).R
			t.Logf("ray shadows %t: lit %d, blocked %d", rays, lit, dark)
			if r.views[0].rtOn != rays || int(lit)-int(dark) < 70 {
				t.Fatal("incorrect shadow coverage")
			}
		}
	}
	p.Environment.RayTracing = false
	p.Sun = gfx.DirectionalLight{}
	if err := r.SetAntiAliasing(AATemporal); err != nil {
		t.Fatal(err)
	}
	p.Instances = p.Instances[1:]
	for _, mat := range materials {
		pane := &p.Instances[0]
		pane.Material, pane.MotionID, pane.Transform = mat, 1, mgl32.Translate3D(0, 0, -2)
		for range 3 {
			p.Frame++
			s.draw()
		}
		pane.Transform[12] += .25 / p.Views[0].Proj[0]
		p.Frame++
		s.draw()
		velocity := make([]byte, 64*64*8)
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, 64, 64, velocity); err != nil {
			t.Fatal(err)
		}
		left := halfValue(velocity[8*(32*64+18):])
		right := halfValue(velocity[8*(32*64+48):])
		t.Logf("motion through hole %.4f, surface %.4f", left, right)
		if left != 0 || mgl32.Abs(right+.125) > .001 {
			t.Fatal("incorrect motion coverage")
		}
	}
}
