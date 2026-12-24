package render

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

// lookModes are the ways a view reaches its output. The software backend has
// no multisampling.
func lookModes() map[string]Config {
	m := map[string]Config{
		"off": {AntiAliasing: AAOff}, "fxaa": {AntiAliasing: AAFXAA}, "spatial": {AntiAliasing: AASpatial}, "taa": {AntiAliasing: AATemporal},
		"scaled": {AntiAliasing: AAFXAA, ResolutionScale: .75}, "taa scaled": {AntiAliasing: AATemporal, ResolutionScale: .5},
		"fsr": {AntiAliasing: AASpatial, Upscaler: UpscaleFSR1, ResolutionScale: .75}, "supersampled": {AntiAliasing: AAOff, ResolutionScale: 2},
	}
	if os.Getenv("GOD3_GFX_BACKEND") == "vulkan" {
		m["msaa"] = Config{AntiAliasing: AAMSAA4x}
		m["msaa air"] = Config{AntiAliasing: AAMSAA4x, SampleAtmosphere: true}
		m["quality"] = Config{AntiAliasing: AAQuality}
		m["quality air"] = Config{AntiAliasing: AAQuality, SampleAtmosphere: true}
		m["taa4x"] = Config{AntiAliasing: AATemporal4x}
	}
	return m
}

func toSRGB(c mgl32.Vec3) mgl32.Vec3 {
	for i, x := range c {
		if x <= .0031308 {
			c[i] = x * 12.92
		} else {
			c[i] = float32(1.055*math.Pow(float64(x), 1/2.4) - .055)
		}
	}
	return c
}

func rgbOf(c color.NRGBA) mgl32.Vec3 {
	return mgl32.Vec3{float32(c.R), float32(c.G), float32(c.B)}.Mul(1. / 255)
}

// patches are unlit squares in a row, at a distance of 4.
func (s *stage) patches(colors ...mgl32.Vec3) {
	mesh, white := s.mesh(testscene.CubeMesh()), s.unlit(mgl32.Vec4{1, 1, 1, 1})
	s.p.Instances = s.p.Instances[:0]
	half := float32(s.w) / float32(s.h) * 4 / s.p.Views[0].Proj[5]
	each := 2 * half / float32(len(colors))
	for i, c := range colors {
		s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: mesh, Material: white, Color: c.Vec4(1),
			Transform: mgl32.Translate3D(-half+each*(float32(i)+.5), 0, -4).Mul4(mgl32.Scale3D(each/2, 20, .01))})
	}
}

// film is a table that no matrix or curve can stand in for: it swaps red and
// blue in bright colours only.
func film(size int) *gfx.ColorTable {
	t := &gfx.ColorTable{Size: size, Max: mgl32.Vec3{1, 1, 1}}
	for b := range size {
		for g := range size {
			for r := range size {
				c := mgl32.Vec3{float32(r), float32(g), float32(b)}.Mul(1 / float32(size-1))
				w := min(max(max(c[0], c[1], c[2])*2-.6, 0), 1)
				t.Cube = append(t.Cube, mgl32.Vec3{c[0] + (c[2]-c[0])*w, .1 + .8*c[1], c[2] + (c[0]-c[2])*w})
			}
		}
	}
	return t
}

func TestColorTablesImage(t *testing.T) {
	sideBySide(t)
	const w, h = 96, 32
	colors := []mgl32.Vec3{{.02, .05, .11}, {.9, .3, .05}, {.18, .18, .18}, {.05, .2, 1.6}, {.4, .02, .3}, {4, 3, .2}}
	a, b := film(17), film(5)
	a.Curve, a.CurveMax = []mgl32.Vec3{{0, 0, 0}, {.4, .5, .6}, {1, 1, 1}}, mgl32.Vec3{1, 1, 1}
	b.Min, b.Max = mgl32.Vec3{-.5, -.5, -.5}, mgl32.Vec3{1.5, 1.5, 1.5}
	for name, cfg := range lookModes() {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, w, h, cfg)
			s.patches(colors...)
			plain := s.draw()
			// Temporal modes move the edges by a part of a pixel each frame.
			same := func(a, b *image.NRGBA) bool {
				if s.r.temporal() {
					in := image.Rect(2, 2, 14, h-2)
					return meanOf(a, in).Sub(meanOf(b, in)).Len() < .002
				}
				return bytes.Equal(a.Pix, b.Pix)
			}
			if s.r.cache.programs[lookShader].variants != nil && len(s.r.cache.programs[lookShader].variants) > 0 {
				t.Fatal("built the look's tone mapper without a look")
			}
			look := PostProcess{Tables: gfx.TableMixes{{Table: gfx.ColorTableOf("a"), Weight: .5}, {Table: gfx.ColorTableOf("b"), Weight: .3}}}
			if err := s.r.SetPostProcess(look); err != nil {
				t.Fatal(err)
			}
			if !same(s.draw(), plain) {
				t.Fatal("tables that the renderer does not have changed the picture")
			}
			for name, table := range map[string]*gfx.ColorTable{"a": a, "b": b} {
				if err := s.r.SetColorTable(name, table); err != nil {
					t.Fatal(err)
				}
			}
			img := s.draw()
			for i := range colors {
				x, y := (2*i+1)*w/len(colors)/2, h/2
				c := rgbOf(plain.NRGBAAt(x, y))
				clip := func(v mgl32.Vec3) mgl32.Vec3 {
					for i := range v {
						v[i] = min(max(v[i], 0), 1)
					}
					return v
				}
				want := c.Mul(.2).Add(clip(a.Look(c)).Mul(.5)).Add(clip(b.Look(c)).Mul(.3))
				if got := rgbOf(img.NRGBAAt(x, y)); got.Sub(want).Len() > .012 {
					t.Errorf("colour %d: %v became %v, want %v", i, c, got, want)
				}
			}
			if err := s.r.SetColorTable("a", nil); err != nil {
				t.Fatal(err)
			}
			if err := s.r.SetColorTable("b", nil); err != nil {
				t.Fatal(err)
			}
			if !same(s.draw(), plain) || s.r.look.tables.buffer != 0 {
				t.Fatal("removing the tables did not bring back the picture")
			}
		})
	}
}

// Under HDR paper white and below keep the look of the SDR picture, and what is
// brighter keeps its brightness and follows the table's hue.
func TestColorTablesHDR(t *testing.T) {
	const w, h = 64, 32
	for _, format := range []gfx.TextureFormat{gfx.FormatRGBA16Float, gfx.FormatRGB10A2Unorm} {
		s := newStage(t, w, h, Config{ColorFormat: format, Display: Display{200, 1000, 200}})
		s.patches(mgl32.Vec3{.1, .1, .1}, mgl32.Vec3{12, .5, .1})
		at := func() (dark, bright mgl32.Vec3) {
			s.draw()
			v, err := s.r.ReadLinearView(0)
			if err != nil {
				t.Skip(err)
			}
			return v[h/2*w+w/4].Vec3(), v[h/2*w+w*3/4].Vec3()
		}
		dark, bright := at()
		grey := &gfx.ColorTable{Size: 2, Max: mgl32.Vec3{1, 1, 1}}
		for i := range 8 {
			y := .3*float32(i&1) + .6*float32(i>>1&1) + .1*float32(i>>2)
			grey.Cube = append(grey.Cube, mgl32.Vec3{y, y, y})
		}
		if err := s.r.SetColorTable("grey", grey); err != nil {
			t.Fatal(err)
		}
		if err := s.r.SetPostProcess(PostProcess{Tables: gfx.TableMixes{{Table: gfx.ColorTableOf("grey"), Weight: 1}}}); err != nil {
			t.Fatal(err)
		}
		dark2, bright2 := at()
		if dark2.Sub(dark).Len() > .02*dark.Len() {
			t.Errorf("%v: grey went from %v to %v", format, dark, dark2)
		}
		if spread := max(bright2[0], bright2[1], bright2[2]) - min(bright2[0], bright2[1], bright2[2]); spread > .05*bright2[0] || bright2[0] > bright[0] || bright2[0] < .02*bright[0] {
			t.Errorf("%v: the light went from %v to %v", format, bright, bright2)
		}
	}
}

func TestColorTableLimits(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if r.SetColorTable("", film(2)) == nil || r.SetColorTable("x", &gfx.ColorTable{}) == nil {
		t.Error("accepted a bad table")
	}
	big := film(145)
	big.Curve, big.CurveMax = make([]mgl32.Vec3, 5000), mgl32.Vec3{1, 1, 1}
	for i := range big.Curve {
		big.Curve[i] = mgl32.Vec3{1, 1, 1}.Mul(float32(i) / 4999)
	}
	if err := r.SetColorTable("big", big); err != nil {
		t.Fatal(err)
	}
	kept := r.look.tables.list[gfx.ColorTableOf("big")]
	c := mgl32.Vec3{.3, .8, .6}
	if kept.Size != maxCubeSide || len(kept.Curve) != maxCurve || kept.Look(c).Sub(big.Look(c)).Len() > .002 {
		t.Error("resampling", kept.Size, len(kept.Curve), kept.Look(c), big.Look(c))
	}
	before := r.look.tables.buffer
	var err error
	for i := 0; i < 16 && err == nil; i++ {
		err = r.SetColorTable(fmt.Sprint(i), big)
	}
	if err == nil {
		t.Error("tables without end")
	}
	if before == 0 || r.look.tables.buffer == 0 {
		t.Error("a table too many took the others away")
	}
	// Volumes in a packet blend in too, and a bad one is refused.
	p := packet(nil, 0)
	p.PostVolumes = []gfx.PostProcessVolume{{Radius: 1e6, Weight: 1, Priority: 3, Look: PostProcess{Warmth: 1}},
		{Radius: 1e6, Weight: 1, Look: PostProcess{Warmth: -1}}}
	if err := r.Render(p); err != nil || r.frame.Balance[0] != 1.35 {
		t.Error("packet volumes", err, r.frame.Balance)
	}
	p.PostVolumes[0].Weight = 2
	if r.Render(p) == nil {
		t.Error("drew an invalid volume")
	}
}

func meanOf(img *image.NRGBA, area image.Rectangle) (sum mgl32.Vec3) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			sum = sum.Add(rgbOf(img.NRGBAAt(x, y)))
		}
	}
	return sum.Mul(1 / float32(area.Dx()*area.Dy()))
}
