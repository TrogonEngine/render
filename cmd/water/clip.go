package main

import (
	"flag"
	"math"
	"os"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

var clipFile = flag.String("clip", "", "a gfx.VolumeClip for scene 04-volumes, such as a baked .vdb; a fireball by default")

// clip opens the sequence and makes room for its frames.
func (s *set) clip() error {
	var data []byte
	var err error
	if *clipFile != "" {
		data, err = os.ReadFile(*clipFile)
	} else {
		data, err = fireball(24)
	}
	if err != nil {
		return err
	}
	s.film, err = gfx.OpenVolumeClip(data)
	return err
}

func dusk(s *set, p *gfx.FramePacket, tick int, on bool) error {
	s.eye, s.at, s.fov = vec{.6, 1.5, 3.4}, vec{0, 1.9, -4}, .9
	p.Sun = gfx.DirectionalLight{Direction: vec{-.8, -.32, -.42}, Color: vec{1.5, .8, .42}, Shadows: true, ShadowDistance: 30}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.03, .06, .15}, Horizon: vec{.34, .2, .16}, Ground: vec{.04, .035, .03}}
	add(p, s.m.Cube, s.stone, vec{.28, .26, .23}, vec{0, -.5, -8}, vec{24, .5, 16})
	add(p, s.m.Cube, s.stone, vec{.3, .27, .24}, vec{-3.4, 1.7, -6.6}, vec{.35, 1.7, .35})
	add(p, s.m.Cube, s.stone, vec{.3, .27, .24}, vec{3.6, 1.2, -7}, vec{.35, 1.2, .35})
	add(p, s.m.Cube, s.stone, vec{.3, .27, .24}, vec{0, 1.5, -10}, vec{7, 1.5, .25})
	p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightPoint, Position: vec{0, .9, -4.6}, Color: vec{1, .42, .12}, Intensity: 7, Range: 12})
	if !on {
		return nil
	}
	i := tick * int(s.film.Rate()) / 60 % s.film.Frames()
	if i != s.shown || s.volume == 0 {
		d, err := s.film.Frame(i, nil)
		if err != nil {
			return err
		}
		if s.volume == 0 {
			s.volume, err = s.r.CreateVolume(d)
		} else {
			err = s.r.UpdateVolume(s.volume, d)
		}
		if err != nil {
			return err
		}
		s.shown = i
	}
	at := mgl32.Translate3D(-1.3, 0, -3.3)
	if *clipFile == "" {
		at = mgl32.Translate3D(0, 1.5, -4.6)
	}
	p.Volumes = append(p.Volumes, gfx.Volume{Volume: s.volume, Transform: at, Density: 5, Albedo: vec{.55, .52, .5}, Anisotropy: .3,
		Emission: vec{6, 1.9, .4}, Kelvin: 850, Glow: 2})
	return nil
}

// fireball is a burst that grows, turns to soot and rises.
func fireball(frames int) ([]byte, error) {
	i := 0
	return gfx.EncodeVolumeClip(24, 10, func() (*gfx.VolumeData, error) {
		if i == frames {
			return nil, nil
		}
		age := float32(i+1) / float32(frames)
		i++
		const n = 10
		radius := .35 + 1.0*float32(math.Sqrt(float64(age)))
		return gfx.NewVolumeData("fireball", [3]uint32{n, n, n}, vec{-1.6, -1.6, -1.6}, vec{1.6, 1.6, 1.6}, func(b [3]uint32, points *[gfx.VolumeBrickPoints]gfx.VolumePoint) bool {
			some := false
			for k := range points {
				q := vec{float32(b[0]*8 + uint32(k%9)), float32(b[1]*8 + uint32(k/9%9)), float32(b[2]*8 + uint32(k/81))}.Mul(3.2 / (n * 8)).Sub(vec{1.6, 1.6, 1.6})
				w := q.Mul(2.2 / radius).Add(vec{3, 7 - 2*age, 5})
				bump := .5*noise(w) + .3*noise(w.Mul(2.1)) + .2*noise(w.Mul(4.3))
				d := radius*(.55+.75*bump) - q.Len()
				if d <= 0 {
					continue
				}
				some = true
				body := min(1, d*7)
				points[k].Density = body * (.35 + .65*age)
				points[k].Temperature = body * max(0, 2.6*(1-age*.75)*(1.15-1.3*bump)-.2)
			}
			return some
		})
	})
}

func noise(p vec) float32 {
	hash := func(x, y, z int32) float32 {
		h := uint32(x)*0x8da6b343 ^ uint32(y)*0xd8163841 ^ uint32(z)*0xcb1ab31f
		h = (h ^ h>>15) * 0x2c1b3c6d
		h = (h ^ h>>12) * 0x297a2d39
		return float32(h^h>>15) / (1 << 32)
	}
	var i [3]int32
	var f vec
	for a := range 3 {
		fl := math.Floor(float64(p[a]))
		i[a], f[a] = int32(fl), p[a]-float32(fl)
		f[a] *= f[a] * (3 - 2*f[a])
	}
	var sum float32
	for c := range int32(8) {
		w := float32(1)
		for a := range 3 {
			if c>>a&1 != 0 {
				w *= f[a]
			} else {
				w *= 1 - f[a]
			}
		}
		sum += w * hash(i[0]+c&1, i[1]+c>>1&1, i[2]+c>>2)
	}
	return sum
}
