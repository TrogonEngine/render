package screenui

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"log/slog"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

const viewW, viewH = 61, 37 // no multiple of a bucket or of a smaller copy

// negative shows a rectangle of what is behind it with inverted colors.
const negative = `
struct Pane { rect: vec4<f32>, view: vec2<f32>, opacity: f32 }
@group(0) @binding(0) var<uniform> pane: Pane;
@group(0) @binding(1) var scene: texture_2d<f32>;
@group(0) @binding(2) var smooth_sampler: sampler;

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    let at = mix(pane.rect.xy, pane.rect.zw, vec2<f32>(f32(i & 1u), f32(i >> 1u))) / pane.view;
    return vec4<f32>(at.x * 2.0 - 1.0, 1.0 - at.y * 2.0, 0.0, 1.0);
}

@fragment
fn fs_main(@builtin(position) position: vec4<f32>) -> @location(0) vec4<f32> {
    let c = textureSampleLevel(scene, smooth_sampler, position.xy / pane.view, 0.0).rgb;
    return vec4<f32>(1.0 - c, 1.0) * pane.opacity;
}`

func pane(x0, y0, x1, y1, opacity, blur float32) Pane {
	var b []byte
	for _, v := range []float32{x0, y0, x1, y1, viewW, viewH, opacity, 0} {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return Pane{Uniforms: b, Blur: blur}
}

// picture has one color in a rectangle.
func picture(r image.Rectangle, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, viewW, viewH))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func packet(frame uint64, target gfx.ViewTarget) *gfx.FramePacket {
	return &gfx.FramePacket{Frame: frame, Sun: testscene.Sun(), Views: []gfx.View{{Width: viewW, Height: viewH, Target: target,
		View:  mgl32.LookAtV(mgl32.Vec3{3, 2, 4}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0}),
		Proj:  gfx.PerspectiveReverseZ(mgl32.DegToRad(45), float32(viewW)/viewH, .1),
		Clear: gfx.Color{R: .2, G: .1, B: .4, A: 1}}}}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(new(bytes.Buffer), nil)) }

func near(a, b uint8, by int) bool { return int(a)-int(b) <= by && int(b)-int(a) <= by }

// The frame stays as it is below the layers, also in a format that encodes
// sRGB itself, panes show what is behind them, and pictures are blended as a
// UI library does it.
func TestLayers(t *testing.T) {
	for _, format := range []gfx.TextureFormat{gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB} {
		t.Run(format.String(), func(t *testing.T) {
			backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
			if backend == "" {
				backend = gfx.BackendSoftware
			}
			dev, err := wgpu.Open(wgpu.Config{Backend: backend})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := dev.Close(); err != nil {
					t.Error(err)
				}
			}()
			r, err := render.New(dev, render.Config{ShadowSize: 64, ProbeSize: 16, TargetBucket: 32, ColorFormat: format, Logger: quiet()})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}()
			p, err := Register(r, negative)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}
			if err := p.Prewarm(format); err != nil {
				t.Fatal(err)
			}
			cube, err := r.CreateMesh(testscene.CubeMesh())
			if err != nil {
				t.Fatal(err)
			}
			frame := uint64(0)
			draw := func(layers ...Layer) *image.RGBA {
				t.Helper()
				if err := p.Show(layers); err != nil {
					t.Fatal(err)
				}
				frame++
				pk := packet(frame, gfx.TargetOffscreen)
				pk.Instances = []gfx.Instance{{Mesh: cube, Transform: mgl32.Ident4(), Color: mgl32.Vec4{.8, .5, .2, 1}}}
				if err := r.Render(pk); err != nil {
					t.Fatal(err)
				}
				img := image.NewRGBA(image.Rect(0, 0, viewW, viewH))
				if err := r.ReadView(0, img.Pix); err != nil {
					t.Fatal(err)
				}
				return img
			}
			plain := draw()
			check := func(name string, img *image.RGBA, by int, want func(x, y int, c color.RGBA) color.RGBA) {
				t.Helper()
				for y := range viewH {
					for x := range viewW {
						got, c := img.RGBAAt(x, y), want(x, y, plain.RGBAAt(x, y))
						if !near(got.R, c.R, by) || !near(got.G, c.G, by) || !near(got.B, c.B, by) || got.A != 255 {
							t.Fatalf("%s: pixel %d,%d is %v instead of %v", name, x, y, got, c)
						}
					}
				}
			}
			if plain.RGBAAt(viewW/2, viewH/2) == plain.RGBAAt(0, 0) {
				t.Fatal("the scene has no cube")
			}

			green := color.RGBA{0, 128, 0, 128}
			box, glass := image.Rect(5, 4, 30, 20), image.Rect(20, 10, 50, 30)
			over := func(c, top color.RGBA, opacity float64) color.RGBA {
				mix := func(a, b uint8) uint8 {
					return uint8(float64(b)*opacity + float64(a)*(1-float64(top.A)/255*opacity) + .5)
				}
				return color.RGBA{mix(c.R, top.R), mix(c.G, top.G), mix(c.B, top.B), 255}
			}
			invert := func(c color.RGBA) color.RGBA { return color.RGBA{255 - c.R, 255 - c.G, 255 - c.B, 255} }
			in := func(r image.Rectangle, x, y int) bool { return image.Pt(x, y).In(r) }

			a := Layer{Image: picture(box, green), Opacity: 1}
			check("a picture", draw(a), 2, func(x, y int, c color.RGBA) color.RGBA {
				if in(box, x, y) {
					return over(c, green, 1)
				}
				return c
			})
			a.Opacity = .5
			check("half of a picture", draw(a), 2, func(x, y int, c color.RGBA) color.RGBA {
				if in(box, x, y) {
					return over(c, green, .5)
				}
				return c
			})
			// The glass of the second layer shows the first one, and its own
			// picture is on top.
			a.Opacity = 1
			top := image.Rect(40, 20, 55, 35)
			b := Layer{Image: picture(top, green), Opacity: 1, Panes: []Pane{pane(20, 10, 50, 30, 1, 0)}}
			check("glass", draw(a, b), 3, func(x, y int, c color.RGBA) color.RGBA {
				if in(box, x, y) {
					c = over(c, green, 1)
				}
				if in(glass, x, y) {
					c = invert(c)
				}
				if in(top, x, y) {
					c = over(c, green, 1)
				}
				return c
			})
			check("no layers", draw(), 0, func(_, _ int, c color.RGBA) color.RGBA { return c })

			// Glass with a wide blur has a smaller copy of all of the frame.
			red := color.RGBA{200, 0, 0, 255}
			full := Layer{Image: picture(image.Rect(0, 0, viewW, viewH), red), Opacity: 1}
			check("a smaller copy", draw(full, Layer{Panes: []Pane{pane(0, 0, viewW, viewH, 1, 20)}}), 2, func(_, _ int, _ color.RGBA) color.RGBA { return invert(red) })
			if len(p.copies) != 4 {
				t.Errorf("there are %d copies", len(p.copies))
			}

			// A picture is uploaded if it is another one, or said to be changed.
			img := a.Image
			draw(Layer{Image: img, Opacity: 1})
			copy(img.Pix, picture(image.Rect(0, 0, viewW, viewH), red).Pix)
			check("not uploaded", draw(Layer{Image: img, Opacity: 1}), 2, func(x, y int, c color.RGBA) color.RGBA {
				if in(box, x, y) {
					return over(c, green, 1)
				}
				return c
			})
			check("uploaded", draw(Layer{Image: img, Opacity: 1, Changed: true}), 2, func(_, _ int, _ color.RGBA) color.RGBA { return red })
		})
	}
}

// On a window: objects are made once, a new size replaces them, and Close
// frees all.
func TestObjects(t *testing.T) {
	dev := null.New(null.Config{SurfaceWidth: 640, SurfaceHeight: 360})
	r, err := render.New(dev, render.Config{Logger: quiet(), NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Register(r, negative)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(dev.SurfaceFormat()); err != nil {
		t.Fatal(err)
	}
	if err := p.Prewarm(dev.SurfaceFormat()); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	layers := []Layer{{Image: img, Opacity: 1}, {Image: image.NewRGBA(img.Rect), Opacity: 1, Panes: []Pane{pane(0, 0, 9, 9, 1, 0), pane(9, 9, 20, 20, 1, 8)}}}
	frame := uint64(0)
	draw := func(layers []Layer) {
		t.Helper()
		if err := p.Show(layers); err != nil {
			t.Fatal(err)
		}
		frame++
		if err := r.Render(packet(frame, gfx.TargetSurface)); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		draw(layers)
	}
	before := dev.Counts().Creates
	for range 5 {
		draw(layers)
	}
	if after := dev.Counts().Creates; after != before {
		t.Errorf("a frame without changes makes %v objects more than %v", after, before)
	}
	if n := r.Pipelines().Stats().InFrame; n != 0 {
		t.Errorf("%d pipelines were built in a frame", n)
	}
	dev.SetSurfaceSize(1280, 720)
	draw(layers)
	if p.w != 1280 || p.h != 720 {
		t.Errorf("the targets are %d by %d", p.w, p.h)
	}
	draw(nil)
	if len(p.layers) != 0 {
		t.Error("closed screens keep their pictures")
	}
	p.Close()
	draw(nil)
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	if err := dev.Close(); err != nil {
		t.Error(err)
	}
}

func TestMistakes(t *testing.T) {
	dev := null.New(null.Config{})
	defer dev.Close()
	r, err := render.New(dev, render.Config{Logger: quiet(), NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	p, err := Register(r, "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	good := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for name, l := range map[string]Layer{
		"an empty picture":    {Image: image.NewRGBA(image.Rectangle{})},
		"a part of a picture": {Image: good.SubImage(image.Rect(2, 2, 5, 5)).(*image.RGBA)},
		"no shader":           {Image: good, Panes: []Pane{pane(0, 0, 1, 1, 1, 0)}},
	} {
		if p.Show([]Layer{l}) == nil {
			t.Errorf("%s is taken", name)
		}
	}
	p.glass = true
	for _, n := range []int{0, UniformSize + 1} {
		if p.Show([]Layer{{Panes: []Pane{{Uniforms: make([]byte, n)}}}}) == nil {
			t.Errorf("%d bytes of uniforms are taken", n)
		}
	}
}

func TestLevel(t *testing.T) {
	for blur, want := range map[float32]int{0: 0, 1: 0, 2: 0, 4: 1, 8: 2, 15: 3, 60: 5, 1e9: 5, float32(math.NaN()): 0} {
		if got := (&Pane{Blur: blur}).level(); got != want {
			t.Errorf("a blur of %v has level %d instead of %d", blur, got, want)
		}
	}
}
