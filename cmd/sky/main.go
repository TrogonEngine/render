// Command sky renders the sky and weather features over one landscape: the
// physically based atmosphere and what goes with it.
//
//	go run ./cmd/sky -out pictures
//	go run ./cmd/sky -scene air -time
//
// Each picture is a grid of views of one feature. -time prints the GPU time
// of the first view at 1920x1080 without and with the feature.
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
	setup   func(*render.Config)
	shots   []shot
}

type shot func(s *set, p *gfx.FramePacket, on bool)

var scenes = []scene{
	{"01-atmosphere", 2, nil, []shot{airShot(-1), airShot(0), airShot(1), airShot(2), airShot(3), airShot(4)}},
	{"02-fog-volumes", 2, nil, []shot{fogShot(0), fogShot(1), fogShot(2), fogShot(3)}},
	{"03-cloud-map", 2, nil, []shot{cloudShot(0), cloudShot(1), cloudShot(2), cloudShot(3), cloudShot(4), cloudShot(5)}},
	{"04-lightning", 2, nil, []shot{strikeShot(0), strikeShot(1), strikeShot(2), strikeShot(3)}},
	{"05-rainbow", 2, nil, []shot{opticsShot(0), opticsShot(1), opticsShot(2), opticsShot(3)}},
	{"06-aurora", 2, nil, []shot{auroraShot(0), auroraShot(1), auroraShot(2), auroraShot(3)}},
}

// airShot is the bay under the physical atmosphere at some hour, or for -1
// under the authored sky.
func airShot(which int) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		s.bay(p)
		s.eye, s.at, s.fov = vec{-20, 34, 60}, vec{40, 40, -300}, 1.05
		p.Environment.Daylight = gfx.Daylight{StarAngle: .6}
		p.Environment.Air = gfx.Air{Density: 1}
		sun := func(azimuth, elevation float64) {
			p.Sun = gfx.DirectionalLight{Direction: light(azimuth, elevation), Color: vec{2.6, 2.5, 2.4}, Shadows: true, ShadowDistance: 900}
		}
		switch which {
		case -1, 0:
			sun(60, 42)
		case 1:
			sun(24, 7.5)
			p.Environment.Exposure = 1.2
		case 2:
			sun(14, -4)
			p.Environment.Exposure = 20
		case 3:
			s.eye, s.at, s.fov = vec{0, 11000, 0}, vec{8000, 9400, -30000}, 1.1
			sun(60, 30)
		case 4:
			s.eye, s.at, s.fov = vec{0, 420000, 0}, vec{40, 420000 - 145, -400}, .9
			sun(-60, 12)
		}
		if which < 0 || !on {
			p.Environment.Air = gfx.Air{}
			p.Environment.Sky = gfx.Sky{Zenith: vec{.055, .28, .65}, Horizon: vec{.4, .6, .78}, Ground: vec{.1, .1, .08}}
			p.Environment.Daylight.SunRadius, p.Environment.Daylight.Haze = .01, .00004
			p.Sun.Color = vec{2.3, 2.1, 1.9}
		}
	}
}

// fogShot is the hamlet at dawn without and with mist in patches, a night
// street with lamps, and a glass pane and sparks among the volumes.
func fogShot(which int) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		s.bay(p)
		on = on && which > 0
		s.eye, s.at, s.fov = vec{-52, 24, 12}, vec{0, 12, -90}, .95
		p.Environment.Air = gfx.Air{Density: 1, Haze: 1.5}
		p.Environment.Daylight.StarAngle = .6
		p.Sun = gfx.DirectionalLight{Direction: light(52, 9), Color: vec{2.6, 2.5, 2.4}, Shadows: true, ShadowDistance: 260}
		p.Environment.Exposure = 1.5
		p.Environment.FogVolumes = gfx.FogVolumeSettings{Anisotropy: .55, Distance: 400}
		volume := func(shape gfx.FogShape, at, size vec, density float32) *gfx.FogVolume {
			p.FogVolumes = append(p.FogVolumes, gfx.FogVolume{Shape: shape, Density: density, Color: vec{.96, .97, 1}, Edge: 4, Noise: .8, NoiseSize: 9,
				Offset:    vec{float32(1.4 * s.seconds), 0, float32(.5 * s.seconds)},
				Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))})
			return &p.FogVolumes[len(p.FogVolumes)-1]
		}
		if which < 3 {
			for i := range 26 {
				x, z := -130+260*hash(i, 21), -10-190*hash(i, 22)
				y := max(height(x, z), 0)
				w := 34 + 34*hash(i, 23)
				v := volume(gfx.FogSphere, vec{float32(x), float32(y) + 2, float32(z)}, vec{float32(w), 13, float32(w)}, .07)
				v.Falloff = .16
			}
			v := volume(gfx.FogCylinder, vec{-20, 30, -86}, vec{9, 44, 9}, .16) // smoke of a chimney
			v.Color, v.Edge, v.Falloff, v.Noise, v.NoiseSize = vec{.42, .4, .38}, 4, .035, 1, 6
			v.Offset = vec{0, float32(3 * s.seconds), 0}
		}
		if which >= 2 {
			// The moon stands where the sun was.
			p.Moon = p.Sun
			p.Moon.Direction, p.Moon.Color = light(40, 28), vec{.05, .06, .08}
			p.Sun = gfx.DirectionalLight{Direction: light(200, -40), Color: vec{2.6, 2.5, 2.4}}
			p.Environment.Exposure = 5
		}
		if which >= 2 {
			for i := range 9 {
				x, z := -64+15*float64(i), -34-50*hash(i, 31)
				y := height(x, z)
				at := vec{float32(x), float32(y + 6), float32(z)}
				add(p, s.m.Cube, s.wall, vec{.05, .05, .05}, vec{at[0], at[1] - 3, at[2]}, vec{.12, 3, .12})
				add(p, s.m.Sphere, s.glow, vec{1, 1, 1}, at, vec{.35, .35, .35})
				l := gfx.Light{Position: at, Color: vec{1, .55, .2}, Intensity: 9, Range: 40, Volumetric: 1, Shadows: i < 2}
				if i%3 == 2 {
					l.Type, l.Direction, l.Inner, l.Outer, l.Intensity, l.Color = gfx.LightSpot, vec{.2, -1, .15}, .35, .6, 40, vec{.4, .7, 1}
					l.Shadows = true
				}
				p.Lights = append(p.Lights, l)
			}
		}
		if which == 3 {
			s.eye, s.at, s.fov = vec{-30, 17, 0}, vec{0, 14, -60}, .95
			v := volume(gfx.FogBox, vec{8, 17, -44}, vec{26, 18, 20}, .12)
			v.Edge, v.Noise = 1.5, .4
			v = volume(gfx.FogSphere, vec{-22, 17, -40}, vec{16, 16, 16}, .2)
			v.Color, v.Edge = vec{.95, .5, .4}, 3
			// Panes before, in and behind the box.
			for i, z := range []float32{-28, -44, -60} {
				add(p, s.m.Cube, s.pane, vec{.1, .5, .15}, vec{-1 + 9*float32(i), 17, z}, vec{3.4, 5, .05})
			}
			for i := range 60 {
				p.Billboards = append(p.Billboards, gfx.Billboard{Position: vec{float32(-30 + 50*hash(i, 41)), float32(11 + 14*hash(i, 42)), float32(-25 - 45*hash(i, 43))},
					HalfSize: mgl32.Vec2{.3, .3}, Color: mgl32.Vec4{4, 1.6, .3, 1}})
			}
		}
		if !on {
			p.FogVolumes = nil
		}
	}
}

// weather paints a sky: heaps all over, a front of towers with rain to the
// north, a sheet to the east and ice above the rest.
func weather(kind int) *gfx.CloudMap {
	const n = 256
	m := gfx.NewCloudMap(n, n)
	put := func(x, z, r float64, t gfx.CloudTexel, strength float32) {
		m.Paint(float32(x/40000+.5), float32(z/40000+.5), float32(r/40000), t, strength)
	}
	heap := gfx.CloudTexel{Coverage: .75, Type: gfx.CloudCumulus, Height: .55}
	switch kind {
	case 0: // fair
		for i := range 260 {
			put(-20000+40000*hash(i, 51), -20000+40000*hash(i, 52), 900+1900*hash(i, 53), heap, float32(.4+.6*hash(i, 54)))
		}
	case 1: // a thunderstorm over the bay
		for i := range 90 {
			put(-20000+40000*hash(i, 51), -20000+40000*hash(i, 52), 900+1700*hash(i, 53), heap, float32(.3+.5*hash(i, 54)))
		}
		for i := range 10 {
			put(-2500+5200*hash(i, 55), -13500+3500*hash(i, 56), 2600+2200*hash(i, 57), gfx.CloudTexel{Coverage: 1, Type: gfx.CloudCumulonimbus, Height: 1}, .9)
		}
		for i := range 3 {
			put(-1500+1900*float64(i), -12200-700*float64(i), 2300, gfx.CloudTexel{Coverage: 1, Type: gfx.CloudCumulonimbus, Height: 1, Rain: 1}, 1)
		}
	case 2: // ice, and a broken sheet
		for i := range 200 {
			put(-20000+40000*hash(i, 61), -20000+40000*hash(i, 62), 3000+4000*hash(i, 63), gfx.CloudTexel{Coverage: .6, Type: gfx.CloudCirrus, Height: .8}, .5)
		}
	case 3: // a sheet of stratus
		for i := range 300 {
			put(-20000+40000*hash(i, 61), -20000+40000*hash(i, 62), 2500+3000*hash(i, 63), gfx.CloudTexel{Coverage: .72, Type: gfx.CloudStratus, Height: 1}, .6)
		}
	}
	return m
}

var skies = [4]*gfx.CloudMap{weather(0), weather(1), weather(2), weather(3)}

// cloudShot: fair weather without and with clouds, a storm at sunset, ice at
// dusk, above a sheet, and heaps by moonlight.
func cloudShot(which int) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		s.bay(p)
		p.Environment.Air = gfx.Air{Density: 1, Haze: 1}
		p.Environment.Daylight.StarAngle = .6
		p.Environment.Fog = gfx.VolumetricFog{}
		c := &p.Environment.CloudCover
		*c = gfx.CloudCover{Map: skies[0], Size: mgl32.Vec2{40000, 40000}, Repeat: true, Offset: mgl32.Vec2{float32(12 * s.seconds), float32(4 * s.seconds)}, Churn: float32(1.5 * s.seconds)}
		s.eye, s.at, s.fov = vec{-60, 34, 60}, vec{0, 70, -160}, 1.05
		sun := func(azimuth, elevation float64) {
			p.Sun = gfx.DirectionalLight{Direction: light(azimuth, elevation), Color: vec{2.6, 2.5, 2.4}, Shadows: true, ShadowDistance: 260}
		}
		switch which {
		case 0, 1:
			sun(75, 48)
			on = on && which == 1
		case 2:
			c.Map = skies[1]
			sun(115, 5)
			p.Environment.Exposure = 1.6
		case 3:
			c.Map = skies[2]
			sun(35, 1.5)
			p.Environment.Exposure = 2.6
		case 4:
			c.Map = skies[0]
			sun(60, 22)
			s.eye, s.at = vec{0, 4200, 4000}, vec{0, 2700, -4000}
		case 5:
			sun(200, -40)
			p.Moon = gfx.DirectionalLight{Direction: light(20, 32), Color: vec{.05, .06, .08}, Shadows: true, ShadowDistance: 260}
			p.Environment.Exposure = 7
		}
		if !on {
			c.Map = nil
		}
	}
}

// strikeShot is a thunderstorm at night: between strikes, at a bolt, at a
// flash inside the clouds, and a bolt close by that shines on the hamlet.
func strikeShot(which int) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		cloudShot(5)(s, p, true)
		p.Environment.CloudCover.Map = skies[1]
		p.Environment.Exposure = 3.5
		if !on {
			return
		}
		age := float32(gfx.StrikeLeader + .012)
		switch which {
		case 0:
			p.Strikes = append(p.Strikes, gfx.Strike{From: vec{0, 1700, -9000}, To: vec{300, 0, -8800}, Age: -.5})
		case 1:
			p.Strikes = append(p.Strikes, gfx.Strike{From: vec{-1500, 1900, -9000}, To: vec{500, 60, -8400}, Seed: 5, Age: age, Width: 1.4, Power: 9})
		case 2:
			p.Strikes = append(p.Strikes, gfx.Strike{From: vec{-3500, 3400, -10000}, To: vec{-2500, 3000, -10600}, Seed: 2, Age: age, NoBolt: true, Power: 14})
		case 3:
			p.Environment.Exposure = 1.6
			p.Strikes = append(p.Strikes, gfx.Strike{From: vec{-160, 1500, -500}, To: vec{60, 0, -330}, Seed: 9, Age: age, Power: 1})
		}
	}
}

// opticsShot is a rainbow in the rain of a storm, one at sunset, a halo with
// sun dogs, and one around the moon.
func opticsShot(which int) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		cloudShot(2)(s, p, true)
		sun := func(azimuth, elevation float64) {
			p.Sun = gfx.DirectionalLight{Direction: light(azimuth, elevation), Color: vec{2.6, 2.5, 2.4}, Shadows: true, ShadowDistance: 260}
		}
		p.Environment.Optics = gfx.SkyOptics{Rainbow: 1, Halo: 1}
		p.Environment.CloudCover.Map = skies[1]
		s.fov = 1.2
		switch which {
		case 0:
			sun(190, 22)
			p.Environment.Exposure = 1
			p.Environment.Optics.Rain = .5
		case 1:
			sun(165, 4)
			p.Environment.Exposure = 1.8
			p.Environment.Optics.Rain = .3
		case 2:
			p.Environment.CloudCover.Map = skies[2]
			sun(5, 19)
			s.at = vec{0, 95, -160}
			p.Environment.Exposure = .8
		case 3:
			p.Environment.CloudCover.Map = skies[2]
			sun(200, -40)
			p.Moon = gfx.DirectionalLight{Direction: light(5, 28), Color: vec{.05, .06, .08}, Shadows: true, ShadowDistance: 260}
			s.at = vec{0, 115, -160}
			p.Environment.Exposure = 7
		}
		if !on {
			p.Environment.Optics = gfx.SkyOptics{}
		}
	}
}

// auroraShot is an aurora toward the pole, one overhead, a red one far away
// at the end of dusk, and one behind clouds.
func auroraShot(which int) shot {
	return func(s *set, p *gfx.FramePacket, on bool) {
		cloudShot(5)(s, p, true)
		c := &p.Environment.CloudCover
		p.Moon = gfx.DirectionalLight{Direction: light(120, 25), Color: vec{.012, .014, .018}, Shadows: true, ShadowDistance: 260}
		p.Environment.Exposure = 9
		a := gfx.Aurora{Strength: 1, Distance: 170, Time: 40 + float32(s.seconds)}
		s.fov, s.at = 1.2, vec{0, 100, -160}
		switch which {
		case 0:
			c.Map = nil
		case 1:
			c.Map = nil
			a.Distance, a.Time = 20, a.Time+300
			s.at = vec{-30, 330, -160}
			s.fov = 1.6
		case 2:
			c.Map = nil
			p.Sun.Direction = light(-25, -9)
			a.Distance, a.Color, a.Crown, a.Time = 560, vec{.5, .9, .3}, vec{1.6, .12, .2}, a.Time+90
			p.Environment.Exposure = 5
		case 3:
			c.Map = skies[0]
			a.Time += 700
		}
		if on {
			p.Environment.Aurora = a
		}
	}
}

func (s *set) packet(sh shot, w, h uint32, on bool) *gfx.FramePacket {
	p := &gfx.FramePacket{}
	p.Environment = gfx.Environment{Bloom: .05}
	sh(s, p, on)
	p.Views = []gfx.View{{Width: w, Height: h, View: mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(s.fov, float32(w)/float32(h), .5)}}
	return p
}

// settle renders until every pipeline and texture is in place, and then the
// frames that temporal filters need.
func settle(r *render.Renderer, p *gfx.FramePacket) error {
	deadline := time.Now().Add(80 * time.Second)
	for more := 40; more > 0; {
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

func open(sc *scene) (*set, func() error, error) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	cfg := render.Config{ShadowSize: 2048, ProbeSize: 256, AntiAliasing: render.AATemporal}
	if sc.setup != nil {
		sc.setup(&cfg)
	}
	r, err := render.New(dev, cfg)
	if err != nil {
		return nil, nil, errors.Join(err, dev.Close())
	}
	done := func() error { return errors.Join(r.Close(), dev.Close()) }
	if err := r.PrewarmBuiltins(); err != nil {
		return nil, nil, errors.Join(err, done())
	}
	s, err := newSet(r)
	if err != nil {
		return nil, nil, errors.Join(err, done())
	}
	return s, done, nil
}

func picture(sc *scene, dir string, only int) (err error) {
	s, done, err := open(sc)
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
func measure(sc *scene, only int) (err error) {
	s, done, err := open(sc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	var passes [2]map[string]float64
	var names []string
	for i, on := range []bool{false, true} {
		p := s.packet(sc.shots[max(only, min(1, len(sc.shots)-1))], 1920, 1080, on)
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
		if name == "frame" || math.Abs(a-b) > .02 {
			fmt.Printf("%-16s %-16s %6.2f -> %6.2f ms\n", sc.name, name, a, b)
		}
	}
	return nil
}

func run() error {
	out := flag.String("out", "", "directory for the pictures")
	only := flag.String("scene", "", "the one scene to draw")
	index := flag.Int("shot", -1, "the one shot of it")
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
			if err := picture(sc, *out, *index); err != nil {
				return err
			}
		}
		if *times {
			if err := measure(sc, *index); err != nil {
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
