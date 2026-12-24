package main

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// library is an aisle between bookcases. Each of the 1,200 editions has a
// cover of its own: another picture and another material on the same mesh.
func (s *set) library() error {
	const editions = 1200
	rng := rand.New(rand.NewPCG(4, 7))
	books := make([]gfx.MaterialID, editions)
	inks := []vec{{.42, .08, .07}, {.07, .16, .30}, {.08, .24, .15}, {.45, .30, .12}, {.20, .10, .22}, {.13, .12, .12}, {.52, .44, .32}, {.33, .15, .07}}
	for i := range books {
		tex, err := s.cover(rng, inks[rng.IntN(len(inks))])
		if err != nil {
			return err
		}
		books[i], err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: fmt.Sprintf("book%d", i), Textures: gfx.MaterialTextures{BaseColor: tex},
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .3 + .55*rng.Float32()}})
		if err != nil {
			return err
		}
	}
	oak, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "oak", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.23, .12, .06, 1}, Roughness: .45}})
	if err != nil {
		return err
	}
	lamp, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "lamp", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Emissive: vec{5, 3.6, 2}, Roughness: .5}})
	if err != nil {
		return err
	}
	one := vec{1, 1, 1}
	const long, shelves = 9., 9
	for _, side := range []float32{-1, 1} {
		x := side * 1.75
		s.add(s.m.Cube, oak, one, vec{x + side*.2, 1.9, -long}, vec{.02, 1.95, long}, 0)
		for k := range shelves + 1 {
			s.add(s.m.Cube, oak, one, vec{x, .08 + .4*float32(k), -long}, vec{.18, .014, long}, 0)
		}
		for k := range 13 {
			s.add(s.m.Cube, oak, one, vec{x, 1.9, -1.5 * float32(k)}, vec{.185, 1.95, .02}, 0)
		}
		for k := range shelves {
			for z := float32(.04); z < 2*long-.05; {
				thick := .012 + .02*rng.Float32()
				tall, deep := .11+.07*rng.Float32(), .09+.05*rng.Float32()
				if at := float32(math.Mod(float64(z), 1.5)); at < .03 || at > 1.45 {
					z += .02
					continue
				}
				if rng.Float32() < .03 {
					z += .1 // a gap on the shelf
				}
				s.add(s.m.Cube, books[rng.IntN(editions)], one, vec{x + side*(.15-deep), .095 + .4*float32(k) + tall, -z - thick}, vec{deep, tall, thick}, 0)
				z += 2*thick + .002
			}
		}
	}
	for i := range 40 {
		for j := range 7 {
			tint := .75 + .25*rng.Float32()
			s.add(s.m.Cube, oak, vec{tint, tint, tint}, vec{-1.5 + .5*float32(j), 0, -.45 * float32(i)}, vec{.246, .02, .222}, 0)
		}
	}
	for k := range 6 {
		s.add(s.m.Sphere, lamp, one, vec{0, 3.3, -1.5 - 3*float32(k)}, vec{.13, .13, .13}, 0)
	}
	s.eye, s.at = vec{.45, 1.65, 1.1}, vec{-.35, 1.6, -6}
	return nil
}

// cover is a small picture of cloth with bands and a label.
func (s *set) cover(rng *rand.Rand, ink vec) (gfx.TextureID, error) {
	const w, h = 32, 64
	gold := vec{.78, .6, .26}
	if rng.IntN(3) == 0 {
		gold = vec{.85, .82, .74}
	}
	bands, label := 1+rng.IntN(4), 14+rng.IntN(20)
	pix := make([]byte, 0, w*h*4)
	for y := range h {
		for x := range w {
			c := ink.Mul(.85 + .3*rng.Float32())
			if d := (y + 3) % (h / bands); d < 2 || y > label && y < label+10 && (x*7+y*5)%11 < 6 {
				c = gold
			}
			for _, v := range c {
				pix = append(pix, byte(255*math.Pow(float64(min(v, 1)), 1/2.2)))
			}
			pix = append(pix, 255)
		}
	}
	mips := [][]byte{pix}
	for mw, mh := w, h; mw > 1; {
		src := mips[len(mips)-1]
		nw, nh := mw/2, mh/2
		out := make([]byte, nw*nh*4)
		for y := range nh {
			for x := range nw {
				for c := range 4 {
					a, b := (2*y*mw+2*x)*4+c, ((2*y+1)*mw+2*x)*4+c
					out[(y*nw+x)*4+c] = byte((int(src[a]) + int(src[a+4]) + int(src[b]) + int(src[b+4]) + 2) / 4)
				}
			}
		}
		mips, mw, mh = append(mips, out), nw, nh
	}
	return s.r.UploadTexture(&gfx.TextureData{Label: "cover", Width: w, Height: h, Format: gfx.FormatRGBA8UnormSRGB, Mips: mips})
}

func aisle(s *set, p *gfx.FramePacket, at int) {
	p.Instances = append(p.Instances, s.things...)
	for k := range 6 {
		p.Lights = append(p.Lights, gfx.Light{Position: vec{0, 3.05, -1.5 - 3*float32(k)}, Color: vec{1, .74, .45}.Mul(5), Range: 6})
	}
	p.Sun = gfx.DirectionalLight{Direction: vec{-.35, -.8, -.5}, Color: vec{1.2, 1.1, .95}, Shadows: true, Ambient: .25}
	p.Environment = gfx.Environment{Sky: gfx.Sky{Zenith: vec{.12, .14, .2}, Horizon: vec{.3, .26, .22}, Ground: vec{.08, .06, .04}}, Bloom: .06}
	// A step each frame, so that no pass can keep its last result.
	s.eye[2] = 1.1 - .002*float32(at)
}
