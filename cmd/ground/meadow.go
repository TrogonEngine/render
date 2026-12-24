package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// meadow is 115,000 blades of grass in the wind, with a walker and a ball
// going through.
type meadow struct {
	tuft  [3]gfx.MeshID
	blade gfx.MaterialID
	earth gfx.MaterialID
}

// tuftMesh is a square metre of single blades.
func tuftMesh(seed, blades int) *gfx.MeshData {
	m := &gfx.MeshData{Label: "tuft", Format: gfx.MeshPosNormalUVTangent}
	for b := range blades {
		h := func(k int) float64 { return hash(seed*4096+b, k) }
		x, z := h(1)-.5, h(2)-.5
		s, c := math.Sincos(2 * math.Pi * h(3))
		tall, wide := .26+.26*h(4), .0045+.004*h(5)
		curve := .10 + .16*h(6)
		first := uint32(len(m.Vertices) / 12)
		const parts = 5
		for i := range parts + 1 {
			v := float64(i) / parts
			w := wide * (1 - .92*v*v)
			lean := curve * v * v
			for side := range 2 {
				e := float64(2*side-1) * w
				px, pz := x+c*e+s*lean, z-s*e+c*lean
				// Normals between the blade's own and straight up light a
				// meadow as one soft surface.
				n := vec{float32(s * .55), .85, float32(c * .55)}.Normalize()
				m.Vertices = append(m.Vertices, float32(px), float32(tall*v), float32(pz), n[0], n[1], n[2], float32(side), float32(v), float32(c), 0, float32(-s), 1)
			}
			if i > 0 {
				a := first + uint32(2*i-2)
				m.Indices = append(m.Indices, a, a+1, a+3, a, a+3, a+2)
			}
		}
	}
	return m
}

func (s *set) grow() (err error) {
	c := &s.meadow
	for i := range c.tuft {
		if c.tuft[i], err = s.r.CreateMesh(tuftMesh(i+1, 200)); err != nil {
			return err
		}
	}
	shade := make([]byte, 0, 4*32)
	for y := range 32 {
		v := float64(y) / 31
		shade = append(shade, byte(255*(.28+.72*v)), byte(255*(.30+.70*v)), byte(255*(.30+.45*v)), 255)
	}
	pic, err := s.r.UploadTexture(&gfx.TextureData{Label: "blade", Width: 1, Height: 32, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{shade}})
	if err != nil {
		return err
	}
	if c.blade, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "grass", DoubleSided: true, Wind: gfx.WindBend{Bend: .22, Flutter: .02, Push: 5.5},
		Textures: gfx.MaterialTextures{BaseColor: pic}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.30, .46, .12, 1}, Roughness: .62, Scatter: vec{.25, .35, .1}}}); err != nil {
		return err
	}
	if c.earth, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "earth", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.10, .10, .045, 1}, Roughness: 1}}); err != nil {
		return err
	}
	s.figure, err = s.r.CreateMesh(figureMesh())
	return err
}

func meadowStage(s *set, p *gfx.FramePacket, on bool) {
	c, t := &s.meadow, s.seconds
	s.eye, s.at, s.fov = vec{3.6, 2.3, -4.9}, vec{.2, .15, -.9}, .8
	daylight(p, 78, 38, 20)
	p.Environment.Exposure = .72
	p.Environment.Wind = gfx.Wind{Velocity: mgl32.Vec2{2.2, .8}, Seconds: float32(t), Gust: .6}
	add(p, s.m.Cube, c.earth, vec{1, 1, 1}, vec{0, -.5, 0}, vec{300, .5, 300})
	for z := range 24 {
		for x := range 24 {
			i := z*24 + x
			p.Instances = append(p.Instances, gfx.Instance{Mesh: c.tuft[i%3], Material: c.blade, MotionID: uint64(1000 + i), Color: mgl32.Vec4{float32(.85 + .3*hash(i, 8)), float32(.9 + .2*hash(i, 9)), 1, 1},
				Transform: mgl32.Translate3D(float32(x)-11.5, 0, float32(z)-9.5).Mul4(mgl32.HomogRotate3DY(float32(math.Pi / 2 * math.Floor(4*hash(i, 7)))))})
		}
	}
	const cycle = walkSteps / walkRate
	phase := t / cycle
	at := vec{-.75, 0, float32(2.6 - walkSpeed*t)}
	palette, m := p.AddPalette(jointCount)
	joints := walking(phase, .46).matrices()
	copy(m, joints[:])
	where := mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.HomogRotate3DY(math.Pi))
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.figure, Material: s.paint, Color: mgl32.Vec4{.5, .16, .1, 1}, Palette: palette, Transform: where, MotionID: 1})
	const r = .3
	ball := vec{float32(.9 + .55*math.Sin(1.1*t)), r, float32(1.9 - 1.5*t)}
	add(p, s.m.Sphere, s.paint, vec{.62, .56, .46}, ball, vec{r, r, r}).MotionID = 2
	if on {
		p.Grass = gfx.GrassField{Size: 28, Center: vec{0, 0, 0}, Seconds: t, Recovery: 9}
		for i, j := range [2]int{shinL, shinR} {
			knee := where.Mul4(joints[j]).Mul4x1(skeleton[j].b.Vec4(1)).Vec3()
			p.Grass.Pushers = append(p.Grass.Pushers, gfx.GrassPusher{ID: uint64(i + 1), At: knee, Radius: .12})
		}
		p.Grass.Pushers = append(p.Grass.Pushers, gfx.GrassPusher{ID: 9, At: ball, Radius: r})
	}
}
