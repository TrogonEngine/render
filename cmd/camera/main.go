// Command camera renders the camera looks over one street and one room: lens
// flare, halation, local exposure, colour tables, hot air and the stylised
// looks.
//
//	go run ./cmd/camera -out pictures
//	go run ./cmd/camera -scene flare -time
//
// Each picture is a grid of shots of one feature, mostly in pairs without and
// with it. -time prints the GPU time of a shot at 1920x1080 without and with
// the feature.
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
	"github.com/trogonengine/render/wgpu"
)

// A scene is a grid of shots. A shot fills the packet, with the feature or
// without.
type scene struct {
	name    string
	columns int
	timed   int // the shot that -time measures
	shots   []shot
}

type shot func(s *set, p *gfx.FramePacket, on bool)

// look is a shot of a place with a camera look.
func look(place func(*set, *gfx.FramePacket), l render.PostProcess) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		place(s, p)
		if on {
			p.PostVolumes = append(p.PostVolumes, gfx.PostProcessVolume{Radius: 1e6, Weight: 1, Look: l})
		}
	}
}

var scenes = []scene{
	{"01-lens-flare", 2, 1, flareShots},
	{"02-halation", 2, 1, halationShots},
	{"03-local-exposure", 2, 1, localShots},
	{"04-color-tables", 2, 1, tableShots},
	{"05-hot-air", 2, 3, heatShots},
	{"06-styles", 2, 0, styleShots},
}

func (s *set) packet(sh shot, w, h uint32, on bool) *gfx.FramePacket {
	p := &gfx.FramePacket{}
	p.Environment = gfx.Environment{Bloom: .05}
	s.optics, s.lens = gfx.Optics{}, gfx.Lens{}
	sh(s, p, on)
	p.Views = []gfx.View{{Width: w, Height: h, View: mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0}), Optics: s.optics, Lens: s.lens,
		Proj: gfx.PerspectiveReverseZ(s.fov, float32(w)/float32(h), .1)}}
	return p
}

// settle renders until every pipeline and texture is in place, and then the
// frames that temporal filters need.
func settle(r *render.Renderer, p *gfx.FramePacket) error {
	deadline := time.Now().Add(80 * time.Second)
	for more := 24; more > 0; {
		p.Frame++
		if err := r.Render(p); err != nil {
			return err
		}
		if s := r.Settled(0); !s.Incomplete && s.PendingPipelines == 0 && s.PendingProbes == 0 {
			more--
		} else if time.Now().After(deadline) {
			return errors.New("pipelines did not settle")
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	return nil
}

func open(aa string) (*set, func() error, error) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	r, err := render.New(dev, render.Config{ShadowSize: 2048, ProbeSize: 256, AntiAliasing: render.AntiAliasing(aa)})
	if err != nil {
		return nil, nil, errors.Join(err, dev.Close())
	}
	done := func() error { return errors.Join(r.Close(), dev.Close()) }
	if err := errors.Join(r.PrewarmBuiltins(), addTables(r)); err != nil {
		return nil, nil, errors.Join(err, done())
	}
	s, err := newSet(r)
	if err != nil {
		return nil, nil, errors.Join(err, done())
	}
	return s, done, nil
}

func picture(sc *scene, dir, aa string, only int) (err error) {
	s, done, err := open(aa)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	const w, h, gap = 1280, 720, 8
	shots, columns, name := sc.shots, sc.columns, sc.name
	if only >= 0 {
		shots, columns, name = shots[only:only+1], 1, fmt.Sprintf("%s-%d", name, only)
	}
	rows := (len(shots) + columns - 1) / columns
	sheet := image.NewNRGBA(image.Rect(0, 0, columns*(w+gap)-gap, rows*(h+gap)-gap))
	for i, sh := range shots {
		p := s.packet(sh, w, h, true)
		if err := settle(s.r, p); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err := s.r.ReadView(0, img.Pix); err != nil {
			return err
		}
		at := image.Pt(i%columns*(w+gap), i/columns*(h+gap))
		draw.Draw(sheet, img.Bounds().Add(at), img, image.Point{}, draw.Src)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, sheet), f.Close())
}

// measure prints the median GPU time of a frame without and with the
// feature, and of the passes it changes.
func measure(sc *scene, aa string, only int) (err error) {
	s, done, err := open(aa)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	if only < 0 {
		only = sc.timed
	}
	var passes [2]map[string]float64
	var names []string
	for i, on := range []bool{false, true} {
		p := s.packet(sc.shots[only], 1920, 1080, on)
		if err := settle(s.r, p); err != nil {
			return err
		}
		times := map[string][]float64{}
		for range 41 {
			p.Frame++
			got, err := s.r.ProfileFrame(p)
			if err != nil {
				return err
			}
			total := 0.
			sums := map[string]float64{}
			for _, x := range got {
				ms := x.GPU.Seconds() * 1000
				sums[x.Name] += ms
				total += ms
			}
			sums["frame"] = total
			for n, ms := range sums {
				times[n] = append(times[n], ms)
			}
		}
		passes[i] = map[string]float64{}
		for name, t := range times {
			slices.Sort(t)
			passes[i][name] = t[len(t)/2]
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	for _, name := range names {
		a, b := passes[0][name], passes[1][name]
		if name == "frame" || math.Abs(a-b) > .01 {
			fmt.Printf("%-18s %-12s %7.3f -> %7.3f ms\n", sc.name, name, a, b)
		}
	}
	return nil
}

func run() error {
	out := flag.String("out", "", "directory for the pictures")
	only := flag.String("scene", "", "the one scene to draw")
	index := flag.Int("shot", -1, "the one shot of it")
	aa := flag.String("aa", string(render.AATemporal4x), "anti-aliasing: off, fxaa, spatial, msaa4x, quality, taa or taa4x")
	times := flag.Bool("time", false, "print GPU times at 1920x1080")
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
		if !strings.Contains(sc.name, *only) {
			continue
		}
		if *index >= len(sc.shots) {
			return fmt.Errorf("%s has %d shots", sc.name, len(sc.shots))
		}
		found = true
		if *out != "" {
			if err := picture(sc, *out, *aa, *index); err != nil {
				return err
			}
		}
		if *times {
			if err := measure(sc, *aa, *index); err != nil {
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
