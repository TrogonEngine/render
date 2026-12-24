package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// sheets are three uses of cloth: a flag, a cape on a walking figure and a
// table cloth.
type sheets struct {
	flag, cape, table   *render.Cloth
	flagMat, red, linen gfx.MaterialID
	metal               gfx.MaterialID
	figure              gfx.MeshID
	round               gfx.MeshID // a cylinder of radius and half height 1
	flagAt, tableAt     vec
}

// weave is a grid whose points at gives in metres for u and v from 0 to 1.
func weave(nx, ny int, at func(u, v float64) vec) *gfx.MeshData {
	m := &gfx.MeshData{Label: "weave", Format: gfx.MeshPosNormalUVTangent}
	for j := range ny + 1 {
		for i := range nx + 1 {
			u, v := float64(i)/float64(nx), float64(j)/float64(ny)
			p := at(u, v)
			m.Vertices = append(m.Vertices, p[0], p[1], p[2], 0, 0, 1, float32(u), float32(v), 1, 0, 0, 1)
		}
	}
	for j := range ny {
		for i := range nx {
			a := uint32(j*(nx+1) + i)
			b := a + uint32(nx) + 1
			if (i+j)%2 == 0 {
				m.Indices = append(m.Indices, a, b, b+1, a, b+1, a+1)
			} else {
				m.Indices = append(m.Indices, a, b, a+1, a+1, b, b+1)
			}
		}
	}
	return m
}

func cylinder(around int) *gfx.MeshData {
	m := &gfx.MeshData{Label: "cylinder", Format: gfx.MeshPosNormal}
	add := func(x, y, z, nx, ny, nz float32) { m.Vertices = append(m.Vertices, x, y, z, nx, ny, nz) }
	for i := range around + 1 {
		s, c := math.Sincos(2 * math.Pi * float64(i) / float64(around))
		x, z := float32(c), float32(s)
		add(x, -1, z, x, 0, z)
		add(x, 1, z, x, 0, z)
		add(x, -1, z, 0, -1, 0)
		add(x, 1, z, 0, 1, 0)
		if i > 0 {
			a, b := uint32(4*i-4), uint32(4*i)
			m.Indices = append(m.Indices, a, a+1, b+1, a, b+1, b, 2, a+2, b+2, 3, b+3, a+3)
		}
	}
	return m
}

func (s *set) linens() (err error) {
	c := &s.sheets
	c.flagAt, c.tableAt = vec{-2.3, 0, -1.3}, vec{2.05, 0, -.35}
	// The hoist hangs on the pole, and U runs away from it.
	flag := weave(48, 30, func(u, v float64) vec { return vec{float32(u) * 1.7, 3.4 - float32(v)*1.05, 0} })
	var hoist []render.ClothPin
	for j := 0; j <= 30; j += 6 {
		hoist = append(hoist, render.ClothPin{Vertex: uint32(j * 49)})
	}
	if c.flag, err = s.r.NewCloth(render.ClothDesc{Mesh: flag, Pins: hoist, Weight: .11, SelfCollision: true}); err != nil {
		return err
	}
	// The cape lies around the shoulders in pleats and widens downwards.
	cape := weave(72, 48, func(u, v float64) vec {
		at := (u - .5) * (2.5 - .9*v)
		s, k := math.Sincos(at)
		r := .2 + .24*v + .022*math.Cos(12*math.Pi*u) // pleats
		return vec{float32(r * s * 1.12), 1.475 - float32(.075*math.Abs(s)*(1-v)) - float32(v)*1.2, .0 - float32((r-.06)*k)}
	})
	var neck []render.ClothPin
	for i := range uint32(73) {
		neck = append(neck, render.ClothPin{Vertex: i})
	}
	if c.cape, err = s.r.NewCloth(render.ClothDesc{Mesh: cape, Pins: neck, Weight: .3, Thickness: .014, SelfCollision: true, Damping: .6}); err != nil {
		return err
	}
	linen := weave(64, 64, func(u, v float64) vec { return vec{float32(u-.5) * 1.75, 0, float32(v-.5) * 1.75} })
	turned := mgl32.Translate3D(c.tableAt[0], .84, c.tableAt[2]).Mul4(mgl32.HomogRotate3DY(.35))
	if c.table, err = s.r.NewCloth(render.ClothDesc{Mesh: linen, Start: turned, Weight: .25, SelfCollision: true, Damping: 1.2, Thickness: .008}); err != nil {
		return err
	}
	if c.figure, err = s.r.CreateMesh(figureMesh()); err != nil {
		return err
	}
	if c.round, err = s.r.CreateMesh(cylinder(48)); err != nil {
		return err
	}
	stripes := make([]byte, 0, 64*64*4)
	for y := range 64 {
		for x := range 64 {
			col := [4]byte{214, 208, 190, 255}
			if y/11%2 == 0 {
				col = [4]byte{24, 74, 122, 255}
			}
			if x < 22 {
				col = [4]byte{182, 52, 34, 255}
			}
			stripes = append(stripes, col[:]...)
		}
	}
	pic, err := s.r.UploadTexture(&gfx.TextureData{Label: "flag", Width: 64, Height: 64, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{stripes}})
	if err != nil {
		return err
	}
	for _, m := range []struct {
		to *gfx.MaterialID
		d  gfx.MaterialDesc
	}{
		{&c.flagMat, gfx.MaterialDesc{Textures: gfx.MaterialTextures{BaseColor: pic}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .8, Sheen: .3}}},
		{&c.red, gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.42, .03, .035, 1}, Roughness: .72, Sheen: .6}}},
		{&c.linen, gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.80, .77, .70, 1}, Roughness: .85, Sheen: .4}}},
		{&c.metal, gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.62, .6, .56, 1}, Roughness: .35, Metallic: 1}}},
	} {
		m.d.Label, m.d.DoubleSided = "cloth", m.to != &c.metal
		if *m.to, err = s.r.CreateMaterial(&m.d); err != nil {
			return err
		}
	}
	return nil
}

func sheetStage(s *set, p *gfx.FramePacket, _ bool) {
	c := &s.sheets
	s.eye, s.at, s.fov = vec{.35, 1.75, 5.3}, vec{-.1, 1.38, 0}, .74
	daylight(p, -145, 36, 16)
	p.Environment.Exposure = .72
	add(p, s.m.Cube, s.ground, vec{.34, .32, .29}, vec{0, -.5, 0}, vec{400, .5, 400})
	wind := vec{3.4, 0, .5}
	add(p, c.round, c.metal, vec{1, 1, 1}, c.flagAt.Add(vec{-.025, 1.8, 0}), vec{.025, 1.8, .025})
	add(p, s.m.Sphere, c.metal, vec{1, 1, 1}, c.flagAt.Add(vec{-.025, 3.63, 0}), vec{.045, .045, .045})
	// A round table with a bowl of fruit.
	add(p, c.round, s.paint, vec{.3, .2, .13}, c.tableAt.Add(vec{0, .79, 0}), vec{.535, .018, .535})
	add(p, c.round, s.paint, vec{.24, .16, .11}, c.tableAt.Add(vec{0, .4, 0}), vec{.045, .4, .045})
	add(p, c.round, s.paint, vec{.24, .16, .11}, c.tableAt.Add(vec{0, .015, 0}), vec{.26, .015, .26})
	for i, f := range []vec{{-.1, .885, .08}, {.07, .88, .12}, {.0, .89, -.06}} {
		add(p, s.m.Sphere, s.paint, []vec{{.7, .2, .06}, {.72, .5, .08}, {.38, .5, .1}}[i], c.tableAt.Add(f), vec{.07, .066, .07})
	}
	var top []render.ClothCollider
	for k := range 6 { // a round board from six bars
		top = append(top, render.ClothCollider{Position: c.tableAt.Add(vec{0, .79, 0}), Rotation: mgl32.QuatRotate(float32(k)*math.Pi/6, vec{0, 1, 0}),
			Half: vec{.53, .004, .14}, Radius: .016, Friction: .5})
	}
	// The figure walks past.
	const pace = 1.45
	phase := s.seconds * pace / (walkSpeed * walkSteps / walkRate)
	where := mgl32.HomogRotate3DY(math.Pi/2 + .5)
	where = mgl32.Translate3D(-.15, 0, .55).Mul4(where).Mul4(mgl32.Translate3D(0, 0, float32(s.seconds-2.45)*pace))
	joints := walking(phase-math.Floor(phase), .46).matrices()
	palette, m := p.AddPalette(jointCount)
	copy(m, joints[:])
	p.Instances = append(p.Instances, gfx.Instance{Mesh: c.figure, Material: s.paint, Color: mgl32.Vec4{.25, .27, .32, 1}, Transform: where, Palette: palette})
	var body []render.ClothCollider
	for j, b := range skeleton {
		if j == footL || j == footR {
			continue
		}
		at := where.Mul4(joints[j])
		limb := render.ClothCapsule(mgl32.TransformCoordinate(b.a, at), mgl32.TransformCoordinate(b.b, at), max(b.ra, b.rb), .15)
		body = append(body, limb)
	}
	at := where.Mul4(joints[trunk])
	body = append(body, render.ClothCapsule(mgl32.TransformCoordinate(vec{-.13, 1.4, 0}, at), mgl32.TransformCoordinate(vec{.13, 1.4, 0}, at), .09, .15))
	floor := render.ClothCollider{Position: vec{0, -1, 0}, Half: vec{50, 1, 50}, Friction: .4}
	body = append(body, floor)
	for _, x := range []struct {
		c   *render.Cloth
		f   render.ClothFrame
		mat gfx.MaterialID
	}{
		{c.flag, render.ClothFrame{Attachments: []mgl32.Mat4{mgl32.Translate3D(c.flagAt.Elem())}, Wind: wind.Mul(1.5), Gust: .3}, c.flagMat},
		{c.cape, render.ClothFrame{Attachments: []mgl32.Mat4{at}, Colliders: body, Wind: wind.Mul(.12), Gust: .8}, c.red},
		{c.table, render.ClothFrame{Colliders: append(top, floor), Wind: wind.Mul(.12), Gust: .5}, c.linen},
	} {
		x.f.Seconds = s.seconds
		if err := x.c.Step(x.f); err != nil {
			panic(err)
		}
		p.Instances = append(p.Instances, gfx.Instance{Mesh: x.c.Mesh(), Material: x.mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: x.c.Transform()})
	}
	for i := range p.Instances {
		p.Instances[i].MotionID = uint64(i + 1)
	}
}
