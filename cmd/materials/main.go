// Command materials draws one small set per material feature, without and
// with it, side by side as a PNG:
//
//	go run ./cmd/materials -out captures            every scene
//	go run ./cmd/materials -out captures -scene mirror
//	go run ./cmd/materials -time                    GPU time at 1920x1080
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
	"github.com/trogonengine/render/video"
	"github.com/trogonengine/render/wgpu"
)

type vec = mgl32.Vec3

// scene is one set. setup makes what it needs, and frame fills a packet
// that has one view, with the feature on or off.
type scene struct {
	name  string
	setup func(s *set) error
	frame func(s *set, p *gfx.FramePacket, on bool)
	draws int // frames to draw before the picture is taken
}

var scenes = []scene{
	{name: "01-glints", setup: (*set).flakes, frame: sparkles},
	{name: "02-displacement", setup: (*set).cobbles, frame: courtyard},
	{name: "03-interior-day", setup: (*set).rooms, frame: street(1)},
	{name: "03-interior-dusk", setup: (*set).rooms, frame: street(.12)},
	{name: "03-interior-night", setup: (*set).rooms, frame: street(0)},
	{name: "08-film", setup: (*set).films, frame: oil},
	{name: "04-monitors", setup: (*set).monitors, frame: monitorRoom, draws: 6},
	{name: "05-mirrors", frame: dressingRoom},
	{name: "05-portal", frame: gallery},
	{name: "06-video", setup: (*set).film, frame: cinema},
}

// set is what the scenes are built from.
type set struct {
	r                                 *render.Renderer
	m                                 testscene.Meshes
	paint, satin, gloss, metal, stone gfx.MaterialID
	pane                              gfx.MeshID // one metre square, towards +Z
	glow                              map[vec]gfx.MaterialID
	eye, at                           vec
	fov                               float32

	feeds  []gfx.TextureID
	screen []gfx.MaterialID
	reel   *video.Player
	show   *video.Screen
	flaky  [2][]gfx.MaterialID // without and with the feature
	walls  map[[2]int]gfx.MeshID
}

func newSet(r *render.Renderer) (*set, error) {
	s := &set{r: r, glow: map[vec]gfx.MaterialID{}}
	var err error
	if s.m, err = testscene.Upload(r); err != nil {
		return nil, err
	}
	if s.m.Sphere, err = r.CreateMesh(testscene.SphereMesh(64, 96)); err != nil {
		return nil, err
	}
	if s.pane, err = r.CreateMesh(paneMesh()); err != nil {
		return nil, err
	}
	for _, m := range []struct {
		to           *gfx.MaterialID
		label        string
		rough, metal float32
	}{{&s.paint, "paint", .8, 0}, {&s.stone, "stone", .45, 0}, {&s.satin, "satin", .3, 0}, {&s.gloss, "gloss", .1, 0}, {&s.metal, "metal", .22, 1}} {
		if *m.to, err = r.CreateMaterial(&gfx.MaterialDesc{Label: m.label,
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: m.rough, Metallic: m.metal}}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func paneMesh() *gfx.MeshData {
	return &gfx.MeshData{Label: "pane", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}, Vertices: []float32{
		-.5, -.5, 0, 0, 0, 1, 0, 1, 1, 0, 0, 1,
		.5, -.5, 0, 0, 0, 1, 1, 1, 1, 0, 0, 1,
		.5, .5, 0, 0, 0, 1, 1, 0, 1, 0, 0, 1,
		-.5, .5, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1,
	}}
}

// lamp is a material that shows a light's own surface. It casts no shadow.
func (s *set) lamp(color vec) gfx.MaterialID {
	if id, ok := s.glow[color]; ok {
		return id
	}
	id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "lamp", NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: color}})
	if err != nil {
		panic(err)
	}
	s.glow[color] = id
	return id
}

func add(p *gfx.FramePacket, mesh gfx.MeshID, mat gfx.MaterialID, color, at, half vec) *gfx.Instance {
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	return &p.Instances[len(p.Instances)-1]
}

// tiles is a floor of square tiles around at.
func (s *set) tiles(p *gfx.FramePacket, mat gfx.MaterialID, at vec, nx, nz int, a, b vec) {
	for x := -nx; x <= nx; x++ {
		for z := -nz; z <= nz; z++ {
			tone := a
			if (x+z+20)%2 == 0 {
				tone = b
			}
			add(p, s.m.Cube, mat, tone, at.Add(vec{float32(x), -.1, float32(z)}), vec{.495, .1, .495})
		}
	}
}

// ball is a sphere on a plinth.
func (s *set) ball(p *gfx.FramePacket, mat gfx.MaterialID, color, at vec) {
	add(p, s.m.Cube, s.stone, vec{.6, .58, .55}, at.Add(vec{0, .35, 0}), vec{.3, .35, .3})
	add(p, s.m.Cube, s.stone, vec{.6, .58, .55}, at.Add(vec{0, .73, 0}), vec{.36, .03, .36})
	add(p, s.m.Sphere, mat, color, at.Add(vec{0, 1.18, 0}), vec{.42, .42, .42})
}

func (s *set) packet(sc *scene, w, h uint32, on bool) *gfx.FramePacket {
	p := &gfx.FramePacket{Views: []gfx.View{{Width: w, Height: h}}, Elapsed: 1. / 60}
	s.fov = .8
	sc.frame(s, p, on)
	v := &p.Views[0]
	v.View = mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0})
	v.Proj = gfx.PerspectiveReverseZ(s.fov, float32(w)/float32(h), .05)
	return p
}

// settle draws p until nothing about it is still on the way.
func settle(r *render.Renderer, p *gfx.FramePacket, draws int) error {
	start := time.Now()
	for n := 0; n < max(draws, 24); {
		if err := r.Render(p); err != nil {
			return err
		}
		p.Frame++
		if s := r.Settled(0); !s.Incomplete && s.PendingPipelines == 0 && s.PendingProbes == 0 {
			n++
		} else if time.Since(start) > time.Minute {
			return errors.New("pipelines did not settle")
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	return nil
}

func open(sc *scene) (*set, func() error, error) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	r, err := render.New(dev, render.Config{ShadowSize: 2048, ProbeSize: 64, AntiAliasing: render.AATemporal,
		LightImages: []*render.LightImage{{Size: filmLight, Frames: [][]float32{make([]float32, filmLight*filmLight*3)}}}})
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

func picture(sc *scene, dir string) (err error) {
	s, done, err := open(sc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	const w, h = 1280, 720
	both := image.NewNRGBA(image.Rect(0, 0, 2*w+8, h))
	for i, on := range []bool{false, true} {
		p := s.packet(sc, w, h, on)
		if err := settle(s.r, p, sc.draws); err != nil {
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
	for i, on := range []bool{false, true} {
		p := s.packet(sc, 1920, 1080, on)
		if err := settle(s.r, p, sc.draws); err != nil {
			return err
		}
		times := map[string][]float64{}
		for range 41 {
			p.Frame++
			got, err := s.r.ProfileFrame(p)
			if err != nil {
				return err
			}
			sum := map[string]float64{}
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
