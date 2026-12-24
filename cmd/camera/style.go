package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// garden is the street on a day in spring, from the pavement, with leaves,
// flowers and bricks for a painter.
func garden(s *set, p *gfx.FramePacket) {
	s.day(p)
	s.eye, s.at, s.fov = vec{2.6, 1.9, 5}, vec{5.6, 1.9, -6}, .95
	petals := []vec{{.8, .12, .1}, {.85, .6, .08}, {.75, .3, .55}, {.85, .82, .75}, {.35, .2, .6}}
	for i := range 2600 {
		a, b, c := hash(i, 5), hash(i, 6), hash(i, 7)
		turn := mgl32.HomogRotate3DY(9 * a).Mul4(mgl32.HomogRotate3DX(7 * b))
		switch {
		case i < 1500: // leaves of the two near trees
			at := vec{5.3, 4, -11 + 15*float32(i%2)}
			up, angle := 2*b-1, 2*math.Pi*float64(c)
			r := float32(math.Sqrt(float64(1-up*up))) * (1.55 + .3*a)
			at = at.Add(vec{r * float32(math.Cos(angle)), 1.6 * up, r * float32(math.Sin(angle))})
			s.box(p, vec{.1 + .28*c, .26 + .3*a, .05}, at, vec{.3, .05, .2}, turn)
		case i < 2100: // flowers along the kerb
			at := vec{4.75 + .5*a, .2 + .4*b, 4 - 17*c}
			s.box(p, petals[i%len(petals)], at, vec{.13, .1, .13}, turn)
			s.box(p, vec{.08, .22 + .2*a, .05}, at.Sub(vec{0, .22, 0}), vec{.1, .34, .05}, turn)
		default: // bricks that stand out of the walls
			at := vec{8.47, .25 * float32(int(4+26*b)), 5 - .5*float32(int(40*c))}
			s.box(p, walls[2+i%2].Mul(.6+.5*a), at, vec{.06, .2, .44})
		}
	}
}

var styleShots = []shot{
	look(garden, render.PostProcess{Saturation: .15, Painterly: gfx.Painterly{Strength: 1, Size: 9}}),
	look((*set).evening, render.PostProcess{Painterly: gfx.Painterly{Strength: 1, Size: 7, Stretch: .5}, Ink: gfx.Ink{Strength: .8}}),
	look((*set).day, render.PostProcess{ExposureEV: .4, Ink: gfx.Ink{Strength: 1, Hatching: 1, Paper: 1, Color: mgl32.Vec3{.05, .035, .03}}}),
	look((*set).day, render.PostProcess{Ink: gfx.Ink{Strength: 1, Hatching: .6, Paper: .35}}),
	look((*set).evening, render.PostProcess{ExposureEV: .3, PixelArt: gfx.PixelArt{Strength: 1, Size: 6, Levels: 7, Dither: .8}}),
	look((*set).day, render.PostProcess{Ink: gfx.Ink{Strength: 1, Width: 2.4}, Halftone: gfx.Halftone{Strength: 1, Size: 8}}),
}
