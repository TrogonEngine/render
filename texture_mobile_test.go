package render

import (
	"image"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/texcodec"
	"github.com/trogonengine/render/null"
)

// mobilePattern is a w by h RGBA8 image of gradients, hard edges and a
// varying alpha.
func mobilePattern(w, h uint32) []byte {
	b := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			r, g, bl := byte(8*x), byte(255-6*y), byte(40)
			if (x/8+y/8)%2 == 0 {
				r, g, bl = 230, byte(4*x), byte(200-4*y)
			}
			copy(b[(y*w+x)*4:], []byte{r, g, bl, byte(255 - 2*x)})
		}
	}
	return b
}

func encodeMips(t testing.TB, f gfx.TextureFormat, w, h uint32, levels int) [][]byte {
	t.Helper()
	var mips [][]byte
	for l := range uint32(levels) {
		mw, mh := gfx.MipSize(w, h, l)
		enc, err := texcodec.Encode(f, mobilePattern(mw, mh), int(mw), int(mh))
		if err != nil {
			t.Fatal(err)
		}
		mips = append(mips, enc)
	}
	return mips
}

// ETC2, EAC and ASTC textures upload compressed when the device has their
// feature and are decoded to RGBA8 when it does not; memory is accounted
// by what the device holds.
func TestTextureUploadMobileFormats(t *testing.T) {
	formats := []gfx.TextureFormat{gfx.FormatETC2RGB8UnormSRGB, gfx.FormatETC2RGBA8Unorm, gfx.FormatEACR11Unorm, gfx.FormatEACRG11Unorm,
		gfx.FormatASTC4x4UnormSRGB, gfx.FormatASTC6x6Unorm, gfx.FormatASTC8x8UnormSRGB}
	for _, feat := range []gfx.Features{0, gfx.FeatureTextureCompressionBC, gfx.FeatureTextureCompressionETC2,
		gfx.FeatureTextureCompressionASTC, gfx.FeatureTextureCompressionETC2 | gfx.FeatureTextureCompressionASTC} {
		r, dev := newRenderer(t, null.Config{Features: feat}, Config{})
		for _, f := range formats {
			size := uint32(48) // whole blocks of 4, 6 and 8 texels
			levels := 3
			mips := encodeMips(t, f, size, size, levels)
			before := r.Stats().Memory.Live[gfx.MemTexture]
			id, err := r.UploadTexture(&gfx.TextureData{Label: f.String(), Width: size, Height: size, Format: f, Mips: mips})
			if err != nil {
				t.Fatalf("features %#x %s: %v", feat, f, err)
			}
			native := feat.Has(f.Feature())
			var want uint64
			for l := range uint32(levels) {
				if native {
					want += gfx.LevelBytes(f, size, size, l)
				} else {
					want += gfx.LevelBytes(gfx.FormatRGBA8Unorm, size, size, l)
				}
			}
			if grew := r.Stats().Memory.Live[gfx.MemTexture] - before; grew != want {
				t.Errorf("features %#x %s: texture memory grew %d, want %d (native %v)", feat, f, grew, want, native)
			}
			if err := r.DestroyTexture(id); err != nil {
				t.Fatal(err)
			}
		}
		closeAll(t, r, dev)
	}
	// A size that is not whole blocks is refused, as for BC.
	r, dev := newRenderer(t, null.Config{Features: gfx.FeatureTextureCompressionASTC}, Config{})
	defer closeAll(t, r, dev)
	bad := gfx.TextureData{Width: 16, Height: 16, Format: gfx.FormatASTC6x6Unorm, Mips: [][]byte{make([]byte, int(gfx.LevelBytes(gfx.FormatASTC6x6Unorm, 16, 16, 0)))}}
	if _, err := r.UploadTexture(&bad); err == nil {
		t.Error("ASTC 6x6 at 16x16 accepted")
	}
}

// Draw an uploaded texture through an unlit material, then release both.
func newTextureSheet(t *testing.T, s *stage) func(gfx.TextureID) *image.NRGBA {
	t.Helper()
	sheet := s.mesh(&gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Vertices: []float32{
		-1, -1, 0, 0, 0, 1, 0, 1, 1, 0, 0, 1,
		1, -1, 0, 0, 0, 1, 1, 1, 1, 0, 0, 1,
		1, 1, 0, 0, 0, 1, 1, 0, 1, 0, 0, 1,
		-1, 1, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
	return func(tex gfx.TextureID) *image.NRGBA {
		t.Helper()
		mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1},
			Textures: gfx.MaterialTextures{BaseColor: tex}})
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances = []gfx.Instance{{Mesh: sheet, Material: mat, Transform: mgl32.Translate3D(0, 0, -1.2), Color: mgl32.Vec4{1, 1, 1, 1}}}
		s.p.Frame++
		img := s.draw()
		_ = s.r.DestroyMaterial(mat)
		_ = s.r.DestroyTexture(tex)
		return img
	}
}

// A mobile-format texture draws as its RGBA8 decode does, on the software
// device: ETC2 and EAC sampled natively (its own decoder, independent of
// texcodec's) and ASTC through the renderer's CPU fallback.
func TestMobileTexturesDrawLikeRGBA8(t *testing.T) {
	const size = 32
	s := newStage(t, size, size, Config{AntiAliasing: AAOff})
	caps := s.r.dev.Caps()
	t.Logf("%s device: ETC2 %v, ASTC %v", caps.Backend, caps.Features.Has(gfx.FeatureTextureCompressionETC2), caps.Features.Has(gfx.FeatureTextureCompressionASTC))
	draw := newTextureSheet(t, s)
	drawTexture := func(d *gfx.TextureData) *image.NRGBA {
		t.Helper()
		tex, err := s.r.UploadTexture(d)
		if err != nil {
			t.Fatalf("%s: %v", d.Format, err)
		}
		return draw(tex)
	}
	for _, f := range []gfx.TextureFormat{gfx.FormatETC2RGB8UnormSRGB, gfx.FormatETC2RGBA8UnormSRGB, gfx.FormatEACRG11Unorm,
		gfx.FormatASTC4x4UnormSRGB, gfx.FormatASTC8x8UnormSRGB} {
		mips := encodeMips(t, f, size, size, 1)
		got := drawTexture(&gfx.TextureData{Label: f.String(), Width: size, Height: size, Format: f, Mips: mips})
		pix, err := texcodec.Decode(f, size, size, mips[0])
		if err != nil {
			t.Fatal(err)
		}
		want := drawTexture(&gfx.TextureData{Label: "rgba8", Width: size, Height: size, Format: f.Decompressed(), Mips: [][]byte{pix}})
		worst, lit := 0, 0
		for i := range got.Pix {
			d := int(got.Pix[i]) - int(want.Pix[i])
			worst = max(worst, d, -d)
			if i%4 != 3 && want.Pix[i] > 16 {
				lit++
			}
		}
		if lit < size*size/4 {
			t.Fatalf("%s: the sheet did not draw (%d lit channels)", f, lit)
		}
		t.Logf("%s: worst channel difference %d", f, worst)
		// One step for the device's 11-bit EAC and its sRGB conversion.
		if worst > 2 {
			t.Errorf("%s draws up to %d away from its RGBA8 decode", f, worst)
		}
	}
}
