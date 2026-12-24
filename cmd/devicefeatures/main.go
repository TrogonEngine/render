// Command devicefeatures draws one scene per optional feature of the graphics
// device, without and with it, side by side as a PNG, and measures both:
//
//	go run ./cmd/devicefeatures -out captures                every scene
//	go run ./cmd/devicefeatures -out captures -scene bindless
//	go run ./cmd/devicefeatures -time                        times at 1920x1080
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

type vec = mgl32.Vec3

// scene is one set and the feature it is about.
type scene struct {
	name    string
	needs   gfx.Features
	config  func(c *render.Config)                   // with the feature on
	apply   func(s *set) error                       // the same, once the renderer is there
	setup   func(s *set) error                       // makes what the scene needs
	frame   func(s *set, p *gfx.FramePacket, at int) // fills a packet that has one view
	report  func(s *set) string
	compare bool // the two pictures have to be the same
	ticks   int  // frames to draw before the picture
}

var scenes = []scene{
	{name: "01-bindless", needs: gfx.FeatureBindlessTextures, setup: (*set).library, frame: aisle, compare: true,
		config: func(c *render.Config) { c.MaterialTextures = 4096 },
		report: func(s *set) string { return fmt.Sprintf("%+v", s.r.MaterialTable()) }},
	{name: "02-async-compute", needs: gfx.FeatureAsyncCompute, setup: (*set).fill, frame: (*set).dam, ticks: 90,
		config: func(c *render.Config) { c.AsyncCompute = true }},
	{name: "03-shading-rate", needs: gfx.FeatureVariableRateShading, setup: (*set).gallery, frame: visit, ticks: 40,
		config: func(c *render.Config) { c.AdaptiveShading = render.DefaultAdaptiveShading },
		report: (*set).rates},
}

type set struct {
	r       *render.Renderer
	dev     *wgpu.Device
	m       testscene.Meshes
	things  []gfx.Instance
	liquid  *render.Liquid
	eye, at vec
}

func open(sc *scene, on bool) (*set, func() error, error) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	if !dev.Caps().Features.Has(sc.needs) {
		return nil, nil, errors.Join(fmt.Errorf("%s: %s: %w", sc.name, dev.Caps().Adapter, gfx.ErrUnsupported), dev.Close())
	}
	cfg := render.Config{ShadowSize: 2048, ProbeSize: 64}
	if on && sc.config != nil {
		sc.config(&cfg)
	}
	r, err := render.New(dev, cfg)
	if err != nil {
		return nil, nil, errors.Join(err, dev.Close())
	}
	s := &set{r: r, dev: dev}
	done := func() error { return errors.Join(r.Close(), dev.Close()) }
	if err = r.PrewarmBuiltins(); err == nil {
		s.m, err = testscene.Upload(r)
	}
	if err == nil {
		err = sc.setup(s)
	}
	if err == nil && on && sc.apply != nil {
		err = sc.apply(s)
	}
	if err != nil {
		return nil, nil, errors.Join(err, done())
	}
	return s, done, nil
}

func (s *set) add(mesh gfx.MeshID, mat gfx.MaterialID, color, at, half vec, turn float32) {
	s.things = append(s.things, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.HomogRotate3DZ(turn)).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
}

func (s *set) packet(p *gfx.FramePacket, sc *scene, w, h uint32, at int) {
	p.Reset()
	p.Views, p.Elapsed, p.Frame = append(p.Views[:0], gfx.View{Width: w, Height: h}), 1./60, p.Frame+1
	sc.frame(s, p, at)
	v := &p.Views[0]
	v.View = mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0})
	v.Proj = gfx.PerspectiveReverseZ(.9, float32(w)/float32(h), .05)
}

func (s *set) settle(p *gfx.FramePacket, sc *scene, w, h uint32) error {
	start := time.Now()
	for n := 0; n < 40; {
		s.packet(p, sc, w, h, 0)
		if err := s.r.Render(p); err != nil {
			return err
		}
		if s := s.r.Settled(0); !s.Incomplete && s.PendingPipelines == 0 && s.PendingProbes == 0 {
			n++
		} else if time.Since(start) > time.Minute {
			return errors.New("pipelines did not settle")
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	return nil
}

func picture(sc *scene, dir string) error {
	const w, h = 1280, 720
	both := image.NewNRGBA(image.Rect(0, 0, 2*w+8, h))
	var shots [2]*image.NRGBA
	for i, on := range []bool{false, true} {
		s, done, err := open(sc, on)
		if err != nil {
			return err
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		p := new(gfx.FramePacket)
		err = s.settle(p, sc, w, h)
		for k := 0; k < sc.ticks && err == nil; k++ {
			s.packet(p, sc, w, h, 1+k)
			err = s.r.Render(p)
		}
		if err == nil {
			err = s.r.ReadView(0, img.Pix)
		}
		if err = errors.Join(err, done()); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		draw.Draw(both, image.Rect(i*(w+8), 0, i*(w+8)+w, h), img, image.Point{}, draw.Src)
		shots[i] = img
	}
	worst, sum := 0, 0.
	for i, a := range shots[0].Pix {
		d := int(a) - int(shots[1].Pix[i])
		worst, sum = max(worst, d, -d), sum+float64(d*d)
	}
	if worst == 0 {
		fmt.Printf("%s: the two pictures are the same\n", sc.name)
	} else {
		fmt.Printf("%s: values differ by up to %d of 255, PSNR %.1f dB\n", sc.name, worst, 10*math.Log10(255*255*float64(len(shots[0].Pix))/sum))
		if sc.compare {
			return fmt.Errorf("%s: the pictures should be the same", sc.name)
		}
	}
	f, err := os.Create(filepath.Join(dir, sc.name+".png"))
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, both), f.Close())
}

// measure prints the median of 41 frames: the GPU time of the passes that
// change, and the time Render takes on the CPU with an idle GPU.
func measure(sc *scene) error {
	const w, h = 1920, 1080
	var medians [2]map[string]float64
	var names []string
	for i, on := range []bool{false, true} {
		s, done, err := open(sc, on)
		if err != nil {
			return err
		}
		times := map[string][]float64{}
		p := new(gfx.FramePacket)
		err = s.settle(p, sc, w, h)
		for k := 0; k < 41 && err == nil; k++ {
			s.packet(p, sc, w, h, 1+k)
			var got []render.PassSample
			if got, err = s.r.ProfileFrame(p); err != nil {
				break
			}
			sum := map[string]float64{"draws": 0}
			for _, x := range got {
				ms := x.GPU.Seconds() * 1000
				sum["gpu "+x.Name] += ms
				sum["GPU frame"] += ms
				sum["draws"] += float64(x.Draws)
			}
			for name, ms := range sum {
				times[name] = append(times[name], ms)
			}
		}
		for k := 0; k < 41 && err == nil; k++ {
			s.packet(p, sc, w, h, 42+k)
			start := time.Now()
			err = s.r.Render(p)
			times["CPU Render"] = append(times["CPU Render"], time.Since(start).Seconds()*1000)
			if err == nil {
				err = s.idle()
			}
		}
		// Frames one after the other, as a game without a frame limit.
		start := time.Now()
		for k := 0; k < 120 && err == nil; k++ {
			s.packet(p, sc, w, h, 83+k)
			err = s.r.Render(p)
		}
		if err == nil {
			err = s.idle()
		}
		times["frame to frame"] = []float64{time.Since(start).Seconds() * 1000 / 120}
		if on && sc.report != nil && err == nil {
			fmt.Printf("%s %s\n", sc.name, sc.report(s))
		}
		if err = errors.Join(err, done()); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		medians[i] = map[string]float64{}
		for name, t := range times {
			slices.Sort(t)
			medians[i][name] = t[len(t)/2]
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	for _, name := range names {
		a, b := medians[0][name], medians[1][name]
		if !strings.HasPrefix(name, "gpu ") || math.Abs(a-b) > .02 {
			fmt.Printf("%-14s %-22s %8.2f -> %8.2f\n", sc.name, name, a, b)
		}
	}
	return nil
}

func (s *set) idle() error {
	idx, err := s.dev.Submit(new(gfx.CommandList))
	if err != nil {
		return err
	}
	return s.dev.Wait(idx)
}

func run() error {
	out := flag.String("out", "", "directory for the pictures")
	only := flag.String("scene", "", "the one scene to draw")
	times := flag.Bool("time", false, "print times at 1920x1080")
	flag.Parse()
	if *out == "" && !*times {
		return errors.New("give -out or -time")
	}
	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
	}
	found := false
	for i := range scenes {
		sc := &scenes[i]
		if !strings.HasSuffix(sc.name, *only) {
			continue
		}
		found = true
		if *out != "" {
			if err := picture(sc, *out); err != nil {
				return err
			}
		}
		if *times {
			if err := measure(sc); err != nil {
				return err
			}
		}
	}
	if !found {
		return fmt.Errorf("no scene %q", *only)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
