package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// both makes a material without and with a surface graph's feature.
func (s *set) both(to *[2][]gfx.MaterialID, d gfx.MaterialDesc, on func(*gfx.SurfaceGraph)) error {
	for i := range to {
		g := gfx.SurfaceGraph{Triplanar: true}
		if d.Surface != nil {
			g = *d.Surface
		}
		if i == 1 {
			on(&g)
		}
		m := d
		m.Surface = &g
		id, err := s.r.CreateMaterial(&m)
		if err != nil {
			return err
		}
		to[i] = append(to[i], id)
	}
	return nil
}

func (s *set) flakes() error {
	for _, m := range []struct {
		p gfx.MaterialParams
		g gfx.Glints
	}{
		{gfx.MaterialParams{BaseColor: mgl32.Vec4{.55, .02, .03, 1}, Metallic: .9, Roughness: .52, Clearcoat: 1, Optics: gfx.MaterialOptics{CoatRoughness: .03}},
			gfx.Glints{Density: 6e6, Spread: .06}},
		{gfx.MaterialParams{BaseColor: mgl32.Vec4{.86, .9, .97, 1}, Roughness: .62, Scatter: mgl32.Vec3{.2, .25, .35}},
			gfx.Glints{Density: 6e5, Size: .0008, Spread: .05, Colour: .3}},
		{gfx.MaterialParams{BaseColor: mgl32.Vec4{.62, .5, .8, 1}, Metallic: 1, Roughness: .72},
			gfx.Glints{Density: 2.5e5, Size: .0016, Spread: .08, Colour: .8}},
	} {
		if err := s.both(&s.flaky, gfx.MaterialDesc{Label: "flakes", Params: m.p}, func(g *gfx.SurfaceGraph) { g.Glints = &m.g }); err != nil {
			return err
		}
	}
	return nil
}

func pick(on bool) int {
	if on {
		return 1
	}
	return 0
}

// sparkles shows metallic paint, snow and glitter in low sun.
func sparkles(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{.1, .85, 2.5}, vec{0, .32, 0}, .72
	m := s.flaky[pick(on)]
	p.Sun = gfx.DirectionalLight{Direction: vec{.55, -.42, .5}, Color: vec{1.15, .92, .66}, Ambient: .5, Shadows: true}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.03, .06, .16}, Horizon: vec{.22, .20, .26}, Ground: vec{.10, .12, .17}}
	add(p, s.m.Cube, m[1], vec{1, 1, 1}, vec{0, -.5, -4}, vec{14, .5, 14})
	add(p, s.m.Sphere, m[0], vec{1, 1, 1}, vec{-.95, .42, 0}, vec{.42, .42, .42})
	add(p, s.m.Sphere, m[2], vec{1, 1, 1}, vec{.95, .42, 0}, vec{.42, .42, .42})
	add(p, s.m.Sphere, m[1], vec{1, 1, 1}, vec{0, .02, -.35}, vec{.62, .52, .5})
	for i := range 9 {
		a := float64(i) * 2.4
		r := .12 + .05*float32(math.Sin(a*3))
		add(p, s.m.Sphere, m[1], vec{1, 1, 1}, vec{float32(math.Cos(a)) * 1.7, r * .3, -1.6 + float32(math.Sin(a))}, vec{r * 1.4, r, r * 1.3})
	}
}

// rooms makes the facades of the street: plaster, brick red and glass.
func (s *set) rooms() error {
	for _, m := range []struct {
		wall vec
		room gfx.Interior
	}{
		{vec{.46, .37, .27}, gfx.Interior{Size: vec{3.4, 3, 4.5}, Panes: [2]uint8{2, 2}, Curtains: .6}},
		{vec{.36, .13, .09}, gfx.Interior{Size: vec{3.4, 3, 4.5}, Window: mgl32.Vec4{.24, .26, .76, .86}, Panes: [2]uint8{2, 3}, Curtains: .8, Seed: 3}},
		{vec{.10, .11, .12}, gfx.Interior{Size: vec{4.2, 3, 5.5}, Window: mgl32.Vec4{.02, .1, .98, .95}, Panes: [2]uint8{3, 1}, Curtains: .25, Frame: vec{.05, .05, .055}, Seed: 9}},
	} {
		m.room.Lit, m.room.LitByDay, m.room.Glow = .62, .06, .55
		if err := s.both(&s.flaky, gfx.MaterialDesc{Label: "facade", Surface: &gfx.SurfaceGraph{}, Params: gfx.MaterialParams{BaseColor: m.wall.Vec4(1), Roughness: .85}},
			func(g *gfx.SurfaceGraph) { g.Interior = &m.room }); err != nil {
			return err
		}
	}
	return nil
}

// facade is a flat wall of rooms with its lower left corner at a place. Its
// mesh has one unit of UV for each room.
func (s *set) facade(columns, rows int, w, h float32) gfx.MeshID {
	key := [2]int{columns, rows}
	if id, ok := s.walls[key]; ok {
		return id
	}
	m := paneMesh()
	for i := 0; i < len(m.Vertices); i += 12 {
		v := m.Vertices[i:]
		v[0], v[1] = (v[0]+.5)*w*float32(columns), (v[1]+.5)*h*float32(rows)
		v[6], v[7] = v[6]*float32(columns), v[7]*float32(rows)
	}
	id, err := s.r.CreateMesh(m)
	if err != nil {
		panic(err)
	}
	if s.walls == nil {
		s.walls = map[[2]int]gfx.MeshID{}
	}
	s.walls[key] = id
	return id
}

// street is a corner between houses whose fronts are single quads.
func street(day float32) func(*set, *gfx.FramePacket, bool) {
	return func(s *set, p *gfx.FramePacket, on bool) {
		s.eye, s.at, s.fov = vec{1.6, 3.9, 5.2}, vec{-2.4, 4.7, -6}, .98
		m := s.flaky[pick(on)]
		mix := func(a, b vec) vec { return a.Mul(1 - day).Add(b.Mul(day)) }
		p.Sun = gfx.DirectionalLight{Direction: vec{.50, -.62, -.55}, Color: vec{1.9, 1.7, 1.4}.Mul(max(day-.12, 0)), Ambient: 1, Shadows: true}
		p.Environment.Sky = gfx.Sky{Zenith: mix(vec{.006, .010, .028}, vec{.08, .19, .48}), Horizon: mix(vec{.022, .022, .040}, vec{.38, .47, .60}), Ground: mix(vec{.004, .004, .006}, vec{.12, .11, .10})}
		if day > 0 && day < 1 {
			p.Environment.Sky.Horizon = vec{.42, .20, .12}
		}
		house := func(i int, at vec, turn float32, columns, rows int, w float32, tint vec) {
			const h = 3
			pose := mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.HomogRotate3DY(turn))
			p.Instances = append(p.Instances, gfx.Instance{Mesh: s.facade(columns, rows, w, h), Material: m[i], Color: tint.Vec4(1), Transform: pose.Mul4(mgl32.Translate3D(0, .6, 0))})
			wide, high := w*float32(columns)/2, h*float32(rows)/2
			for _, b := range [][2]vec{{{wide, high + .6, -4.05}, {wide, high, 4}}, {{wide, .3, -4}, {wide + .06, .3, 4.1}}, {{wide, 2*high + .75, -4}, {wide + .25, .15, 4.3}}} {
				in := add(p, s.m.Cube, s.paint, vec{.42, .40, .37}, vec{}, vec{})
				in.Transform = pose.Mul4(mgl32.Translate3D(b[0][0], b[0][1], b[0][2])).Mul4(mgl32.Scale3D(b[1][0], b[1][1], b[1][2]))
			}
		}
		house(0, vec{-9.8, 0, -7}, 0, 5, 4, 3.4, vec{1, 1, 1})
		house(1, vec{-10.2, 0, 11}, math.Pi/2, 5, 5, 3.4, vec{1, 1, 1})
		house(2, vec{7.6, 0, -7.5}, 0, 3, 7, 4.2, vec{1, 1, 1})
		add(p, s.m.Cube, s.paint, vec{.10, .10, .105}, vec{0, -.1, 0}, vec{40, .1, 40})
		add(p, s.m.Cube, s.paint, vec{.30, .29, .28}, vec{-1, .03, -5.6}, vec{9.4, .07, 1.4})
		if day < .5 {
			at := vec{-3.4, 4.1, -4.4}
			add(p, s.m.Cube, s.lamp(vec{.004, .004, .005}), vec{1, 1, 1}, vec{at[0], 2, at[2]}, vec{.05, 2, .05})
			add(p, s.m.Sphere, s.lamp(vec{7, 4.4, 2.2}), vec{1, 1, 1}, at, vec{.17, .17, .17})
			p.Lights = append(p.Lights, gfx.Light{Position: at.Add(vec{0, 0, .1}), Color: vec{1, .66, .34}, Intensity: 9, Range: 16, Shadows: true, Radius: .15})
		}
	}
}

// marbled is a graph whose film swirls between two thicknesses.
func marbled(scale, thin, thick float32, mask bool) *gfx.SurfaceGraph {
	g := &gfx.SurfaceGraph{Outputs: map[string]int{}}
	node := func(op string, value float32, in ...int) int {
		g.Nodes = append(g.Nodes, gfx.PixelNode{Op: op, Value: value, Inputs: in})
		return len(g.Nodes)
	}
	num := func(v float32) int { return node("parameter", v) }
	times := func(a, b int) int { return node("multiply", 0, a, b) }
	plus := func(a, b int) int { return node("add", 0, a, b) }
	x, y, z := node("world_x", 0), node("world_y", 0), node("world_z", 0)
	u, v := times(plus(x, times(y, num(.31))), num(scale)), times(plus(z, times(y, num(.83))), num(scale))
	// One noise bends the coordinates of the next.
	bend := times(node("noise", 0, u, v), num(2.6))
	swirl := node("noise", 0, plus(times(u, num(1.7)), bend), plus(times(v, num(.8)), bend))
	fine := node("noise", 0, plus(times(u, num(5)), bend), plus(times(v, num(3)), bend))
	t := plus(times(swirl, num(.8)), times(fine, num(.2)))
	g.Outputs["film_thickness"] = node("mix", 0, num(thin), num(thick), t)
	if mask {
		r := plus(times(x, x), times(plus(z, num(-1.1)), plus(z, num(-1.1))))
		edge := node("add", 0, node("multiply", 0, r, num(-3)), plus(num(2.2), times(bend, num(.6))))
		g.Outputs["film"] = node("smoothstep", 0, edge)
	}
	return g
}

func (s *set) films() error {
	for i, m := range []gfx.MaterialParams{
		{BaseColor: mgl32.Vec4{.16, .15, .17, 1}, Metallic: 1, Roughness: .12, Optics: gfx.MaterialOptics{Film: 1, FilmIOR: 1.7, FilmThickness: 420}},
		{BaseColor: mgl32.Vec4{.012, .012, .014, 1}, Roughness: .14, Optics: gfx.MaterialOptics{Film: 1, FilmIOR: 2, FilmThickness: 380}},
		{BaseColor: mgl32.Vec4{.6, .57, .54, 1}, Metallic: 1, Roughness: .24, Optics: gfx.MaterialOptics{Film: 1, FilmIOR: 2.2, FilmThickness: 90}},
	} {
		g := marbled([]float32{3.2, 2.2, 4.5}[i], []float32{160, 90, 10}[i], []float32{720, 620, 170}[i], i == 1)
		if err := s.both(&s.flaky, gfx.MaterialDesc{Label: "film", Surface: &gfx.SurfaceGraph{}, Params: m}, func(to *gfx.SurfaceGraph) { *to = *g }); err != nil {
			return err
		}
	}
	return nil
}

// oil shows a glazed ball, a slick on wet asphalt and heated steel, each
// under a film: first of one thickness, then of a varied one.
func oil(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{0, 1.5, 3.4}, vec{0, .38, 0}, .68
	m := s.flaky[pick(on)]
	p.Sun = gfx.DirectionalLight{Direction: vec{-.35, -.6, -.5}, Color: vec{1.4, 1.35, 1.25}, Ambient: 1, Shadows: true}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.35, .42, .55}, Horizon: vec{.85, .87, .9}, Ground: vec{.14, .13, .12}}
	add(p, s.m.Cube, m[1], vec{1, 1, 1}, vec{0, -.1, 0}, vec{8, .1, 8})
	add(p, s.m.Sphere, m[0], vec{1, 1, 1}, vec{-.95, .55, -.2}, vec{.55, .55, .55})
	add(p, s.m.Sphere, m[2], vec{1, 1, 1}, vec{.95, .55, -.2}, vec{.55, .55, .55})
}
