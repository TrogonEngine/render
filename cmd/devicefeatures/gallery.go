package main

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/trogonengine/core/contracts/gfx"
)

const galleryLamps = 14

// gallery is a long room with painted walls, pictures and sculptures under
// area lights with shadows: every pixel costs much, and few hold detail.
func (s *set) gallery() error {
	rng := rand.New(rand.NewPCG(9, 2))
	mat := func(label string, c vec, rough, metal float32, tex gfx.TextureID, glow vec) (gfx.MaterialID, error) {
		return s.r.CreateMaterial(&gfx.MaterialDesc{Label: label, Textures: gfx.MaterialTextures{BaseColor: tex},
			Params: gfx.MaterialParams{BaseColor: c.Vec4(1), Roughness: rough, Metallic: metal, Emissive: glow}})
	}
	var err error
	make := func(label string, c vec, rough, metal float32, tex gfx.TextureID, glow vec) (id gfx.MaterialID) {
		if err == nil {
			id, err = mat(label, c, rough, metal, tex, glow)
		}
		return id
	}
	one := vec{1, 1, 1}
	paint := make("paint", vec{.62, .60, .56}, .8, 0, 0, vec{})
	floor := make("floor", vec{.30, .27, .24}, .35, 0, 0, vec{})
	frame := make("frame", vec{.10, .07, .05}, .4, 0, 0, vec{})
	bronze := make("bronze", vec{.55, .33, .16}, .3, 1, 0, vec{})
	marble := make("marble", vec{.80, .78, .74}, .25, 0, 0, vec{})
	glow := make("glow", one, .5, 0, 0, vec{6, 5.4, 4.6})
	const long = 14.
	s.add(s.m.Cube, paint, one, vec{0, 4.1, -long}, vec{4, .1, long + 2}, 0)
	s.add(s.m.Cube, paint, vec{.8, .5, .42}, vec{0, 2, -2*long - 1}, vec{4, 2.1, .1}, 0)
	for _, side := range []float32{-1, 1} {
		s.add(s.m.Cube, paint, one, vec{side * 4, 2, -long}, vec{.1, 2.1, long + 2}, 0)
		s.add(s.m.Cube, frame, one, vec{side * 3.89, .08, -long}, vec{.02, .1, long + 2}, 0)
	}
	for i := range 30 {
		for j := range 8 {
			tint := .82 + .18*rng.Float32()
			s.add(s.m.Cube, floor, vec{tint, tint, tint}, vec{-3.5 + float32(j), -.05, 1.5 - float32(i)}, vec{.495, .05, .495}, 0)
		}
	}
	inks := []vec{{.42, .08, .07}, {.07, .16, .30}, {.08, .24, .15}, {.45, .30, .12}, {.20, .10, .22}}
	for i := range 14 {
		tex, e := s.cover(rng, inks[i%len(inks)])
		if e != nil {
			return e
		}
		picture := make(fmt.Sprintf("picture%d", i), one, .6, 0, tex, vec{})
		x, z := 3.86*float32(1-2*(i%2)), -1.5-3.6*float32(i/2)
		s.add(s.m.Cube, frame, one, vec{x, 1.75, z}, vec{.03, .82, .62}, 0)
		s.add(s.m.Cube, picture, one, vec{x - .02*float32(1-2*(i%2)), 1.75, z}, vec{.03, .75, .55}, 0)
		if i%2 == 0 {
			stand := vec{1.5 * float32(i%4-1), .45, z - 1.8}
			s.add(s.m.Cube, marble, one, stand, vec{.3, .45, .3}, 0)
			s.add(s.m.Sphere, []gfx.MaterialID{bronze, marble}[i/2%2], one, stand.Add(vec{0, .82, 0}), vec{.36, .36, .36}, 0)
		}
	}
	for i := range galleryLamps {
		s.add(s.m.Cube, glow, one, galleryLamp(i).Add(vec{0, .03, 0}), vec{.6, .02, .12}, 0)
	}
	return err
}

func galleryLamp(i int) vec { return vec{1.9 * float32(2*(i%2)-1), 3.94, -.8 - 3.6*float32(i/2)} }

// visit walks through the gallery and looks around.
func visit(s *set, p *gfx.FramePacket, at int) {
	p.Instances = append(p.Instances, s.things...)
	for i := range galleryLamps {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightRect, Position: galleryLamp(i), Direction: vec{0, -1, 0}, Up: vec{0, 0, 1},
			Color: vec{1, .92, .8}, Intensity: 9, Range: 9, Width: 1.2, Height: .24, Shadows: i < 10})
	}
	p.Sun.Ambient = .3
	p.Environment = gfx.Environment{Sky: gfx.Sky{Zenith: vec{.2, .2, .22}, Horizon: vec{.25, .24, .22}, Ground: vec{.1, .09, .08}}, Bloom: .05}
	turn := .3 * float32(math.Sin(float64(at)*.012))
	s.eye = vec{-.4, 1.6, 1 - .015*float32(at%240)}
	s.at = s.eye.Add(vec{float32(math.Sin(float64(turn))), -.06, -float32(math.Cos(float64(turn)))})
}

// rates reports how much of the picture was shaded.
func (s *set) rates() string {
	n, err := s.r.ShadingRates(0)
	if err != nil {
		return err.Error()
	}
	tiles, shaded := 0, 0.
	for rate, k := range n {
		w, h := rate.Block()
		tiles += k
		shaded += float64(k) / float64(w*h)
	}
	return fmt.Sprintf("tiles by rate %v, %.0f %% of the runs", n, 100*shaded/float64(max(tiles, 1)))
}
