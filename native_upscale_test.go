//go:build !nullbackend

package render

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestNativeSuperResolution(t *testing.T) {
	for _, name := range []string{"DLSS", "XESS", "METALFX"} {
		t.Run(name, func(t *testing.T) {
			path := os.Getenv("TROGON_" + name)
			if testing.Short() || path == "" {
				t.Skip("set TROGON_" + name + " to a trusted bridge")
			}
			release := func() {}
			if name == "XESS" {
				var err error
				release, err = PrepareXeSS(path)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			const w, h = 640, 384
			s := newStage(t, w, h, Config{AntiAliasing: AATemporal, ResolutionScale: .5, DisableRayTracing: true, NoBackgroundPrewarm: true})
			release()
			r, p := s.r, s.p
			caps := r.Caps()
			t.Log(caps.String())
			install := map[string]func(string) error{"DLSS": r.SetDLSS, "XESS": r.SetXeSS, "METALFX": r.SetMetalFX}[name]
			if err := install(path); err != nil {
				t.Fatal(err)
			}
			p.Elapsed = 1.0 / 60
			p.Instances = []gfx.Instance{{MotionID: 1, Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, .04, .01, 1}), Transform: mgl32.Translate3D(-.8, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}
			a := s.draw()
			for range 8 {
				p.Frame++
				p.Instances[0].Transform[12] += .2
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
			}
			b := s.read()
			t.Log("start and end pixels", a.NRGBAAt(250, 192), b.NRGBAAt(390, 192))
			if a.NRGBAAt(250, 192).R < 190 || b.NRGBAAt(390, 192).R < 190 || bytes.Equal(a.Pix, b.Pix) || r.fidelity.views[0].f.Reset != 0 {
				t.Fatal("motion or reconstruction")
			}
			p.Frame++
			p.Views[0].Lens.Cut = true
			s.draw()
			if r.fidelity.views[0].f.Reset != 1 {
				t.Fatal("cut")
			}
			p.Views[0].Lens.Cut = false
			if err := r.SetResolutionScale(.75); err != nil {
				t.Fatal(err)
			}
			p.Frame++
			s.draw()
			if r.fidelity.views[0].f.Width != 480 {
				t.Fatal("resize")
			}
			if caps.Backend == gfx.BackendVulkan {
				// A second history on the same device, with different extent
				// and display range. Its red face should reach paper white.
				const format = gfx.FormatRGB10A2Unorm
				tex, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "HDR10 test", Width: 96, Height: 96, Format: format, Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc})
				if err != nil {
					t.Fatal(err)
				}
				defer r.Defer(tex.Resource())
				r.surf = hdrTestSurface{r.dev, tex, format}
				if err := r.PrewarmBuiltins(format); err != nil {
					t.Fatal(err)
				}
				v := p.Views[0]
				v.Target, v.Width, v.Height = gfx.TargetSurface, 96, 96
				v.Proj = gfx.PerspectiveReverseZ(1, 1, .1)
				p.Views = append(p.Views, v)
				p.Instances[0].Transform = mgl32.Translate3D(0, 0, -4)
				p.Frame++
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
				pixels := make([]byte, 96*96*4)
				if err := r.dev.ReadTextureRegion(tex, 96, 96, pixels); err != nil {
					t.Fatal(err)
				}
				red := decodeHDR10(binary.LittleEndian.Uint32(pixels[4*(48*96+48):]))[0] * 80
				t.Log("second view, HDR10 red in nits", red)
				if mgl32.Abs(red-r.cfg.Display.PaperWhite) > 10 || r.fidelity.views[1].f.Reset != 1 || r.fidelity.views[0].f.Reset != 0 {
					t.Fatal("independent HDR view")
				}
				p.Views = p.Views[:1]
			}
			if err := r.SetTemporalAdapter(nil); err != nil {
				t.Fatal(err)
			}
			p.Frame++
			s.draw()
		})
	}
}
