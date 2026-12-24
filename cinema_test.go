package render

import (
	"bytes"
	"encoding/binary"
	"image"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestFilmGate(t *testing.T) {
	f := StandardCamera()
	v := gfx.View{View: mgl32.Ident4(), Width: 1920, Height: 1080}
	if err := f.Apply(&v, 24, &mgl32.Vec3{0, 0, -6}); err != nil {
		t.Fatal(err)
	}
	if v.Lens.FocusDistance != 6 || v.Lens.MotionBlur != .5 || math.Abs(float64(v.Proj[5]-100/20.25)) > .0001 {
		t.Fatal(v)
	}
	f.ISO = 200
	if err := f.Apply(&v, 24, nil); err != nil || math.Abs(float64(v.Optics.Gain-2)) > .00001 {
		t.Fatal(err)
	}
	if err := f.Apply(&v, 24, &mgl32.Vec3{0, 0, 1}); err == nil {
		t.Fatal("behind camera")
	}
	if (Display{100, 50, 120}).validate() == nil {
		t.Fatal("invalid output")
	}
}
func TestVulkanCinema(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("Vulkan")
	}
	for _, aa := range []AntiAliasing{AAOff, AATemporal} {
		s := newStage(t, 96, 96, Config{ColorFormat: gfx.FormatRGBA16Float, AntiAliasing: aa, Display: Display{200, 800, 120}, NoBackgroundPrewarm: true, DisableRayTracing: true})
		p := s.p
		p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, 4, 60, 1}), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}}
		pic := s.draw()
		values, err := s.r.ReadLinearView(0)
		if err != nil {
			t.Fatal(err)
		}
		rgb := values[48*96+48]
		t.Log("scRGB in nits", rgb.Vec3().Mul(80))
		if mgl32.Abs(rgb[0]-2.5) > .02 || rgb[1] < 6 || rgb[1] > 8 || mgl32.Abs(rgb[2]-10) > .02 || pic.NRGBAAt(48, 48).R < 253 {
			t.Fatal("HDR", rgb, pic.NRGBAAt(48, 48))
		}
		if aa != AAOff {
			continue
		}
		lens := StandardCamera()
		lens.Auto = true
		lens.Meter = .8
		lens.Distortion = .4
		lens.Glare = .3
		v := &p.Views[0]
		if err = lens.Apply(v, 24, nil); err != nil {
			t.Fatal(err)
		}
		bright := s.draw()
		if bytes.Equal(pic.Pix, bright.Pix) || s.r.frame.Optics[2] != .8 {
			t.Fatal("metering")
		}
		lens.Auto = false
		lens.UseLUT = true
		for i := range lens.LUT {
			lens.LUT[i][0] = 0
		}
		if err = lens.Apply(v, 24, nil); err != nil {
			t.Fatal(err)
		}
		if x := s.draw().NRGBAAt(48, 48); x.R > 8 || x.G < 200 {
			t.Fatal("LUT", x)
		}
	}
}

// Device-backed surface image. This covers target selection, compositing
// and transfer values without assuming the host has an HDR compositor.
type hdrTestSurface struct {
	gfx.Device
	image  gfx.TextureID
	format gfx.TextureFormat
}

func (d hdrTestSurface) SurfaceFormat() gfx.TextureFormat { return d.format }
func (d hdrTestSurface) AcquireSurface() (gfx.SurfaceTexture, bool, error) {
	return gfx.SurfaceTexture{Texture: d.image, Width: 96, Height: 96, Format: d.SurfaceFormat()}, true, nil
}
func TestVulkanSurfaceLevels(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("Vulkan")
	}
	for _, format := range []gfx.TextureFormat{hdrFormat, gfx.FormatRGB10A2Unorm} {
		t.Run(format.String(), func(t *testing.T) { checkSurfaceLevels(t, format) })
	}
}
func checkSurfaceLevels(t *testing.T, format gfx.TextureFormat) {
	s := newStage(t, 96, 96, Config{NoBackgroundPrewarm: true, AntiAliasing: AATemporal, DisableRayTracing: true, Display: Display{200, 800, 120}})
	r, p := s.r, s.p
	tex, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "surface test", Width: 96, Height: 96, Format: format, Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Defer(tex.Resource())
	r.surf = hdrTestSurface{r.dev, tex, format}
	if err = r.PrewarmBuiltins(format); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	if err = r.SetSurfaceHUD(img, 1); err != nil {
		t.Fatal(err)
	}
	p.Views[0].Target = gfx.TargetSurface
	p.Views = append(p.Views, p.Views[0])
	p.Views[1].Target = gfx.TargetOffscreen
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Color: mgl32.Vec4{1, 1, 1, 1}, Material: s.unlit(mgl32.Vec4{1, 4, 60, 1}), Transform: mgl32.Translate3D(0, 0, -3)}}
	for i := range 3 {
		p.Frame = uint64(i + 1)
		if err = r.Render(p); err != nil {
			t.Fatal(err)
		}
		if r.lastIncomp {
			waitSettled(t, r.Pipelines())
		}
	}
	raw := make([]byte, 96*96*format.BytesPerPixel())
	if err = r.dev.ReadTextureRegion(tex, 96, 96, raw); err != nil {
		t.Fatal(err)
	}
	read := func(y, channel int) float32 {
		pixel := raw[(y*96+48)*format.BytesPerPixel():]
		if format == gfx.FormatRGB10A2Unorm {
			return decodeHDR10(binary.LittleEndian.Uint32(pixel))[channel] * 80
		}
		return halfValue(pixel[channel*2:]) * 80
	}
	white, ui, peak := read(44, 0), read(56, 0), read(44, 2)
	sdr := make([]byte, 96*96*4)
	if err = r.ReadView(1, sdr); err != nil {
		t.Fatal(err)
	}
	t.Log("surface nits, white / UI / peak", white, ui, peak, "SDR red", sdr[(56*96+48)*4])
	tolerance := float32(2)
	if format == gfx.FormatRGB10A2Unorm {
		// PQ and the inverse primary matrix amplify channel quantization.
		tolerance = 6
	}
	if mgl32.Abs(white-200) > tolerance || mgl32.Abs(peak-800) > tolerance || mgl32.Abs(ui-120) > tolerance || sdr[(56*96+48)*4] != shown(1) {
		t.Fatal("display calibration")
	}
}
