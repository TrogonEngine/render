package render

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/surfaces"
)

func neuralSource(t *testing.T, f gfx.TextureFormat) ([]byte, *gfx.TextureData) {
	t.Helper()
	tex := &gfx.TextureData{Width: 71, Height: 49, Format: f, OmittedMips: 2}
	for l := range gfx.MipCount(tex.Width, tex.Height) {
		w, h := gfx.MipSize(tex.Width, tex.Height, l)
		pixels := make([]byte, w*h*4)
		for y := range h {
			for x := range w {
				i := (y*w + x) * 4
				pixels[i], pixels[i+1], pixels[i+2] = byte(2*x+40*l), byte(3*y+l*54), byte(200-x-y)
				pixels[i+3] = byte(255 - x - y/2)
				if x < 8 && y > 8 {
					pixels[i+3] = 255
				}
			}
		}
		tex.Mips = append(tex.Mips, pixels)
	}
	data, err := neuraltexture.Compress(tex)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := neuraltexture.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return data, ref
}

func TestNeuralGPUValidation(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	data, _ := neuralSource(t, gfx.FormatRGBA8Unorm)
	live := dev.Stats().Live
	if _, err := r.UploadNeuralTextureGPU("bad", data[1:]); err == nil {
		t.Fatal("accepted truncated payload")
	}
	if _, err := r.UploadNeuralTextureGPU("null", data); !errors.Is(err, gfx.ErrUnsupported) || dev.Stats().Live != live {
		t.Fatal("unsupported device", err)
	}
}

// Sample the texture immediately after decoding. A readback between upload
// and drawing would hide missing synchronization or layout transitions.
func TestNeuralGPUMaterial(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 96, 96, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	draw := newTextureSheet(t, s)
	set, err := surfaces.Generate(surfaces.Cobble, 256)
	if err != nil {
		t.Fatal(err)
	}
	data, err := neuraltexture.Compress(&set.Color)
	if err != nil {
		t.Fatal(err)
	}
	gpu, err := s.r.UploadNeuralTextureGPU("cobble.gpu", data)
	if err != nil {
		t.Fatal(err)
	}
	got := draw(gpu)
	cpu, err := s.r.UploadNeuralTexture("cobble.cpu", data)
	if err != nil {
		t.Fatal(err)
	}
	want := draw(cpu)
	lo, hi, worst := byte(255), byte(0), 0
	for i, v := range want.Pix {
		if i%4 == 0 {
			lo, hi = min(lo, v), max(hi, v)
		}
		diff := int(got.Pix[i]) - int(v)
		worst = max(worst, diff, -diff)
	}
	t.Logf("cobble material red range %d–%d, maximum channel difference %d", lo, hi, worst)
	if hi-lo < 16 || worst > 2 {
		t.Fatal("missing or inconsistent material texture")
	}
}

func TestNeuralGPUDecode(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 64, 64, Config{NoBackgroundPrewarm: true})
	r := s.r
	t.Log(r.Caps().Backend)
	r.autoGI.src.Textures = make(map[gfx.TextureID]*gfx.TextureData)
	original := r.limits.MaxTextureDimension2D
	defer func() { r.limits.MaxTextureDimension2D = original }()
	for _, format := range []gfx.TextureFormat{gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB} {
		data, ref := neuralSource(t, format)
		// Make each source level the top resident mip in turn. Includes
		// partial blocks and a one-texel tail. Constrain the storage
		// binding to the retained blocks, excluding all dropped mips.
		decoder, err := neuraltexture.Open(data)
		if err != nil {
			t.Fatal(err)
		}
		limit := r.limits.MaxStorageBufferBindingSize
		for first, want := range ref.Mips {
			w, h := gfx.MipSize(ref.Width, ref.Height, uint32(first))
			prefix, blocks, err := decoder.PackedTail(first)
			if err != nil {
				t.Fatal(err)
			}
			r.limits.MaxStorageBufferBindingSize = uint64(len(prefix) + len(blocks))
			r.limits.MaxTextureDimension2D = uint64(max(w, h))
			count := r.stats.Memory.DroppedMips
			id, err := r.UploadNeuralTextureGPU("neural", data)
			if err != nil {
				t.Fatal(format, first, err)
			}
			if !r.HasTexture(id) || r.dev.Bytes(id.Resource()) != levelsBytes(ref.Mips[first:]) || r.stats.Memory.DroppedMips != count+uint64(first)+2 {
				t.Fatal("residency", format, first)
			}
			reader := r.dev.(interface {
				ReadTextureMip(gfx.TextureID, uint32, []byte) error
			})
			if err := reader.ReadTextureMip(id, uint32(len(ref.Mips)-first), nil); err == nil {
				t.Fatal("out of bounds mip")
			}
			for mip, expected := range ref.Mips[first:] {
				got := make([]byte, len(expected))
				if err := reader.ReadTextureMip(id, uint32(mip), got); err != nil {
					t.Fatal(err)
				}
				for i, v := range got {
					diff := int(v) - int(expected[i])
					if diff != 0 && (!format.IsSRGB() || i%4 == 3 || diff > 1 || diff < -1) {
						t.Fatalf("%v first %d mip %d byte %d: GPU %d, CPU %d", format, first, mip, i, v, expected[i])
					}
				}
			}
			if gi := r.autoGI.src.Textures[id]; gi == nil || !bytes.Equal(gi.Mips[0], want) {
				t.Fatal("GI proxy", first)
			}
			alpha := r.rt.alpha[id].pixels
			for i := range w * h {
				a := byte(255)
				if alpha != nil {
					a = alpha[i]
				}
				if a != want[4*i+3] {
					t.Fatal("ray mask", first, i)
				}
			}
			if err := r.DestroyTexture(id); err != nil {
				t.Fatal(err)
			}
			if r.HasTexture(id) || r.autoGI.src.Textures[id] != nil || r.rt.alpha[id].pixels != nil {
				t.Fatal("texture not released")
			}
		}
		r.limits.MaxStorageBufferBindingSize = limit
	}
}
