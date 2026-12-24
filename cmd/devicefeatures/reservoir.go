package main

import (
	"fmt"
	"os"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// reservoir is a hall of columns under which a wall of water has just been let
// go: a heavy simulation, next to a heavy picture.
var reservoir = [2]vec{{-4, 0, -2.4}, {4, 2.6, 2.4}}

func columns() (all []render.LiquidShape) {
	for x := range 4 {
		for z := range 2 {
			all = append(all, render.LiquidShape{Type: render.LiquidBox, Center: vec{-1.6 + 1.5*float32(x), 1.5, -1 + 2*float32(z)}, Half: vec{.22, 1.5, .22}, Friction: .1})
		}
	}
	return all
}

func (s *set) fill() error {
	stone, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "stone", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .8}})
	if err != nil {
		return err
	}
	lo, hi := reservoir[0], reservoir[1]
	for x := range 16 {
		for z := range 10 {
			c := vec{.36, .31, .25}
			if (x+z)%2 == 0 {
				c = vec{.13, .2, .22}
			}
			s.add(s.m.Cube, stone, c, vec{lo[0] + .25 + .5*float32(x), -.1, lo[2] + .24 + .48*float32(z)}, vec{.246, .1, .236}, 0)
		}
	}
	s.add(s.m.Cube, stone, vec{.4, .34, .27}, vec{0, 1.3, lo[2] - .2}, vec{hi[0] + .4, 1.5, .2}, 0)
	s.add(s.m.Cube, stone, vec{.4, .34, .27}, vec{lo[0] - .2, 1.3, 0}, vec{.2, 1.5, hi[2]}, 0)
	s.add(s.m.Cube, stone, vec{.4, .34, .27}, vec{hi[0] + .2, 1.3, 0}, vec{.2, 1.5, hi[2]}, 0)
	s.add(s.m.Cube, stone, vec{.33, .28, .22}, vec{0, .04, hi[2] + .1}, vec{hi[0] + .4, .14, .1}, 0)
	for _, q := range columns() {
		s.add(s.m.Cube, stone, vec{.52, .45, .36}, q.Center, q.Half, 0)
		s.add(s.m.Cube, stone, vec{.45, .38, .3}, q.Center.Add(vec{0, 1.45, 0}), vec{.32, .1, .32}, 0)
	}
	s.liquid, err = s.r.NewLiquid(render.LiquidConfig{Min: lo, Max: hi, Spacing: .04, Particles: 1 << 18, Substeps: 2, Iterations: 3})
	return err
}

func (s *set) dam(p *gfx.FramePacket, at int) {
	s.eye, s.at = vec{2.6, 3.5, 5.4}, vec{-.35, .55, -.2}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.16, .28, .5}, Horizon: vec{.6, .62, .62}, Ground: vec{.12, .11, .09}}
	p.Sun = gfx.DirectionalLight{Direction: vec{-.45, -.8, -.4}.Normalize(), Color: vec{2.1, 1.8, 1.45}, Shadows: true, ShadowDistance: 18}
	for i := range 48 {
		x, z := float32(i%12)-5.5, float32(i/12)-1.5
		p.Lights = append(p.Lights, gfx.Light{Position: vec{x * .7, 2.4, z * 1.3}, Color: vec{.9, .5, .25}.Mul(.5), Range: 2.2})
	}
	p.Instances = append(p.Instances, s.things...)
	step := render.LiquidStep{Seconds: 1. / 120, Shapes: columns()}
	if at == 0 {
		lo, hi := reservoir[0], reservoir[1]
		step.Reset = true
		step.Blocks = []render.LiquidBlock{{Min: lo, Max: vec{-2.5, 1.5, hi[2]}}, {Min: vec{-2.5, 0, lo[2]}, Max: vec{hi[0], .12, hi[2]}}}
	}
	if err := s.liquid.Step(step); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	s.liquid.Append(p)
}
