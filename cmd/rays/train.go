package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/pathdenoise"
	"github.com/trogonengine/render/testscene"
)

// The network for LightTracing.Neural is trained on random rooms, never on
// the four scenes this command shows: those only judge it.

const (
	trainW, trainH = 224, 168
	trainCrop      = 112
	trainShots     = 2 // pictures of each room
	trainSeed      = 11
	// A reference counts the visible surface and every face of glass.
	trainBounces = 6
)

// room is a random interior or courtyard.
func room(b *builder, r *rand.Rand) view {
	p := b.p
	f := func(low, high float32) float32 { return low + (high-low)*r.Float32() }
	pick := func(share float64) bool { return r.Float64() < share }
	color := func(low, high float32) vec { return vec{f(low, high), f(low, high), f(low, high)} }
	surface := func() gfx.MaterialParams {
		c := color(.05, .95)
		switch k := r.Float64(); {
		case k < .22:
			m := metal(f(.5, 1), f(.4, .95), f(.3, .95), .045+f(0, 1)*f(0, .6))
			return m
		case k < .32:
			return glass(f(1.3, 1.7), 0, color(0, .15))
		case k < .37:
			return glow(f(.3, 5), f(.3, 5), f(.3, 5))
		}
		return matte(c[0], c[1], c[2], f(.08, 1))
	}
	open := pick(.4)
	day := f(.1, 1)
	if !open {
		day *= .3
	}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.3, .5, 1}.Mul(day), Horizon: vec{.8, .85, 1}.Mul(day), Ground: vec{.2, .2, .18}.Mul(day)}
	p.Environment.Exposure = f(.6, 1.6)
	if pick(.6) {
		p.Sun = gfx.DirectionalLight{Direction: vec{f(-1, 1), f(-1, -.3), f(-1, 1)}.Normalize(), Color: vec{1, f(.75, 1), f(.55, 1)}.Mul(f(1, 6)), Shadows: true}
	}
	cube := b.cube()
	balls := b.ball()
	const half = 4
	floor := matte(f(.2, .9), f(.2, .9), f(.2, .9), f(.1, 1))
	if pick(.3) {
		b.addMaterial(b.plane(2), b.tiles(), vec{}, vec{half, 1, half}, still)
	} else {
		b.add(cube, floor, vec{0, -.1, 0}, vec{half, .1, half}, still)
	}
	high := f(1.2, 2)
	for i := range 4 {
		if open && pick(.6) {
			continue
		}
		c := color(.15, .9)
		turn := mgl32.HomogRotate3DY(float32(i) * math.Pi / 2)
		b.add(cube, matte(c[0], c[1], c[2], f(.4, 1)), mgl32.TransformCoordinate(vec{0, high, half + .1}, turn), vec{half, high, .1}, turn)
	}
	if !open {
		// A roof with a gap, so that some daylight gets in.
		gap := f(0, 2)
		b.add(cube, matte(.8, .8, .8, .9), vec{-gap, 2*high + .1, 0}, vec{half, .1, half}, still)
	}
	for range 6 + r.IntN(22) {
		size := vec{f(.08, .7), f(.08, .8), f(.08, .7)}
		turn := mgl32.HomogRotate3DY(f(0, 6.3))
		mesh := cube
		if pick(.45) {
			mesh, size[1], size[2] = balls, size[0], size[0]
		} else if pick(.15) {
			mesh = b.mesh("prism", testscene.PrismMesh)
		} else if pick(.2) {
			// Thin posts and rails.
			size[r.IntN(3)], size[r.IntN(3)] = .03, .03
		}
		at := vec{f(-3.2, 3.2), size[1] + .001, f(-3.2, 3.2)}
		if pick(.25) {
			at[1] += f(0, 1.5)
		}
		b.add(mesh, surface(), at, size, turn)
	}
	lamps := r.IntN(5)
	if pick(.2) {
		lamps = 30 + r.IntN(150)
	}
	if lamps == 0 && p.Sun.Color == (vec{}) {
		lamps = 2
	}
	power := 4 / float32(math.Sqrt(float64(max(lamps, 1))))
	for range lamps {
		l := gfx.Light{Position: vec{f(-3.5, 3.5), f(.6, 2*high-.2), f(-3.5, 3.5)}, Color: vec{1, f(.4, 1), f(.2, 1)}, Intensity: f(.3, 1.6) * power,
			Range: f(4, 9), Radius: f(.01, .2), Shadows: true}
		switch k := r.Float64(); {
		case k < .25:
			l.Type, l.Direction, l.Width, l.Height = gfx.LightRect, vec{f(-.4, .4), -1, f(-.4, .4)}.Normalize(), f(.2, 1.6), f(.2, 1.2)
		case k < .45:
			l.Type, l.Direction, l.Outer = gfx.LightSpot, vec{f(-.8, .8), -1, f(-.8, .8)}.Normalize(), f(.4, 1)
			l.Inner = l.Outer * f(.5, .95)
		}
		p.Lights = append(p.Lights, l)
	}
	a := f(0, 6.3)
	eye := vec{3.4 * float32(math.Cos(float64(a))), f(.6, 2.2), 3.4 * float32(math.Sin(float64(a)))}
	return view{eye, vec{f(-1.2, 1.2), f(.1, 1), f(-1.2, 1.2)}, f(.22, 1)}
}

// shot is how a picture's history comes about.
type shot struct {
	frames        int
	move          float32 // sideways, each frame
	reuse, direct bool
}

type studio struct {
	b *builder
}

func newStudio(r *render.Renderer, p *gfx.FramePacket) *studio {
	return &studio{&builder{r: r, p: p, meshes: map[string]gfx.MeshID{}, materials: map[string]gfx.MaterialID{}}}
}

// load replaces the packet's scene.
func (s *studio) load(build func(b *builder) view) (view, error) {
	p := s.b.p
	*p = gfx.FramePacket{Frame: p.Frame}
	p.Environment.RayTracing, p.Environment.NoBloom = true, true
	v := build(s.b)
	return v, s.b.err
}

func look(v view, shift float32, w, h int) []gfx.View {
	side := v.at.Sub(v.eye).Cross(vec{0, 1, 0}).Normalize().Mul(shift)
	return []gfx.View{{Width: uint32(w), Height: uint32(h), View: mgl32.LookAtV(v.eye.Add(side), v.at.Add(side), vec{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(v.fov, float32(w)/float32(h), .05)}}
}

// reference traces what a shot should look like.
func (s *studio) reference(v view, samples, w, h int) (*render.ReferenceFrame, error) {
	p := *s.b.p
	p.Views = look(v, 0, w, h)
	return s.b.r.TraceReference(context.Background(), &p, render.ReferenceSettings{Scene: true, Centred: true, Samples: samples, Bounces: trainBounces + 5, Seed: 77})
}

// take renders a shot whose camera ends in v, and captures its last frame.
func (s *studio) take(v view, c shot, neural, smoothed bool, w, h int) (*pathdenoise.Image, error) {
	r, p := s.b.r, s.b.p
	p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Bounces: trainBounces, NoReuse: !c.reuse, Neural: neural}
	if c.direct {
		p.Environment.LightTracing.Mode = gfx.TracedDirect
	}
	from := -c.move * float32(c.frames-1)
	deadline := time.Now().Add(60 * time.Second)
	p.Views = look(v, from, w, h)
	for {
		if err := r.Render(p); err != nil {
			return nil, err
		}
		if !r.Settled(0).Incomplete && r.LightTracingActive(0) == p.Environment.LightTracing.Mode {
			break
		}
		if time.Now().After(deadline) {
			return nil, errors.New("traced lighting did not start")
		}
		time.Sleep(time.Millisecond)
	}
	for i := range c.frames - 1 {
		p.Frame++
		p.Views = look(v, from+c.move*float32(i), w, h)
		// The first frame forgets what came before.
		p.Views[0].Lens.Cut = i == 0
		if err := r.Render(p); err != nil {
			return nil, err
		}
	}
	p.Frame++
	p.Views = look(v, 0, w, h)
	p.Views[0].Lens.Cut = c.frames == 1
	return r.CaptureTracedLight(p, smoothed)
}

// aim gives a picture what the reference says it should become.
func aim(im *pathdenoise.Image, f *render.ReferenceFrame, direct bool) {
	for i := range im.Want {
		px, s := &f.Pixels[i], &im.Surface[i]
		c := px.Direct
		if !direct {
			c = c.Add(px.Indirect)
		}
		if s.Glass {
			c = px.Beauty()
		}
		im.Want[i] = c
		// Leave out light sources, which show none of the light, and pixels
		// where the two saw another surface or filtered a texture otherwise:
		// smoothing cannot make up for those.
		skip := !(luma(c) < 1e4) || direct && s.Glass || !s.Glass && luma(px.Emission) > 0
		if !s.Glass {
			skip = skip || vec(s.Position).Sub(px.Position).Len() > .02*s.Z || vec(s.Normal).Dot(px.Normal) < .95
			if gap := vec(s.Body).Sub(px.Albedo); luma(s.Body) > .5*luma(px.Albedo) { // not metal
				skip = skip || gap.Len() > .04*px.Albedo.Len()+.004
			}
		}
		im.Skip[i] = skip
	}
}

func luma(c vec) float32 { return .2126*c[0] + .7152*c[1] + .0722*c[2] }

// Every history length and both ways to pick lights, still and moving.
var shots = []shot{{1, 0, true, false}, {2, 0, false, false}, {4, 0, true, false}, {4, .02, true, false}, {8, 0, false, false}, {12, .015, true, false},
	{16, 0, true, false}, {24, .02, true, false}, {48, 0, true, false}, {48, .01, false, false}, {1, 0, true, true}, {8, .02, true, true}}

// collect traces the pictures to train on that dir does not hold yet, so an
// interrupted run can go on. Each room takes about 13 MB.
func collect(r *render.Renderer, p *gfx.FramePacket, dir string, rooms int) error {
	s := newStudio(r, p)
	start := time.Now()
	for i := range rooms {
		name := roomFile(dir, i)
		if _, err := os.Stat(name); err == nil {
			continue
		}
		rnd := rand.New(rand.NewPCG(trainSeed, uint64(i)))
		v, err := s.load(func(b *builder) view { return room(b, rnd) })
		if err != nil {
			return err
		}
		f, err := s.reference(v, 384, trainW, trainH)
		if err != nil {
			return fmt.Errorf("room %d: %w", i, err)
		}
		var images []*pathdenoise.Image
		for k := range trainShots {
			c := shots[(i*trainShots+k)%len(shots)]
			im, err := s.take(v, c, false, false, trainW, trainH)
			if err != nil {
				return fmt.Errorf("room %d: %w", i, err)
			}
			aim(im, f, c.direct)
			images = append(images, im)
		}
		var data bytes.Buffer
		if err := gob.NewEncoder(&data).Encode(images); err != nil {
			return err
		}
		if err := os.WriteFile(name+".part", data.Bytes(), 0o644); err != nil {
			return err
		}
		if err := os.Rename(name+".part", name); err != nil {
			return err
		}
		fmt.Printf("room %d of %d, %.0f s\n", i+1, rooms, time.Since(start).Seconds())
	}
	return nil
}

func roomFile(dir string, i int) string { return filepath.Join(dir, fmt.Sprintf("room-%04d.gob", i)) }

// train fits the network to the collected pictures. It needs no GPU.
func train(dir, out string, rooms, steps int) error {
	var images []*pathdenoise.Image
	for i := range rooms {
		f, err := os.Open(roomFile(dir, i))
		if err != nil {
			return err
		}
		var some []*pathdenoise.Image
		err = errors.Join(gob.NewDecoder(bufio.NewReaderSize(f, 1<<20)).Decode(&some), f.Close())
		if err != nil {
			return err
		}
		images = append(images, some...)
	}
	start := time.Now()
	m := pathdenoise.NewModel(trainSeed)
	pathdenoise.Train(m, images, steps, 8, trainCrop, .004, trainSeed, func(step int, loss float64) {
		fmt.Printf("step %d loss %.5f, %.0f s\n", step, loss, time.Since(start).Seconds())
	})
	return os.WriteFile(out, m.Encode(), 0o644)
}

// judge compares the hand-made filter and the network, as the renderer runs
// them, with the reference, on scenes that training never saw.
func judge(r *render.Renderer, p *gfx.FramePacket, w, h, rooms int, only string) error {
	s := newStudio(r, p)
	type scene struct {
		name  string
		build func(b *builder) view
	}
	scenes := []scene{{"gallery", gallery}, {"market", func(b *builder) view { return market(b, 300) }},
		{"optics", func(b *builder) view { return optics(b, 0) }}, {"table", func(b *builder) view { return table(b, 0) }}}
	for i := range rooms {
		scenes = append(scenes, scene{fmt.Sprint("room-", i), func(b *builder) view { return room(b, rand.New(rand.NewPCG(trainSeed+1000, uint64(i)))) }})
	}
	tests := []shot{{1, 0, true, false}, {4, 0, true, false}, {16, 0, true, false}, {48, 0, true, false}, {24, .015, true, false}}
	fmt.Printf("%-9s %6s %6s %5s | %15s | %15s | %17s\n", "scene", "frames", "moving", "used", "PSNR dB", "relative MSE", "SSIM")
	var mean [6]float64
	better, count := 0, 0
	for _, sc := range scenes {
		if only != "" && !slices.Contains(strings.Split(only, ","), sc.name) {
			continue
		}
		v, err := s.load(sc.build)
		if err != nil {
			return err
		}
		f, err := s.reference(v, 512, w, h)
		if err != nil {
			return err
		}
		for _, c := range tests {
			var got [6]float64
			kept := 0
			for k, neural := range []bool{false, true} {
				// Two takes with different noise.
				for range 2 {
					im, err := s.take(v, c, neural, true, w, h)
					if err != nil {
						return err
					}
					aim(im, f, false)
					kept = im.Counted()
					a, b, d := im.Error()
					got[k], got[2+k], got[4+k] = got[k]+a/2, got[2+k]+b/2, got[4+k]+d/2
				}
			}
			fmt.Printf("%-9s %6d %6v %4d%% | %6.2f -> %6.2f | %.4f -> %.4f | %.4f -> %.4f\n", sc.name, c.frames, c.move != 0, 100*kept/(w*h), got[0], got[1], got[2], got[3], got[4], got[5])
			for i, x := range got {
				mean[i] += x
			}
			count++
			if got[1] > got[0] {
				better++
			}
		}
	}
	for i := range mean {
		mean[i] /= float64(count)
	}
	fmt.Printf("mean: PSNR %.2f -> %.2f dB, relative MSE %.4f -> %.4f, SSIM %.4f -> %.4f; higher PSNR in %d of %d\n",
		mean[0], mean[1], mean[2], mean[3], mean[4], mean[5], better, count)
	return nil
}
