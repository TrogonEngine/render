package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
)

type vec = mgl32.Vec3

// A set is what the shots are taken of.
type set struct {
	r     *render.Renderer
	m     testscene.Meshes
	metal gfx.MaterialID
	glow  gfx.MaterialID // shows its colour as light

	eye, at vec
	fov     float32
	seconds float64
	optics  gfx.Optics
	lens    gfx.Lens
}

func newSet(r *render.Renderer) (*set, error) {
	s := &set{r: r}
	var err error
	if s.m, err = testscene.Upload(r); err != nil {
		return nil, err
	}
	if s.metal, err = r.CreateMaterial(&gfx.MaterialDesc{Label: "metal", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .28, Metallic: 1}}); err != nil {
		return nil, err
	}
	s.glow, err = r.CreateMaterial(&gfx.MaterialDesc{Label: "glow", Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}})
	return s, err
}

func hash(i, j int) float32 {
	x := uint32(i*7919+j*104729) * 2654435761
	x ^= x >> 15
	x *= 2246822519
	x ^= x >> 13
	return float32(x%65536) / 65536
}

func (s *set) put(p *gfx.FramePacket, mesh gfx.MeshID, mat gfx.MaterialID, color, at, size vec, turn ...mgl32.Mat4) {
	tr := mgl32.Translate3D(at[0], at[1], at[2])
	for _, m := range turn {
		tr = tr.Mul4(m)
	}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1), Transform: tr.Mul4(mgl32.Scale3D(size[0], size[1], size[2]))})
}

func (s *set) box(p *gfx.FramePacket, color, at, size vec, turn ...mgl32.Mat4) {
	s.put(p, s.m.Cube, 0, color, at, size.Mul(.5), turn...)
}

func (s *set) ball(p *gfx.FramePacket, color, at vec, radius float32) {
	s.put(p, s.m.Sphere, 0, color, at, vec{radius, radius, radius})
}

func (s *set) tree(p *gfx.FramePacket, at vec, i int) {
	s.box(p, vec{.16, .1, .06}, at.Add(vec{0, 1.6, 0}), vec{.28, 3.2, .28})
	for k := range 14 {
		a := float64(k) * 2.4
		h := hash(i, k+50)
		c := vec{.12 + .1*h, .3 + .16*hash(i, k+80), .07}
		s.ball(p, c, at.Add(vec{float32(math.Cos(a)) * 1.1 * h, 3.1 + 1.9*float32(k)/14, float32(math.Sin(a)) * 1.1 * h}), .55+.35*hash(i, k+20))
	}
}

var walls = []vec{{.72, .3, .18}, {.78, .62, .38}, {.34, .47, .5}, {.8, .75, .66}, {.55, .22, .2}, {.42, .55, .38}}

// street runs north between houses, with shops, lamps, trees and people.
func (s *set) street(p *gfx.FramePacket, lit bool) {
	s.box(p, vec{.075, .075, .085}, vec{0, -.5, -40}, vec{9, 1, 140})
	for i := range 14 {
		s.box(p, vec{.75, .72, .6}, vec{0, .005, 12 - 8*float32(i)}, vec{.18, .012, 3})
	}
	for _, side := range []float32{-1, 1} {
		s.box(p, vec{.36, .34, .32}, vec{side * 6.5, -.42, -40}, vec{4, 1.1, 140})
		for i := range 9 {
			k := i
			if side > 0 {
				k += 20
			}
			z := 10 - 11*float32(i)
			h := 7 + 6*hash(k, 1)
			c := walls[(i*2+int(side+1))%len(walls)]
			x := side * 12
			s.box(p, c, vec{x, h / 2, z}, vec{7, h, 10.6})
			s.box(p, c.Mul(.55), vec{x, h + .15, z}, vec{7.6, .5, 11})
			for row := range int(h/2.7) - 1 {
				for col := range 3 {
					y, zz := 4.1+2.7*float32(row), z-3.4+3.4*float32(col)
					s.box(p, vec{.85, .82, .75}, vec{side * 8.5, y, zz}, vec{.12, 1.7, 1.35})
					glass := vec{.03, .045, .06}
					mat := gfx.MaterialID(0)
					if lit && hash(k*31+row*7, col) > .45 {
						glass, mat = vec{2.6, 1.6, .7}.Mul(.5+hash(k, row+col)), s.glow
					}
					s.put(p, s.m.Cube, mat, glass, vec{side * 8.44, y, zz}, vec{.03, .72, .54})
				}
			}
			awning := walls[(i+3)%len(walls)]
			for j := range 8 {
				col := awning
				if j%2 == 0 {
					col = vec{.85, .83, .78}
				}
				s.box(p, col, vec{side * 7.8, 2.75, z - 3.5 + float32(j)}, vec{1.6, .08, 1}, mgl32.HomogRotate3DZ(side*-.35))
			}
			s.box(p, vec{.05, .06, .07}, vec{side * 8.48, 1.25, z}, vec{.1, 2.1, 8})
		}
		for i := range 5 {
			z := 3 - 17*float32(i)
			if side > 0 {
				z -= 8
			}
			s.box(p, vec{.05, .055, .05}, vec{side * 4.9, 2.1, z}, vec{.13, 4.4, .13})
			s.box(p, vec{.05, .055, .05}, vec{side * 4.55, 4.3, z}, vec{.8, .1, .1})
			c := vec{.9, .87, .8}
			mat := gfx.MaterialID(0)
			if lit {
				c, mat = vec{42, 27, 13}, s.glow
				p.Lights = append(p.Lights, gfx.Light{Position: vec{side * 4.2, 3.9, z}, Color: vec{1, .66, .36}, Intensity: 26, Range: 16})
			}
			s.put(p, s.m.Sphere, mat, c, vec{side * 4.2, 4.12, z}, vec{.17, .17, .17})
			s.tree(p, vec{side * 5.3, 0, z - 6}, i+int(side)*10)
		}
		for i := range 9 {
			x, z := side*(5.4+2.2*hash(i, 61)), 4-5.2*float32(i)-3*hash(i, 62)
			c := walls[(i+int(side)+1)%len(walls)]
			s.box(p, vec{.08, .08, .12}, vec{x, .5, z}, vec{.3, .8, .24})
			s.box(p, c, vec{x, 1.15, z}, vec{.46, .66, .28})
			s.ball(p, vec{.6, .4, .3}, vec{x, 1.64, z}, .15)
		}
	}
	// A van, with its lights on in the evening.
	s.box(p, vec{.72, .1, .06}, vec{-2.2, 1.15, -13}, vec{1.9, 1.5, 4.2})
	s.box(p, vec{.04, .05, .07}, vec{-2.2, 1.5, -10.95}, vec{1.6, .55, .2})
	s.box(p, vec{.75, .73, .68}, vec{-2.2, 1.95, -13}, vec{1.7, .16, 4})
	for _, x := range []float32{-2.95, -1.45} {
		c, mat := vec{.8, .8, .75}, gfx.MaterialID(0)
		if lit {
			c, mat = vec{90, 80, 62}, s.glow
		}
		s.put(p, s.m.Sphere, mat, c, vec{x, .78, -10.9}, vec{.13, .13, .13})
		for _, z := range []float32{-11.7, -14.4} {
			s.ball(p, vec{.02, .02, .02}, vec{x + .02, .36, z}, .37)
		}
	}
}

func sunFrom(azimuth, elevation float64) vec {
	a, e := azimuth*math.Pi/180, elevation*math.Pi/180
	return vec{float32(-math.Sin(a) * math.Cos(e)), float32(-math.Sin(e)), float32(math.Cos(a) * math.Cos(e))}
}

// day, low sun and evening over the street.
func (s *set) day(p *gfx.FramePacket) {
	s.street(p, false)
	p.Environment.Air = gfx.Air{Density: 1}
	p.Environment.Daylight = gfx.Daylight{StarAngle: .6}
	p.Sun = gfx.DirectionalLight{Direction: sunFrom(-140, 48), Color: vec{2.6, 2.5, 2.4}, Shadows: true, ShadowDistance: 90}
	s.eye, s.at, s.fov = vec{1.4, 2.1, 9}, vec{-.6, 2.7, -12}, .95
}

func (s *set) low(p *gfx.FramePacket) {
	s.day(p)
	p.Sun.Direction = sunFrom(7, 11)
	p.Environment.Exposure = 1.3
	s.eye, s.at = vec{-1.2, 1.8, 9}, vec{.6, 4.2, -12}
}

// aside is the low sun away from the middle, where flare spreads out.
func (s *set) aside(p *gfx.FramePacket) {
	s.low(p)
	s.eye, s.at = vec{-2.6, 1.8, 9}, vec{6.2, 1.6, -12}
}

func (s *set) evening(p *gfx.FramePacket) {
	s.street(p, true)
	p.Environment.Air = gfx.Air{Density: 1}
	p.Environment.Daylight = gfx.Daylight{StarAngle: .6}
	p.Environment.Exposure = 1.6
	p.Sun = gfx.DirectionalLight{Direction: sunFrom(-60, -6), Color: vec{2.6, 2.5, 2.4}}
	p.Moon = gfx.DirectionalLight{Direction: sunFrom(130, 40), Color: vec{.03, .04, .07}, Shadows: true}
	s.eye, s.at, s.fov = vec{1.4, 1.9, 7}, vec{-.9, 2.5, -12}, .95
}

// loft is a dark room with a window on the bright street.
func (s *set) loft(p *gfx.FramePacket) {
	s.day(p)
	s.eye, s.at, s.fov = vec{16.2, 5.1, -8.9}, vec{0, 4.1, -13.2}, 1.05
	// The house behind the camera is hollow: leave the street's out.
	kept := p.Instances[:0]
	for _, in := range p.Instances {
		at := in.Transform.Col(3)
		if at[0] > 8 && at[2] < -5 && at[2] > -20 {
			continue
		}
		kept = append(kept, in)
	}
	p.Instances = kept
	outside := len(kept)
	p.Environment.Exposure = 2.2
	plaster, wood := vec{.62, .57, .5}, vec{.3, .17, .09}
	s.box(p, wood, vec{13.5, 2.9, -12}, vec{9, .2, 11})
	s.box(p, plaster, vec{13.5, 7.1, -12}, vec{9.4, .3, 11.4})
	s.box(p, plaster, vec{13.5, 5, -17.6}, vec{9.4, 4.4, .3})
	s.box(p, plaster, vec{13.5, 5, -6.4}, vec{9.4, 4.4, .3})
	s.box(p, plaster, vec{18.1, 5, -12}, vec{.3, 4.4, 11.4})
	s.box(p, plaster, vec{9, 3.4, -12}, vec{.3, 1, 11})
	s.box(p, plaster, vec{9, 6.75, -12}, vec{.3, .6, 11})
	s.box(p, plaster, vec{9, 5, -16.7}, vec{.3, 4, 2})
	s.box(p, plaster, vec{9, 5, -8}, vec{.3, 4, 3})
	for i := range 4 {
		s.box(p, wood, vec{9, 5.2, -9.5 - 2.05*float32(i)}, vec{.16, 2.7, .12})
	}
	s.box(p, wood, vec{9, 5.6, -12.5}, vec{.14, .1, 6.3})
	// A shelf of books on the far wall, a table with fruit, a chair.
	for row := range 4 {
		y := 3.5 + .72*float32(row)
		s.box(p, wood, vec{13.2, y, -17.2}, vec{4.4, .07, .5})
		for i := range 26 {
			c := walls[(i*5+row)%len(walls)].Mul(.5 + .5*hash(i, row))
			h := .38 + .2*hash(i, row+7)
			s.box(p, c, vec{11.15 + .16*float32(i), y + h/2 + .03, -17.2}, vec{.13, h, .36})
		}
	}
	s.box(p, wood.Mul(1.3), vec{12.6, 3.95, -12.6}, vec{2.4, .1, 1.5})
	for _, x := range []float32{11.55, 13.65} {
		for _, z := range []float32{-13.2, -12} {
			s.box(p, wood, vec{x, 3.45, z}, vec{.1, .95, .1})
		}
	}
	fruit := []vec{{.75, .3, .03}, {.7, .08, .05}, {.45, .55, .08}, {.8, .55, .06}}
	for i := range 6 {
		s.ball(p, fruit[i%4], vec{12.2 + .24*float32(i%3), 4.12, -12.7 + .25*float32(i/3)}, .125)
	}
	s.put(p, s.m.Sphere, s.metal, vec{.95, .7, .4}, vec{13.2, 4.22, -12.5}, vec{.22, .22, .22})
	s.box(p, vec{.55, .1, .08}, vec{15, 3.02, -13.5}, vec{3.4, .03, 3})
	// The sky's light passes walls here, so the room's colours stand in for
	// the dark.
	for i := range p.Instances[outside:] {
		c := &p.Instances[outside+i].Color
		*c = c.Vec3().Mul(.05).Vec4(c[3])
	}
}
