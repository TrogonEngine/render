// Command water draws one small set per water and volume feature, without and
// with it, side by side as a PNG:
//
//	go run ./cmd/water -out captures                every scene
//	go run ./cmd/water -out captures -scene sea-storm
//	go run ./cmd/water -time                        GPU time at 1920x1080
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

// scene is one set. setup makes what it needs. frame fills a packet that has
// one view, for a tick of 1/60 s, with the feature on or off.
type scene struct {
	name  string
	setup func(s *set) error
	frame func(s *set, p *gfx.FramePacket, tick int, on bool) error
	ticks int // simulated before the picture is taken
}

var scenes = []scene{
	{name: "01-sea-breeze", setup: seas(9, 150e3, 0), frame: sail(vec{0, 3.2, 0}, vec{-30, 1.5, -40}, .3)},
	{name: "01-sea-storm", setup: seas(19, 400e3, .2), frame: sail(vec{0, 9, 0}, vec{-50, 3, -60}, .22)},
	{name: "01-sea-aerial", setup: seas(12, 200e3, 0), frame: sail(vec{0, 160, 0}, vec{-300, 0, -420}, .5)},
	{name: "01-sea-shore", setup: seas(9, 40e3, 0), frame: beach},
	{name: "02-liquid-pour", setup: (*set).fountain, frame: pour, ticks: 200},
	{name: "02-liquid-splash", setup: (*set).fountain, frame: splash, ticks: 52},
	{name: "03-smoke", setup: (*set).smokes, frame: yard, ticks: 240},
	{name: "04-volumes", setup: (*set).clip, frame: dusk, ticks: 45},
}

// set is what the scenes are built from.
type set struct {
	r       *render.Renderer
	meter   *meter
	m       testscene.Meshes
	stone   gfx.MaterialID
	sand    gfx.MeshID
	eye, at vec
	fov     float32

	oceans [2]*render.Ocean
	smoke  []*render.Smoke
	glass  gfx.MaterialID
	film   *gfx.VolumeClip
	volume gfx.VolumeID
	shown  int
	liquid *render.Liquid
	poured bool
}

func newSet(r *render.Renderer) (*set, error) {
	s := &set{r: r}
	var err error
	if s.m, err = testscene.Upload(r); err != nil {
		return nil, err
	}
	s.stone, err = r.CreateMaterial(&gfx.MaterialDesc{Label: "stone", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .7}})
	return s, err
}

func add(p *gfx.FramePacket, mesh gfx.MeshID, mat gfx.MaterialID, color, at, half vec) *gfx.Instance {
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	return &p.Instances[len(p.Instances)-1]
}

func (s *set) packet(p *gfx.FramePacket, sc *scene, w, h uint32, tick int, on bool) error {
	p.Reset()
	p.Views, p.Elapsed, p.Frame = append(p.Views[:0], gfx.View{Width: w, Height: h}), 1./60, p.Frame+1
	s.fov = .8
	if err := sc.frame(s, p, tick, on); err != nil {
		return err
	}
	v := &p.Views[0]
	v.View = mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0})
	v.Proj = gfx.PerspectiveReverseZ(s.fov, float32(w)/float32(h), .05)
	return nil
}

// settle draws the scene's ticks, and then its last one until nothing about
// it is still on the way.
func (s *set) settle(p *gfx.FramePacket, sc *scene, w, h uint32, on bool) error {
	start := time.Now()
	for tick := range sc.ticks {
		if err := s.packet(p, sc, w, h, tick, on); err != nil {
			return err
		}
		if err := s.r.Render(p); err != nil {
			return err
		}
	}
	for n := 0; n < 24; {
		if err := s.packet(p, sc, w, h, sc.ticks, on); err != nil {
			return err
		}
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

// meter adds up the GPU time of the submissions that a frame makes besides
// its own: the simulations.
type meter struct {
	*wgpu.Device
	on    bool
	total time.Duration
}

func (m *meter) Submit(c *gfx.CommandList) (gfx.SubmissionIndex, error) {
	passes := 0
	for _, x := range c.Cmds {
		if x.Op == gfx.OpBeginPass || x.Op == gfx.OpBeginCompute {
			passes++
		}
	}
	if !m.on || passes == 0 {
		return m.Device.Submit(c)
	}
	times := make([]time.Duration, passes)
	idx, err := m.Device.SubmitTimed(c, times)
	for _, t := range times {
		m.total += t
	}
	return idx, err
}

func open(sc *scene) (*set, func() error, error) {
	native, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	dev := &meter{Device: native}
	r, err := render.New(dev, render.Config{ShadowSize: 2048, ProbeSize: 64, AntiAliasing: render.AATemporal, SmokeGrid: 64})
	if err != nil {
		return nil, nil, errors.Join(err, dev.Close())
	}
	done := func() error { return errors.Join(r.Close(), dev.Close()) }
	if err := r.PrewarmBuiltins(); err != nil {
		return nil, nil, errors.Join(err, done())
	}
	s, err := newSet(r)
	if err == nil {
		s.meter = dev
	}
	if err == nil && sc.setup != nil {
		err = sc.setup(s)
	}
	if err != nil {
		return nil, nil, errors.Join(err, done())
	}
	return s, done, nil
}

func picture(sc *scene, dir string) (err error) {
	s, done, err := open(sc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	const w, h = 1280, 720
	both := image.NewNRGBA(image.Rect(0, 0, 2*w+8, h))
	p := new(gfx.FramePacket)
	for i, on := range []bool{false, true} {
		if err := s.settle(p, sc, w, h, on); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err := s.r.ReadView(0, img.Pix); err != nil {
			return err
		}
		draw.Draw(both, image.Rect(i*(w+8), 0, i*(w+8)+w, h), img, image.Point{}, draw.Src)
	}
	f, err := os.Create(filepath.Join(dir, sc.name+".png"))
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, both), f.Close())
}

// measure prints the median GPU time of a frame without and with the
// feature, and of the passes it changes, over all views.
func measure(sc *scene) (err error) {
	s, done, err := open(sc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	var passes [2]map[string]float64
	var names []string
	p := new(gfx.FramePacket)
	for i, on := range []bool{false, true} {
		if err := s.settle(p, sc, 1920, 1080, on); err != nil {
			return err
		}
		times := map[string][]float64{}
		for k := range 41 {
			s.meter.on, s.meter.total = true, 0
			if err := s.packet(p, sc, 1920, 1080, sc.ticks+1+k, on); err != nil {
				return err
			}
			got, err := s.r.ProfileFrame(p)
			if err != nil {
				return err
			}
			s.meter.on = false
			ahead := s.meter.total.Seconds() * 1000
			sum := map[string]float64{"simulation": ahead, "frame": ahead}
			for _, x := range got {
				ms := x.GPU.Seconds() * 1000
				sum[x.Name] += ms
				sum["frame"] += ms
			}
			for name, ms := range sum {
				times[name] = append(times[name], ms)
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
		if name == "frame" || math.Abs(a-b) > .02 {
			fmt.Printf("%-14s %-16s %6.2f -> %6.2f ms\n", sc.name, name, a, b)
		}
	}
	return nil
}

func run() error {
	out := flag.String("out", "", "directory for the pictures")
	only := flag.String("scene", "", "the one scene to draw")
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
