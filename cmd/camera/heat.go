package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// road is the street at noon from low down, with hot air over the asphalt.
func road(s *set, p *gfx.FramePacket, on bool) {
	s.day(p)
	s.eye, s.at, s.fov = vec{.6, .75, 6}, vec{-.3, 1.15, -12}, .42
	if on {
		p.HeatVolumes = append(p.HeatVolumes, gfx.HeatVolume{Shape: gfx.FogBox, Transform: mgl32.Translate3D(0, .5, -40).Mul4(mgl32.Scale3D(9, 1, 86)),
			Strength: .2, Edge: .15, Falloff: 1.6, Offset: vec{0, 2, 0}})
	}
}

// fire burns in a barrel. The air over it is a volume, and the sparks and
// flames carry heat of their own. A person stands before it.
func fire(s *set, p *gfx.FramePacket, on bool) {
	s.evening(p)
	at := vec{.5, 0, -1.5}
	s.eye, s.at, s.fov = vec{3.2, 1.7, 3.6}, vec{-6.5, 2.9, -12}, .8
	s.put(p, s.m.Sphere, 0, vec{.1, .09, .08}, at.Add(vec{0, .45, 0}), vec{.36, .5, .36})
	s.ball(p, vec{.45, .3, .2}, vec{.55, 1.62, .4}, .13)
	s.box(p, vec{.12, .2, .32}, vec{.55, 1.14, .4}, vec{.42, .68, .24})
	s.box(p, vec{.05, .05, .07}, vec{.55, .4, .4}, vec{.34, .8, .22})
	look := gfx.ParticleLook{Blend: gfx.ParticleAdditive}
	if on {
		look.Heat = .5
		p.HeatVolumes = append(p.HeatVolumes, gfx.HeatVolume{Shape: gfx.FogCylinder, Transform: mgl32.Translate3D(at[0], 2.3, at[2]).Mul4(mgl32.Scale3D(1.5, 2.8, 1.5)),
			Strength: 1, Edge: .5, Falloff: .5, Offset: vec{.3, 4, 0}})
	}
	p.Looks = append(p.Looks, look)
	for i := range 110 {
		a, b := hash(i, 1), hash(i, 2)
		up := hash(i, 3)
		angle := float64(a) * 2 * math.Pi
		r := .3 * b * (1 - .6*up)
		size := .2 * (1.1 - up)
		c := vec{2.2, .75, .16}.Mul(1 - .75*up)
		p.Billboards = append(p.Billboards, gfx.Billboard{Position: at.Add(vec{r * float32(math.Cos(angle)), .85 + 1.1*up*up, r * float32(math.Sin(angle))}),
			Center: at, HalfSize: mgl32.Vec2{size, 1.7 * size}, Color: c.Vec4(.34), Look: uint32(len(p.Looks)), Seconds: up, Seed: a})
	}
	p.Lights = append(p.Lights, gfx.Light{Position: at.Add(vec{0, 1.5, 0}), Color: vec{9, 3.6, 1.1}, Range: 9})
}

func without(sh shot) shot {
	return func(s *set, p *gfx.FramePacket, _ bool) { sh(s, p, false) }
}

var heatShots = []shot{without(road), road, without(fire), fire}
