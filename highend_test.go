package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestOptionalUpscalers(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal})
	defer closeAll(t, r, dev)
	for _, install := range []func(string) error{r.SetDLSS, r.SetXeSS, r.SetMetalFX} {
		if err := install("relative"); !errors.Is(err, gfx.ErrUnsupported) || r.fidelity != nil {
			t.Fatal("accepted unsupported provider", err)
		}
	}
	if _, err := PrepareXeSS("relative"); err == nil {
		t.Fatal("accepted relative library path")
	}
}

func TestUploadNeuralTexture(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	tex := &gfx.TextureData{Width: 32, Height: 32, Format: gfx.FormatRGBA8Unorm, Mips: mipChain(32, 32)}
	data, err := neuraltexture.Compress(tex)
	if err != nil {
		t.Fatal(err)
	}
	before := dev.Stats().Live
	if _, err := r.UploadNeuralTexture("bad", data[:len(data)-1]); err == nil || dev.Stats().Live != before {
		t.Fatal("malformed texture reached the device")
	}
	id, err := r.UploadNeuralTexture("albedo", data)
	if err != nil || id == 0 || dev.Bytes(id.Resource()) != levelsBytes(tex.Mips) {
		t.Fatal(id, err)
	}
}

func TestIrisAndSplat(t *testing.T) {
	c := StandardCamera()
	c.Iris = gfx.Iris{Blades: 5, Roundness: .1, Squeeze: 1.5, CatEye: .5, Rotation: 1.1}
	v := gfx.View{View: mgl32.Ident4(), Width: 200, Height: 100}
	if err := c.Apply(&v, 24, nil); err != nil || v.Optics.Iris != c.Iris {
		t.Fatal(err)
	}
	c.Iris.Blades = 2
	if c.Validate() == nil {
		t.Fatal("two blades")
	}
	c.Iris.Blades = 5
	c.Iris.CatEye = float32(math.NaN())
	if c.Validate() == nil {
		t.Fatal("nonfinite")
	}
	data := make([]byte, 32)
	for j, x := range []float32{0, 0, -4, .7, .1, .2} {
		binary.LittleEndian.PutUint32(data[4*j:], math.Float32bits(x))
	}
	copy(data[24:], []byte{255, 128, 0, 190, 255, 128, 128, 128})
	g, err := DecodeSplat(data)
	if err != nil || len(g) != 1 || g[0].Rotation.W != 1 || math.Abs(float64(g[0].Color[1])-.216) > .001 {
		t.Fatal(g, err)
	}
	var packet gfx.FramePacket
	if err = AppendGaussians(&packet, g); err != nil || packet.Billboards[0].GaussianDepth != .2 {
		t.Fatal(err)
	}
	if err = AppendGaussians(&packet, append(g, Gaussian{})); err == nil || len(packet.Billboards) != 1 {
		t.Fatal("invalid cloud partially appended")
	}
	if _, err = DecodeSplat(data[:31]); err == nil {
		t.Fatal("truncated splat")
	}
}

func TestHDR10Transfer(t *testing.T) {
	for code, nits := range map[uint32]float32{0: 0, 520: 100, 769: 1000, 1023: 10000} {
		p := decodeHDR10(code | code<<10 | code<<20 | 3<<30)
		if p[3] != 1 || mgl32.Abs(p[0]*80-nits) > max(.01, nits*.006) || mgl32.Abs(p[2]-p[0]) > .001 {
			t.Fatal(code, nits, p)
		}
	}
}

func TestHighEndPixels(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("Vulkan")
	}
	s := newStage(t, 128, 128, Config{ColorFormat: gfx.FormatRGB10A2Unorm, NoBackgroundPrewarm: true, AntiAliasing: AATemporal, Display: Display{200, 800, 120}})
	caps := s.r.Caps()
	t.Log(caps.String())
	p := s.p
	clouds := []Gaussian{
		{Position: mgl32.Vec3{0, 0, -3}, Scale: mgl32.Vec3{.4, .08, .1}, Color: mgl32.Vec4{1, 0, 0, 1}},
		{Position: mgl32.Vec3{0, 0, -4}, Scale: mgl32.Vec3{.4, .08, .1}, Color: mgl32.Vec4{0, 0, 1, 1}},
	}
	if err := AppendGaussians(p, clouds); err != nil {
		t.Fatal(err)
	}
	img := s.draw()
	mid, x, y := img.NRGBAAt(64, 64), img.NRGBAAt(76, 64), img.NRGBAAt(64, 76)
	t.Log("splat", mid, x, y)
	if mid.R < 240 || mid.B > 40 || x.R < 150 || y.R > 65 {
		t.Fatal("elliptical splat or ordering")
	}
	// Turn the longest axis away from the camera. The original Z scale
	// should now determine the projected width.
	p.Views[0].Lens.Cut = true
	p.Billboards = nil
	clouds[0].Rotation = mgl32.QuatRotate(math.Pi/2, mgl32.Vec3{0, 1, 0})
	if err := AppendGaussians(p, clouds[:1]); err != nil {
		t.Fatal(err)
	}
	rotated := s.draw()
	if rotated.NRGBAAt(64, 64).R < 240 || rotated.NRGBAAt(76, 64).R > 70 {
		t.Fatal("splat rotation did not project the third axis")
	}
	p.Billboards = nil
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, 4, 60, 1}), Transform: mgl32.Translate3D(0, 0, -3), Color: white}}
	p.Views[0].Lens.Cut = true
	s.draw()
	pixels, err := s.r.ReadLinearView(0)
	if err != nil {
		t.Fatal(err)
	}
	rgb := pixels[64*128+64].Vec3().Mul(80)
	t.Log("PQ roundtrip nits", rgb)
	if mgl32.Abs(rgb[0]-200) > 6 || rgb[1] < 490 || rgb[1] > 650 || mgl32.Abs(rgb[2]-800) > 9 {
		t.Fatal(rgb)
	}
	checkHDR10Capture(t, s.r)
	camera := StandardCamera()
	camera.Focus, camera.Aperture = .45, 1
	camera.Focal = 80
	if err := camera.Apply(&p.Views[0], 24, nil); err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(.15, .15, .15))
	disc := s.draw()
	camera.Iris = gfx.Iris{Blades: 5, Rotation: .75, Squeeze: 2.2, CatEye: .4}
	if err := camera.Apply(&p.Views[0], 24, nil); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(disc.Pix, s.draw().Pix) {
		t.Fatal("unchanged aperture")
	}
}

func TestSpectralReference(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 32, 32, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	p := s.p
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, .1, .05, 1}}}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{.08, 1, .2}}
	cfg := ReferenceSettings{Bounces: 2, Samples: 16, Seed: 4}
	trace := func() *ReferenceFrame {
		f, err := s.r.TraceReference(t.Context(), p, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	const center = 16*32 + 16
	rgb := trace().Pixels[center]
	cfg.Spectral = true
	pinhole := trace()
	a, b := pinhole.Pixels[center], trace().Pixels[center]
	t.Log("direct RGB and spectral", rgb.Direct, a.Direct)
	if a != b || a.Direct == rgb.Direct || !(a.Direct.Len() > 0) || a.Object != rgb.Object || a.Depth != rgb.Depth {
		t.Fatal("spectral transport")
	}
	p.Views[0].Lens.FStop = .55
	p.Views[0].Lens.FocusDistance = .15
	p.Views[0].Optics.Iris = gfx.Iris{Blades: 6, Squeeze: 1.8}
	cfg.ThinLens = true
	lens := trace()
	var diff int
	for i, px := range lens.Pixels {
		sharp := pinhole.Pixels[i]
		if px.Depth != sharp.Depth || px.Object != sharp.Object {
			t.Fatal("thin lens modified centre-ray passes")
		}
		if px.Direct.Sub(sharp.Direct).Len() > .001 {
			diff++
		}
	}
	if diff < 10 {
		t.Fatal("thin lens did not spread the silhouette", diff)
	}
	cfg.Samples = 15
	if _, err := s.r.TraceReference(t.Context(), p, cfg); err == nil {
		t.Fatal("incomplete wavelength set")
	}
}
