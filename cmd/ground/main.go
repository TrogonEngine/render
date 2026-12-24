// Command ground draws one small set for each thing that moves with
// characters and the wind, without and with it, side by side as a PNG:
//
//	go run ./cmd/ground -out captures            every scene
//	go run ./cmd/ground -out captures -scene crowd
//	go run ./cmd/ground -time                    times at 1920x1080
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

// scene is one set. setup makes what it needs, and frame fills a packet that
// has one view, with the feature on or off. It is called for every frame.
type scene struct {
	name  string
	setup func(s *set) error
	frame func(s *set, p *gfx.FramePacket, on bool)
	// seconds is how long the scene runs, in frames of a sixtieth, before
	// the picture is taken. warm frames are drawn at time zero before that.
	seconds float64
	one     bool // draw only the side with the feature
}

var cache = flag.String("cache", "", "a baked mesh file with a motion, for the scene of a cache")
var fuzzFile = flag.String("fuzz", "", "the down on the head, for the scene of a face")
var headFile = flag.String("head", "", "write the head as a baked mesh and stop")

var scenes = []scene{
	{name: "01-tracks", setup: (*set).soils3, frame: trackStage, seconds: 6},
	{name: "02-grass", setup: (*set).grow, frame: meadowStage, seconds: 3.1},
	{name: "03-hair", setup: (*set).style, frame: headStage, seconds: .3},
	{name: "04-cloth", setup: (*set).linens, frame: sheetStage, seconds: 2.45, one: true},
	{name: "05-fuzz", setup: (*set).down, frame: faceStage, seconds: .3},
	{name: "06-cache", setup: (*set).played, frame: playedStage, seconds: 1.05, one: true},
	{name: "07-crowd", setup: (*set).people, frame: square(14400), seconds: .5, one: true},
	{name: "07-crowd-skinned", setup: (*set).people, frame: square(5400), seconds: .5},
}

// set is what the scenes are built from.
type set struct {
	r             *render.Renderer
	m             testscene.Meshes
	paint, ground gfx.MaterialID
	eye, at       vec
	fov           float32
	seconds       float64

	crowd crowd
	film  film
	sheets
	tracks
	meadow
	heads
	face
}

func newSet(r *render.Renderer) (*set, error) {
	s := &set{r: r}
	var err error
	if s.m, err = testscene.Upload(r); err != nil {
		return nil, err
	}
	if s.m.Sphere, err = r.CreateMesh(testscene.SphereMesh(48, 64)); err != nil {
		return nil, err
	}
	for _, m := range []struct {
		to    *gfx.MaterialID
		label string
		rough float32
	}{{&s.paint, "paint", .75}, {&s.ground, "ground", .92}} {
		if *m.to, err = r.CreateMaterial(&gfx.MaterialDesc{Label: m.label, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: m.rough}}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func add(p *gfx.FramePacket, mesh gfx.MeshID, mat gfx.MaterialID, color, at, half vec) *gfx.Instance {
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	return &p.Instances[len(p.Instances)-1]
}

// daylight is a clear sky with the sun at an azimuth and elevation in
// degrees.
func daylight(p *gfx.FramePacket, azimuth, elevation float64, reach float32) {
	sa, ca := math.Sincos(mgl64Rad(azimuth))
	se, ce := math.Sincos(mgl64Rad(elevation))
	p.Sun = gfx.DirectionalLight{Direction: vec{float32(sa * ce), float32(-se), float32(ca * ce)}, Color: vec{2.6, 2.45, 2.2}, Shadows: true, ShadowDistance: reach}
	p.Environment.Air = gfx.Air{Density: 1, Haze: 1.2}
}

func mgl64Rad(deg float64) float64 { return deg * math.Pi / 180 }

// hash is a number from 0 to 1 for a thing and one of its qualities.
func hash(i, k int) float64 {
	x := uint64(i)*0x9e3779b97f4a7c15 + uint64(k)*0xbf58476d1ce4e5b9
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return float64((x^x>>31)>>11) / (1 << 53)
}

// run draws the scene until its time has passed and nothing is on the way.
// each may be nil; it is called instead of a render for the frames after.
func (s *set) run(sc *scene, w, h uint32, on bool, frames int, each func(p *gfx.FramePacket) error) error {
	p, number, start := &gfx.FramePacket{}, uint64(0), time.Now()
	next := func() {
		number++
		p.Reset()
		p.Frame, p.Elapsed = number, 1./60
		p.Views = append(p.Views[:0], gfx.View{Width: w, Height: h})
		s.fov = .8
		sc.frame(s, p, on)
		v := &p.Views[0]
		v.View = mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0})
		v.Proj = gfx.PerspectiveReverseZ(s.fov, float32(w)/float32(h), .05)
	}
	s.seconds = 0
	for n := 0; n < 4; {
		next()
		if err := s.r.Render(p); err != nil {
			return err
		}
		if q := s.r.Settled(0); !q.Incomplete && q.PendingPipelines == 0 && q.PendingProbes == 0 {
			n++
		} else if time.Since(start) > time.Minute {
			return errors.New("pipelines did not settle")
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	for range max(int(sc.seconds*60), 24) {
		if sc.seconds > 0 {
			s.seconds += 1. / 60
		}
		next()
		if err := s.r.Render(p); err != nil {
			return err
		}
	}
	for range frames {
		if sc.seconds > 0 {
			s.seconds += 1. / 60
		}
		next()
		if err := each(p); err != nil {
			return err
		}
	}
	return nil
}

func open(sc *scene) (*set, func() error, error) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	r, err := render.New(dev, render.Config{ShadowSize: 2048, ProbeSize: 64, AntiAliasing: render.AATemporal})
	if err != nil {
		return nil, nil, errors.Join(err, dev.Close())
	}
	done := func() error { return errors.Join(r.Close(), dev.Close()) }
	if err := r.PrewarmBuiltins(); err != nil {
		return nil, nil, errors.Join(err, done())
	}
	s, err := newSet(r)
	if err == nil && sc.setup != nil {
		err = sc.setup(s)
	}
	if err != nil {
		return nil, nil, errors.Join(err, done())
	}
	return s, done, nil
}

func sides(sc *scene) []bool {
	if sc.one {
		return []bool{true}
	}
	return []bool{false, true}
}

func picture(sc *scene, dir string) (err error) {
	const w, h = 1280, 720
	both := image.NewNRGBA(image.Rect(0, 0, len(sides(sc))*(w+8)-8, h))
	for i, on := range sides(sc) {
		s, done, err := open(sc)
		if err != nil {
			return err
		}
		err = s.run(sc, w, h, on, 0, nil)
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err == nil {
			err = s.r.ReadView(0, img.Pix)
		}
		if err = errors.Join(err, done()); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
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
// feature, of the passes it changes, and the CPU time to submit one.
func measure(sc *scene) error {
	var passes [2]map[string]float64
	var names []string
	for _, on := range sides(sc) {
		s, done, err := open(sc)
		if err != nil {
			return err
		}
		times := map[string][]float64{}
		err = s.run(sc, 1920, 1080, on, 81, func(p *gfx.FramePacket) error {
			if len(times["cpu"]) < 40 {
				start := time.Now()
				err := s.r.Render(p)
				times["cpu"] = append(times["cpu"], time.Since(start).Seconds()*1000)
				return err
			}
			got, err := s.r.ProfileFrame(p)
			sum := map[string]float64{}
			for _, x := range got {
				ms := x.GPU.Seconds() * 1000
				sum[x.Name] += ms
				sum["frame"] += ms
			}
			for name, ms := range sum {
				times[name] = append(times[name], ms)
			}
			return err
		})
		if err = errors.Join(err, done()); err != nil {
			return err
		}
		i := 0
		if on {
			i = 1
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
		if name == "frame" || name == "cpu" || math.Abs(a-b) > .02 {
			fmt.Printf("%-18s %-18s %6.2f -> %6.2f ms\n", sc.name, name, a, b)
		}
	}
	return nil
}

func run() error {
	out := flag.String("out", "", "directory for the pictures")
	only := flag.String("scene", "", "the one scene to draw")
	times := flag.Bool("time", false, "print times at 1920x1080")
	flag.Parse()
	if *headFile != "" {
		return saveHead(*headFile)
	}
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
		if sc.name == "06-cache" && *cache == "" || sc.name == "05-fuzz" && *fuzzFile == "" {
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
