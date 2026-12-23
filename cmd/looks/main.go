// Command looks moves a camera through two post-process volumes.
// Left/right dolly between looks, Space compares with the original.
// Use -out to render reference PNGs without a window.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/platform"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
	"github.com/trogonengine/render/window"
)

type vec = mgl32.Vec3

var looks = []render.PostProcessVolume{
	{Center: vec{-3, 2, 9}, HalfExtents: vec{1, 3, 2}, Weight: 1, BlendRadius: 2,
		Look: render.PostProcess{Warmth: -.95, ExposureEV: -.45, Tint: .1, Saturation: -.3, Contrast: .4, Shadows: vec{-.5, .12, .7}, Midtones: vec{-.25, .08, .26}, Sharpen: .45}},
	{Center: vec{3, 2, 9}, Radius: 1, Weight: 1, BlendRadius: 2,
		Look: render.PostProcess{Warmth: .92, ExposureEV: .35, Contrast: .25, Tint: .18, Shadows: vec{.3, -.12, -.22}, Highlights: vec{.25, .08, -.2}, Sharpen: .3, Aberration: 1.5}},
}

type hall struct {
	core.BasePlugin
	objects      []gfx.Instance
	x            float32
	bypass       bool
	scRGB, hdr10 bool
	frames       uint64
	err          error
}

func (s *hall) build(r *render.Renderer) error {
	m, err := testscene.Upload(r)
	if err != nil {
		return err
	}
	brass, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "brass", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, .56, .18, 1}, Roughness: .23, Metallic: .85}})
	if err != nil {
		return err
	}
	glow, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "opal", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Emissive: vec{2, 1.35, .65}, Roughness: .2}})
	if err != nil {
		return err
	}
	white, stone, slate := vec{1, 1, 1}, vec{.54, .47, .43}, vec{.065, .10, .14}
	add := func(mesh gfx.MeshID, mat gfx.MaterialID, color vec, pos, size vec, angle float32) {
		tr := mgl32.Translate3D(pos[0], pos[1], pos[2]).Mul4(mgl32.HomogRotate3DZ(angle)).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))
		s.objects = append(s.objects, gfx.Instance{Mesh: mesh, Material: mat, Transform: tr, Color: color.Vec4(1)})
	}
	// Repeated arches frame the same subject from either end of the dolly.
	for row := -7; row <= 5; row++ {
		for col := -4; col <= 4; col++ {
			add(m.Cube, 0, slate.Mul(1+.13*float32((row+col+12)%2)), vec{2 * float32(col), -.1, 2 * float32(row)}, vec{.99, .1, .99}, 0)
		}
	}
	for i := range 6 {
		z := float32(6 - 4*i)
		for _, side := range []float32{-1, 1} {
			x := side * 4
			add(m.Cube, 0, stone, vec{x, 1.4, z}, vec{.37, 1.4, .49}, 0)
			add(m.Cube, brass, white, vec{x, 2.78, z}, vec{.46, .08, .55}, 0)
			add(m.Cube, 0, stone, vec{x, .24, z}, vec{.52, .24, .65}, 0)
			add(m.Cube, glow, white, vec{x, 1.6, z + .5}, vec{.035, .7, .015}, 0)
		}
		for j := range 24 {
			a := (float64(j) + .5) * math.Pi / 24
			add(m.Cube, 0, stone, vec{4 * float32(math.Cos(a)), 2.8 + 4*float32(math.Sin(a)), z}, vec{.38, .288, .49}, float32(a))
		}
	}
	for i := range 3 {
		w := 1.74 - .24*float32(i)
		add(m.Cube, 0, stone, vec{0, .13 + .26*float32(i), 0}, vec{w, .13, w}, 0)
	}
	add(m.Sphere, brass, white, vec{0, 2.25, 0}, vec{1, 1, 1}, 0)
	for j := range 72 {
		a := float64(j) * 2 * math.Pi / 72
		add(m.Cube, glow, white, vec{1.38 * float32(math.Cos(a)), 2.25 + 1.38*float32(math.Sin(a)), -.42}, vec{.022, .057, .022}, float32(a))
	}
	return r.SetPostProcess(render.PostProcess{}, looks...)
}

func (s *hall) frame(p *gfx.FramePacket, w, h uint32, target gfx.ViewTarget) {
	eye := vec{s.x, 2, 9}
	p.Views = append(p.Views, gfx.View{Target: target, Width: w, Height: h, View: mgl32.LookAtV(eye, vec{0, 2.25, 0}, vec{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(.86, float32(w)/float32(h), .1), Lens: gfx.Lens{Vignette: .5}})
	p.Instances = append(p.Instances, s.objects...)
	p.Sun = gfx.DirectionalLight{Direction: vec{.8, -.6, -.35}, Color: vec{2.4, 2.05, 1.68}, Shadows: true, Ambient: .12}
	p.Environment = gfx.Environment{Sky: gfx.Sky{Zenith: vec{.065, .17, .33}, Horizon: vec{.92, .77, .61}, Ground: vec{.12, .09, .09}}, Bloom: .09}
	p.Fog = gfx.Fog{Color: vec{.45, .5, .61}, Density: .018, Falloff: .18, Sun: .25}
}

func (*hall) ID() string { return "looks" }
func (*hall) Requires() []core.Capability {
	return []core.Capability{gfx.CapRenderer, platform.CapWindow}
}
func (s *hall) Init(app *core.App) error {
	r := app.MustResource[gfx.Renderer]().(*render.Renderer)
	if err := s.build(r); err != nil {
		return err
	}
	format := app.MustResource[gfx.Device]().(gfx.SurfaceDevice).SurfaceFormat()
	if s.scRGB || s.hdr10 {
		want := gfx.FormatRGBA16Float
		if s.hdr10 {
			want = gfx.FormatRGB10A2Unorm
		}
		caps := r.Caps()
		if format != want || caps.Backend != gfx.BackendVulkan || (caps.DeviceType != gfx.DeviceIntegratedGPU && caps.DeviceType != gfx.DeviceDiscreteGPU) {
			return fmt.Errorf("expected a physical Vulkan HDR target, got %s format %v", caps.String(), format)
		}
		fmt.Println(caps.String(), format)
	}
	return r.PrewarmBuiltins(format)
}
func (s *hall) Build(app *core.App) error {
	if err := app.AddSystem(core.FixedUpdate, core.System{Name: "looks.dolly", ReadsRes: core.Types(core.T[*core.InputSnapshot]()), WritesRes: core.Types(core.T[gfx.Renderer]()), Run: func(ctx *core.SystemCtx) {
		input := ctx.MustResource[*core.InputSnapshot]()
		if input.Down(core.DeviceKeyboard, uint16(platform.KeyLeft)) {
			s.x = max(-3, s.x-.05)
		}
		if input.Down(core.DeviceKeyboard, uint16(platform.KeyRight)) {
			s.x = min(3, s.x+.05)
		}
		if input.Pressed(core.DeviceKeyboard, uint16(platform.KeySpace)) {
			s.bypass = !s.bypass
			volumes := looks
			if s.bypass {
				volumes = nil
			}
			s.err = ctx.MustResource[gfx.Renderer]().(*render.Renderer).SetPostProcess(render.PostProcess{}, volumes...)
			if s.err != nil {
				app.RequestQuit()
			}
		}
	}}); err != nil {
		return err
	}
	return app.AddSystem(core.PostUpdate, core.System{Name: "looks.extract", Before: []string{render.SystemPublish}, ReadsRes: core.Types(core.T[platform.Window](), core.T[gfx.Renderer]()), WritesRes: core.Types(core.T[*gfx.Packets]()), Run: func(ctx *core.SystemCtx) {
		if s.scRGB || s.hdr10 {
			s.frames = ctx.MustResource[gfx.Renderer]().(*render.Renderer).Stats().SurfaceFrames
		}
		pk := ctx.MustResource[*gfx.Packets]()
		w, h := ctx.MustResource[platform.Window]().FramebufferSize()
		if pk.Extract(ctx.Time()) && w > 0 && h > 0 {
			s.frame(pk.Back(), uint32(w), uint32(h), gfx.TargetSurface)
		}
	}})
}

func capture(dir string, cfg render.Config) (err error) {
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	r, err := render.New(dev, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	s := hall{}
	if err = s.build(r); err != nil {
		return err
	}
	if err = r.PrewarmBuiltins(); err != nil {
		return err
	}
	const w, h = 960, 540
	var p gfx.FramePacket
	s.frame(&p, w, h, gfx.TargetOffscreen)
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Fix the camera and lighting so only the grade changes between stills.
	for i, name := range []string{"neutral", "cool", "warm"} {
		var look render.PostProcess
		if i > 0 {
			look = looks[i-1].Look
		}
		if err = r.SetPostProcess(look); err != nil {
			return err
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			if err = r.Render(&p); err != nil {
				return err
			}
			if !r.Settled(0).Incomplete {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("pipelines did not settle for %s", name)
			}
			time.Sleep(time.Millisecond)
		}
		if err = r.ReadView(0, img.Pix); err != nil {
			return err
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			return err
		}
		if err = errors.Join(png.Encode(f, img), f.Close()); err != nil {
			return err
		}
		if cfg.ColorFormat == gfx.FormatRGB10A2Unorm {
			hdr, err := os.Create(filepath.Join(dir, name+".hdr.png"))
			if err != nil {
				return err
			}
			if err := errors.Join(r.WriteHDR10PNG(0, hdr), hdr.Close()); err != nil {
				return err
			}
		}
	}
	return nil
}

func run() error {
	out := flag.String("out", "", "directory for three fixed-camera PNGs and, with -hdr10, matching PQ captures")
	duration := flag.Duration("duration", 0, "close the window after this duration")
	pq := flag.Bool("hdr10", false, "require Vulkan HDR10 output")
	hdr := flag.Bool("scrgb", false, "require Vulkan linear scRGB output")
	white := flag.Float64("white", 203, "paper white in nits")
	peak := flag.Float64("peak", 1000, "display peak in nits")
	ui := flag.Float64("ui", 160, "overlay white in nits")
	tone := flag.String("tone", string(render.ToneACES), "tone curve, aces or agx")
	flag.Parse()
	if *pq && *hdr {
		return fmt.Errorf("select either -hdr10 or -scrgb")
	}
	cfg := render.Config{AntiAliasing: render.AAFXAA, ShadowSize: 1024, ProbeSize: 64}
	cfg.ToneCurve = render.ToneCurve(*tone)
	cfg.Display = render.Display{PaperWhite: float32(*white), Peak: float32(*peak), UI: float32(*ui)}
	if *out != "" {
		if *hdr {
			cfg.ColorFormat = gfx.FormatRGBA16Float
		} else if *pq {
			cfg.ColorFormat = gfx.FormatRGB10A2Unorm
		}
		return capture(*out, cfg)
	}
	win := window.New(window.Config{ScRGB: *hdr, HDR10: *pq, Title: "Trogon   /   Left and Right move   /   Space compares", Width: 1120, Height: 630})
	s := &hall{x: -3, scRGB: *hdr, hdr10: *pq}
	draw := render.NewPlugin(cfg)
	app := core.NewApp(win, wgpu.NewPlugin(wgpu.Config{}), draw, s)
	if *duration > 0 {
		time.AfterFunc(*duration, app.RequestQuit)
	}
	if err := errors.Join(win.Drive(context.Background(), app), s.err, draw.Err()); err != nil {
		return err
	}
	if *hdr || *pq {
		if s.frames == 0 {
			return fmt.Errorf("no HDR surface frames submitted")
		}
		fmt.Printf("HDR surface frames %d, paper white %.1f, peak %.1f, UI %.1f nits\n", s.frames, *white, *peak, *ui)
	}
	return nil
}

func main() {
	runtime.LockOSThread()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
