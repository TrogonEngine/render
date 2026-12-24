package main

import (
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// basin is the inside of a stone trough that stands on the ground.
var basin = [2]vec{{-1.3, 0, -.75}, {1.3, .62, .75}}

const rim = .1

// wall returns the sides of the basin as solids for the liquid.
func walls() []render.LiquidShape {
	lo, hi := basin[0], basin[1]
	mid, half := lo.Add(hi).Mul(.5), hi.Sub(lo).Mul(.5)
	side := func(at, size vec) render.LiquidShape {
		return render.LiquidShape{Type: render.LiquidBox, Center: at, Half: size, Friction: .1}
	}
	return []render.LiquidShape{
		side(vec{lo[0] - rim, mid[1], mid[2]}, vec{rim, half[1], half[2] + 2*rim}), side(vec{hi[0] + rim, mid[1], mid[2]}, vec{rim, half[1], half[2] + 2*rim}),
		side(vec{mid[0], mid[1], lo[2] - rim}, vec{half[0], half[1], rim}), side(vec{mid[0], mid[1], hi[2] + rim}, vec{half[0], half[1], rim}),
	}
}

func (s *set) water(cfg render.LiquidConfig) (err error) {
	s.liquid, err = s.r.NewLiquid(cfg)
	return err
}

func (s *set) fountain() error {
	return s.water(render.LiquidConfig{Min: vec{-2.6, 0, -1.5}, Max: vec{2.6, 2.6, 2.2}, Open: true, Spacing: .03, Particles: 80000})
}

func (s *set) garden(p *gfx.FramePacket) {
	s.fov = .8
	dir := vec{-.55, .75, .5}.Normalize()
	p.Sun = gfx.DirectionalLight{Direction: dir.Mul(-1), Color: vec{1.5, 1.33, 1.1}, Shadows: true, ShadowDistance: 18}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.14, .27, .52}, Horizon: vec{.5, .56, .62}, Ground: vec{.12, .11, .09}}
	for x := range 9 {
		for z := range 9 {
			c := vec{.2, .175, .15}.Mul(.8 + .4*noise(vec{float32(x) * 3.7, 1, float32(z) * 5.3}))
			add(p, s.m.Cube, s.stone, c, vec{float32(x)*.9 - 3.6, -.1, float32(z)*.9 - 4.4}, vec{.44, .1, .44})
		}
	}
	add(p, s.m.Cube, s.stone, vec{.12, .11, .1}, vec{0, -.15, -2}, vec{9, .1, 9})
	for i, w := range walls() {
		add(p, s.m.Cube, s.stone, vec{.3, .27, .23}.Mul(1-.06*float32(i%2)), w.Center, w.Half)
	}
	// Tiles, to see how the water bends what lies under it.
	for x := range 10 {
		for z := range 6 {
			c := vec{.55, .5, .42}
			if (x+z)%2 == 0 {
				c = vec{.16, .3, .34}
			}
			add(p, s.m.Cube, s.stone, c, vec{-1.17 + .26*float32(x), .004, -.625 + .25*float32(z)}, vec{.125, .004, .12})
		}
	}
	add(p, s.m.Cube, s.stone, vec{.24, .1, .065}, vec{0, 1.1, -1.7}, vec{3.2, 1.1, .2})
}

func pour(s *set, p *gfx.FramePacket, tick int, on bool) error {
	s.garden(p)
	s.eye, s.at = vec{1.35, 2, 2.35}, vec{-.05, .66, -.25}
	ball := vec{.62, .3, .1}
	add(p, s.m.Sphere, s.stone, vec{.6, .16, .07}, ball, vec{.3, .3, .3})
	add(p, s.m.Cube, s.stone, vec{.4, .36, .3}, vec{-.45, 1.62, -1.25}, vec{.16, .05, .32})
	if !on {
		return nil
	}
	step := render.LiquidStep{Seconds: 1. / 60, Shapes: append(walls(), render.LiquidShape{Center: ball, Radius: .3, Friction: .05}),
		Sources: []render.LiquidSource{{Position: vec{-.45, 1.75, -.96}, Velocity: vec{0, -.2, 1.5}, Radius: .11}}}
	if tick == 0 {
		step.Reset = true
		step.Blocks = []render.LiquidBlock{{Min: basin[0], Max: vec{basin[1][0], .36, basin[1][2]}}}
	}
	return s.flow(p, step, tick)
}

// splash drops a block of water next to a turning paddle.
func splash(s *set, p *gfx.FramePacket, tick int, on bool) error {
	s.garden(p)
	s.eye, s.at = vec{-1.2, 1.8, 2.5}, vec{.05, .62, 0}
	posts := []vec{{.1, .5, -.3}, {.5, .5, .25}}
	shapes := walls()
	for _, q := range posts {
		add(p, s.m.Cube, s.stone, vec{.5, .47, .42}, q, vec{.09, .5, .09})
		shapes = append(shapes, render.LiquidShape{Type: render.LiquidBox, Center: q, Half: vec{.09, .5, .09}, Friction: .1})
	}
	if !on {
		return nil
	}
	step := render.LiquidStep{Seconds: 1. / 60, Shapes: shapes}
	if tick == 0 {
		step.Reset = true
		step.Blocks = []render.LiquidBlock{{Min: basin[0], Max: vec{basin[1][0], .16, basin[1][2]}},
			{Min: vec{-1.3, .2, -.7}, Max: vec{-.55, 1.35, .7}, Velocity: vec{1.6, 0, 0}}}
	}
	return s.flow(p, step, tick)
}

func (s *set) flow(p *gfx.FramePacket, step render.LiquidStep, tick int) error {
	if tick != s.shown || tick == 0 && !s.poured {
		if err := s.liquid.Step(step); err != nil {
			return err
		}
		s.shown, s.poured = tick, true
	}
	s.liquid.Append(p)
	return nil
}
