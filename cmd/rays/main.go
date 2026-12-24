// Command rays renders still scenes with light traced per pixel: whole
// paths, many lamps through reservoirs, caustics and dispersion.
//
//	go run ./cmd/rays -scene gallery -light full -out gallery.png
//	go run ./cmd/rays -scene market -light direct -lamps 800 -profile
//	go run ./cmd/rays -scene optics -dispersion
//	go run ./cmd/rays -scene table -caustics 262144 -dispersion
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
	"runtime"
	"slices"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/wgpu"
)

type options struct {
	scene, light, out          string
	w, h, frames, lamps        int
	bounces, history, caustics int
	noReuse, noFilter, neural  bool
	dispersion, profile, move  bool
	abbe                       float64
	aa                         string
	hardware                   bool
}

func run() (err error) {
	var o options
	flag.StringVar(&o.scene, "scene", "gallery", "gallery, market, optics or table")
	flag.StringVar(&o.light, "light", "full", "raster, direct, full or reference")
	flag.StringVar(&o.out, "out", "rays.png", "output PNG, empty for none")
	flag.IntVar(&o.w, "width", 1280, "picture width")
	flag.IntVar(&o.h, "height", 720, "picture height")
	flag.IntVar(&o.frames, "frames", 48, "frames to accumulate, or samples of the reference")
	flag.IntVar(&o.lamps, "lamps", 480, "lamps of the market")
	flag.IntVar(&o.bounces, "bounces", 0, "bounces, 0 for the default")
	flag.IntVar(&o.history, "history", 0, "frames of history, 0 for the default")
	flag.IntVar(&o.caustics, "caustics", 0, "photons per frame")
	flag.BoolVar(&o.noReuse, "no-reuse", false, "pick lights anew in every pixel")
	flag.BoolVar(&o.noFilter, "no-filter", false, "show the samples without smoothing")
	flag.BoolVar(&o.neural, "neural", false, "smooth with the trained network")
	flag.BoolVar(&o.dispersion, "dispersion", false, "split white light in glass")
	flag.Float64Var(&o.abbe, "abbe", 22, "Abbe number of the glass in optics and table")
	flag.BoolVar(&o.profile, "profile", false, "print GPU times, medians of 15 frames")
	flag.BoolVar(&o.move, "move", false, "move the camera sideways while accumulating")
	flag.StringVar(&o.aa, "aa", "taa", "anti-aliasing of the renderer")
	flag.BoolVar(&o.hardware, "hardware", true, "use hardware ray queries when built with trogon_rayquery")
	flag.Parse()
	if o.w < 16 || o.h < 16 || o.w > 8192 || o.h > 8192 || o.frames < 1 || o.lamps < 0 || o.caustics < 0 || o.bounces < 0 || o.history < 0 {
		return errors.New("sizes and counts must be positive")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")), NoFallback: true})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	r, err := render.New(dev, render.Config{HardwareRayQueries: o.hardware, AntiAliasing: render.AntiAliasing(o.aa)})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	p := &gfx.FramePacket{}
	v, err := buildScene(r, p, o.scene, o.lamps, float32(o.abbe))
	if err != nil {
		return err
	}
	env := &p.Environment
	switch o.light {
	case "direct":
		env.LightTracing.Mode = gfx.TracedDirect
	case "full":
		env.LightTracing.Mode = gfx.TracedFull
	case "raster", "reference":
	default:
		return errors.New("light must be raster, direct, full or reference")
	}
	env.LightTracing.Bounces, env.LightTracing.History = uint8(min(o.bounces, 255)), uint16(min(o.history, math.MaxUint16))
	env.LightTracing.NoReuse, env.LightTracing.NoFilter, env.LightTracing.Neural = o.noReuse, o.noFilter, o.neural
	env.Caustics = gfx.Caustics{Photons: uint32(o.caustics), Dispersion: o.dispersion}
	env.GlassDispersion = o.dispersion
	look := func(shift float32) {
		side := vec{shift, 0, 0}
		p.Views = []gfx.View{{Width: uint32(o.w), Height: uint32(o.h), View: mgl32.LookAtV(v.eye.Add(side), v.at.Add(side), vec{0, 1, 0}),
			Proj: gfx.PerspectiveReverseZ(v.fov, float32(o.w)/float32(o.h), .05)}}
	}
	look(0)
	if o.light == "reference" {
		return reference(r, p, o)
	}
	deadline := time.Now().Add(90 * time.Second)
	for ready := false; !ready; {
		if err := r.Render(p); err != nil {
			return err
		}
		ready = !r.Settled(0).Incomplete && r.LightTracingActive(0) == env.LightTracing.Mode
		if time.Now().After(deadline) {
			return fmt.Errorf("traced lighting did not start on %s", r.Caps().Adapter)
		}
		time.Sleep(2 * time.Millisecond)
	}
	for i := range o.frames {
		if o.move {
			look(.012 * float32(i+1))
		}
		p.Frame++
		if err := r.Render(p); err != nil {
			return err
		}
	}
	if o.out != "" {
		img := image.NewNRGBA(image.Rect(0, 0, o.w, o.h))
		if err := r.ReadView(0, img.Pix); err != nil {
			return err
		}
		if err := save(o.out, img); err != nil {
			return err
		}
	}
	if o.profile {
		return profile(r, p)
	}
	return nil
}

func reference(r *render.Renderer, p *gfx.FramePacket, o options) error {
	bounces := o.bounces
	if bounces == 0 {
		bounces = 3
	}
	f, err := r.TraceReference(context.Background(), p, render.ReferenceSettings{Scene: true, Spectral: o.dispersion,
		Samples: o.frames, Bounces: min(12, bounces+4), Seed: 5})
	if err != nil {
		return err
	}
	img := image.NewNRGBA(image.Rect(0, 0, o.w, o.h))
	exposure := p.Environment.Exposure
	for i, px := range f.Pixels {
		c := px.Beauty()
		for k := range 3 {
			// The renderer's own curve (Narkowicz's fit of ACES).
			x := float64(max(c[k], 0) * exposure)
			x = min(1, x*(2.51*x+.03)/(x*(2.43*x+.59)+.14))
			if x <= .0031308 {
				x *= 12.92
			} else {
				x = 1.055*math.Pow(x, 1/2.4) - .055
			}
			img.Pix[4*i+k] = byte(x*255 + .5)
		}
		img.Pix[4*i+3] = 255
	}
	return save(o.out, img)
}

func save(name string, img image.Image) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, img), f.Close())
}

func profile(r *render.Renderer, p *gfx.FramePacket) error {
	times := map[string][]float64{}
	var names []string
	// Bring the GPU to its working clock first.
	for range 60 {
		p.Frame++
		if err := r.Render(p); err != nil {
			return err
		}
	}
	for range 15 {
		p.Frame++
		samples, err := r.ProfileFrame(p)
		if err != nil {
			return err
		}
		sum := map[string]float64{}
		for _, s := range samples {
			if _, ok := times[s.Name]; !ok && !slices.Contains(names, s.Name) {
				names = append(names, s.Name)
			}
			sum[s.Name] += s.GPU.Seconds() * 1000
			sum["total"] += s.GPU.Seconds() * 1000
		}
		for n, v := range sum {
			times[n] = append(times[n], v)
		}
	}
	fmt.Println(r.Caps().Adapter, "hardware rays", r.HardwareRayQueriesActive())
	for _, n := range append(names, "total") {
		slices.Sort(times[n])
		if m := times[n][len(times[n])/2]; m >= .005 {
			fmt.Printf("%-16s %7.3f ms\n", n, m)
		}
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
