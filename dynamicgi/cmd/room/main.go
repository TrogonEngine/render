// Command room renders three fixed-camera views of a white receiver lit
// by a moving white lamp. It never opens a window. Use -gi automatic
// for renderer-managed GI on the host's primary backend, or set
// GOD3_GFX_BACKEND to select vulkan, dx12 or metal explicitly.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/dynamicgi"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

type vec = mgl32.Vec3

// Use the same light for the stills and sweep. Keep its entire path
// outside the sphere, with enough reach for the floor and back wall.
func lampAt(x float32) gfx.Light {
	return gfx.Light{Position: vec{x, 2.7, 1.55}, Intensity: 4, Color: vec{1, 1, 1}, Range: 5.25, Shadows: true, Radius: .09}
}

type roomOptions struct {
	direct   bool
	rays, gi string
	bounces  int
	report   *lightingReport
}

func (o roomOptions) open(backend gfx.Backend) (*wgpu.Device, error) {
	if o.rays != "off" && o.rays != "compute" && o.rays != "hardware" {
		return nil, fmt.Errorf("invalid -rays value %q", o.rays)
	}
	if o.gi != "auto" && o.gi != "proxy" && o.gi != "cpu" && o.gi != "gpu" && o.gi != "automatic" {
		return nil, fmt.Errorf("invalid -gi value %q", o.gi)
	}
	if o.gi == "automatic" && (!o.direct || o.report != nil) {
		return nil, fmt.Errorf("-gi automatic renders combined lighting only, use -gi gpu for -report or -direct=false")
	}
	if o.gi == "automatic" && (o.bounces < 1 || o.bounces > 8) {
		return nil, fmt.Errorf("-gi automatic requires 1 to 8 bounces")
	}
	// Only auto, cpu and proxy can use a software device. Leave the
	// per-pass compute limits to dynamicgi, which checks the granted limits.
	if o.gi == "automatic" || o.gi == "gpu" {
		if backend == "" {
			backend = wgpu.PrimaryBackend()
		}
		if !backend.DesktopCompute() {
			return nil, fmt.Errorf("-gi %s requires Vulkan, DX12 or Metal, got %q", o.gi, backend)
		}
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: backend != ""})
	if err != nil {
		return nil, err
	}
	if got := dev.Caps().Backend; backend != "" && got != backend {
		return nil, errors.Join(fmt.Errorf("requested %s backend, got %s", backend, got), dev.Close())
	}
	return dev, nil
}

func (o roomOptions) capture(dev *wgpu.Device, width uint32, emit func(string, *image.NRGBA) error) (err error) {
	gi, rays, bounces, direct, report := o.gi, o.rays, o.bounces, o.direct, o.report
	if gi == "auto" {
		gi = "cpu"
		if dev.Caps().Backend.DesktopCompute() {
			gi = "gpu"
		}
	}
	if report != nil {
		report.GI = gi
		report.Bounces = bounces
	}
	cfg := render.Config{HardwareRayQueries: rays == "hardware", AntiAliasing: render.AAFXAA, ShadowSize: 1024, ProbeSize: 16}
	if gi == "automatic" {
		// Spread this room's high-density grid over multiple frames per still.
		cfg.DynamicGI = render.GIConfig{Enabled: true, Quality: "high", Rays: 128, Bounces: bounces, ProbeBudget: 320}
	}
	r, err := render.New(dev, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	var mesh testscene.Meshes
	cube, sphere := testscene.CubeMesh(), testscene.SphereMesh(24, 32)
	if mesh.Cube, err = r.CreateMesh(cube); err != nil {
		return err
	}
	if mesh.Sphere, err = r.CreateMesh(sphere); err != nil {
		return err
	}
	src := dynamicgi.Sources{Meshes: map[gfx.MeshID]*gfx.MeshData{mesh.Cube: cube, mesh.Sphere: sphere}}
	volume := gfx.IrradianceVolume{
		Min: vec{-2.65, .05, -2.45}, Max: vec{2.65, 3.95, 2.5}, Res: [3]int{11, 7, 9},
	}
	var grid *dynamicgi.Grid
	var scene *dynamicgi.Scene
	switch gi {
	case "proxy":
		grid, err = dynamicgi.New(volume, 768)
	case "automatic":
		// Supply room bounds and a valid, unlit fallback. Render owns the
		// probe grid and the scene built from the meshes uploaded above.
		volume.SH = make([][4][3]float32, volume.Res[0]*volume.Res[1]*volume.Res[2])
	default:
		scene, err = dynamicgi.NewScene(volume, 128, bounces)
		if err == nil {
			defer func() { err = errors.Join(err, scene.Close()) }()
		}
	}
	if err != nil {
		return err
	}
	h := width * 3 / 4
	var p gfx.FramePacket
	p.Views = []gfx.View{{Target: gfx.TargetOffscreen, Width: width, Height: h, View: mgl32.LookAtV(vec{0, 1.9, 6.2}, vec{0, 1.6, 0}, vec{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(.84, float32(width)/float32(h), .1)}}
	p.Environment = gfx.Environment{NoBloom: true, RayTracing: rays != "off"}
	box := func(center, half, albedo vec) {
		tr := mgl32.Translate3D(center[0], center[1], center[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh.Cube, Transform: tr, Color: albedo.Vec4(1)})
	}
	white := vec{.88, .88, .88}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh.Sphere, Transform: mgl32.Translate3D(0, 1.36, 0), Color: white.Vec4(1)})
	box(vec{0, .14, 0}, vec{1.04, .14, 1.04}, white)
	box(vec{0, .32, 0}, vec{.94, .04, .94}, vec{.42, .42, .42})
	var walls []dynamicgi.Surface
	if grid != nil {
		walls = []dynamicgi.Surface{
			{Center: vec{0, 1.36, 0}, Radius: 1, Albedo: white},
			{Center: vec{0, .36, 0}, U: vec{.94, 0, 0}, V: vec{0, 0, .94}, Albedo: vec{.42, .42, .42}},
		}
	}
	// Each wall's interior plane is also a two-sided light transport proxy.
	wall := func(center, u, v, color vec) {
		if grid != nil {
			walls = append(walls, dynamicgi.Surface{Center: center, U: u, V: v, Albedo: color})
		}
		offset := u.Cross(v).Normalize().Mul(.025)
		if offset.Dot(center.Sub(vec{0, 2, 0})) < 0 {
			offset = offset.Mul(-1)
		}
		size := u.Add(v)
		for k := range size {
			if size[k] == 0 {
				size[k] = .025
			}
		}
		box(center.Add(offset), size, color)
	}
	up := vec{0, 2, 0}
	side := vec{2.75, 0, 0}
	back := vec{0, 0, 2.5}
	wall(vec{-2.75, 2, 0}, up, back, vec{.95, .075, .025})
	wall(vec{2.75, 2, 0}, up, back, vec{.045, .24, .92})
	wall(vec{0, 2, -2.5}, up, side, white)
	wall(vec{}, side, back, white)
	wall(vec{0, 4, 0}, side, back, white)

	type shot struct {
		name string
		x    float32
	}
	shots := []shot{{"left", -1.9}, {"right", 1.9}, {"blocked", 1.9}}
	var passes []render.PassSample
	if report != nil {
		shots = shots[:1]
		for i := 1; i < 8; i++ {
			shots = append(shots, shot{fmt.Sprintf("lamp-%d", i), float32(i-4) * .475})
		}
		shots = append(shots, shot{"right", 1.9}, shot{"blocked", 1.9})
		if scene != nil {
			shots = append(shots, shot{"cutout", 1.9}, shot{"blend", 1.9})
			if bounces >= 2 {
				shots = append(shots, shot{"matched", 1.9}, shot{"glass", 1.9})
			}
		}
	}
	openCount := len(p.Instances)
	var panels map[string]gfx.Instance
	for _, shot := range shots {
		p.Instances = p.Instances[:openCount]
		if shot.name == "cutout" {
			panels, err = partitions(r, &src)
			if err != nil {
				return err
			}
		}
		src.Specular = shot.name == "matched" || shot.name == "glass"
		if panel, ok := panels[shot.name]; ok {
			p.Instances = append(p.Instances, panel)
		}
		if shot.name == "blocked" {
			wall(vec{1.5, 2, 0}, up, back, vec{})
		}
		lights := []gfx.Light{lampAt(shot.x)}
		// Fill the entire volume for each still. A game can spread the
		// same work over multiple frames using a smaller budget.
		p.Lights = lights
		budget := volume.Res[0] * volume.Res[1] * volume.Res[2]
		switch gi {
		case "automatic":
			p.Environment.Irradiance = &volume
		case "gpu":
			_, err = r.UpdateSceneGI(&p, scene, src, budget)
		case "cpu":
			_, err = scene.Update(&p, src, budget)
			p.Environment.Irradiance = scene.Volume()
		case "proxy":
			_, err = grid.Update(walls, lights, budget)
			p.Environment.Irradiance = grid.Volume()
		}
		if err != nil {
			return err
		}
		irradiance := p.Environment.Irradiance
		// The report captures both contributions independently, with
		// identical geometry, exposure, lamp and converged coefficients.
		modes := []string{"combined"}
		if !direct {
			modes[0] = "indirect"
		}
		if report != nil {
			modes = []string{"combined", "indirect", "direct"}
		}
		for _, mode := range modes {
			p.Environment.Irradiance = irradiance
			p.Lights = lights
			if mode == "indirect" {
				p.Lights = nil
			}
			if mode == "direct" {
				p.Environment.Irradiance = nil
			}
			deadline := time.Now().Add(30 * time.Second)
			var sawPending bool
			for {
				if report != nil {
					passes, err = r.ProfileFrame(&p)
				} else {
					err = r.Render(&p)
				}
				if err != nil {
					return err
				}
				pending := 0
				if gi == "automatic" {
					var active bool
					pending, active = r.GIProgress()
					if !active {
						return fmt.Errorf("automatic GI inactive on %s", shot.name)
					}
					// Every lamp or geometry change must restart this room's
					// multi-frame sweep. Never accept an old settled volume.
					sawPending = sawPending || pending > 0
					if !sawPending {
						return fmt.Errorf("automatic GI did not start a new sweep on %s", shot.name)
					}
				}
				state := r.Settled(0)
				if pending == 0 && !state.Incomplete && state.PendingPipelines == 0 && state.PendingProbes == 0 {
					break
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("renderer did not settle on %s: %+v", shot.name, state)
				}
				time.Sleep(time.Millisecond)
			}
			if rays == "hardware" && !r.HardwareRayQueriesActive() {
				return fmt.Errorf("hardware traversal inactive, use -tags trogon_rayquery and a Vulkan ray-query device or choose -rays compute")
			}
			img := image.NewNRGBA(image.Rect(0, 0, int(width), int(h)))
			if err := r.ReadView(0, img.Pix); err != nil {
				return err
			}
			// ReadView waits on the same queue as the probe dispatches.
			// Checking GPUBusy before readback can race the last submission.
			if gi == "automatic" {
				if state := r.Settled(0); !state.Settled {
					return fmt.Errorf("automatic GI unfinished after %s readback: %+v", shot.name, state)
				}
			}
			if report != nil {
				if err := report.add(shot.x, shot.name, mode, img, passes, r.Stats()); err != nil {
					return err
				}
			}
			name := shot.name
			if report != nil && (mode == "direct" || (mode == "combined") != direct) {
				name = mode + "-" + name
			}
			if err := emit(name, img); err != nil {
				return err
			}
		}
	}
	return nil
}

func main() {
	dir := flag.String("out", "room", "output directory")
	direct := flag.Bool("direct", true, "include direct lighting and cast shadows, use -direct=false to isolate bounce")
	interactive := flag.Bool("report", false, "render a nine-position sweep with an offline HTML lighting and pass profile viewer")
	rays := flag.String("rays", "off", "ray traversal: off, compute or hardware")
	gi := flag.String("gi", "auto", "diffuse lighting: auto (GPU on Vulkan, DX12 or Metal), cpu, gpu, proxy, automatic (renderer-managed combined stills)")
	bounces := flag.Int("bounces", 3, "diffuse surface hits for mesh GI (1 to 8)")
	flag.Parse()
	var report *lightingReport
	if *interactive {
		report = &lightingReport{Direct: *direct, Traversal: *rays}
	}
	if err := os.MkdirAll(*dir, 0755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	options := roomOptions{direct: *direct, rays: *rays, gi: *gi, bounces: *bounces, report: report}
	dev, err := options.open(gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	caps := dev.Caps()
	fmt.Println(caps.String())
	err = options.capture(dev, 512, func(name string, img *image.NRGBA) error {
		f, err := os.Create(filepath.Join(*dir, name+".png"))
		if err != nil {
			return err
		}
		fmt.Println(name, img.NRGBAAt(img.Rect.Dx()/2, img.Rect.Dy()/2))
		return errors.Join(png.Encode(f, img), f.Close())
	})
	err = errors.Join(err, dev.Close())
	if err == nil && report != nil {
		err = report.save(filepath.Join(*dir, "lighting.html"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
