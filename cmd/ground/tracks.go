package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// tracks are snow with footprints, sand with the furrow of a heavy ball,
// and mud with the ruts of two wheels.
type tracks struct {
	soils  [3]gfx.MaterialID
	land   [3]gfx.MeshID
	rec    render.TrailRecorder
	rubber gfx.MaterialID
}

// swell is the height of the ground.
func swell(x, z float64) float64 {
	return .10*math.Sin(x*.9+.4)*math.Sin(z*.7) + .05*math.Sin(x*2.1+z*1.3) + .02*math.Sin(x*4.7-z*3.9)
}

func strip(from, to float64) *gfx.MeshData {
	const nz = 88
	nx := int((to - from) * 2)
	at := func(u, v float64) vec {
		x, z := from+(to-from)*u, 44*v-40
		return vec{float32(x), float32(swell(x, z)), float32(z)}
	}
	m := weave(nx, nz, at)
	for i := range len(m.Vertices) / 12 {
		v := m.Vertices[12*i:]
		x, z := float64(v[0]), float64(v[2])
		const e = .01
		n := vec{float32(-(swell(x+e, z) - swell(x-e, z)) / (2 * e)), 1, float32(-(swell(x, z+e) - swell(x, z-e)) / (2 * e))}.Normalize()
		copy(v[3:6], n[:])
		v[6], v[7] = v[0], v[2]
	}
	return m
}

func (s *set) soils3() (err error) {
	c := &s.tracks
	grain := func(scale, amount float32) (nodes []gfx.PixelNode) {
		return []gfx.PixelNode{{Op: "world_x"}, {Op: "world_z"}, {Op: "parameter", Value: scale},
			{Op: "multiply", Inputs: []int{1, 3}}, {Op: "multiply", Inputs: []int{2, 3}}, {Op: "noise", Inputs: []int{4, 5}},
			{Op: "parameter", Value: 1 - amount}, {Op: "parameter", Value: 1}, {Op: "mix", Inputs: []int{7, 8, 6}}}
	}
	for i, m := range []struct {
		color  vec
		rough  float32
		amount float32
		trail  gfx.TrailSurface
		glints *gfx.Glints
	}{
		{vec{.86, .89, .94}, .62, .06, gfx.TrailSurface{Depth: .22, Relief: true, Tint: vec{.86, .92, 1}, Roughness: .8}, &gfx.Glints{Density: 3e5, Spread: .04}},
		{vec{.60, .45, .28}, .93, .16, gfx.TrailSurface{Depth: .25, Relief: true, Tint: vec{.82, .8, .78}}, nil},
		{vec{.17, .115, .07}, .78, .3, gfx.TrailSurface{Depth: .2, Relief: true, Tint: vec{.62, .6, .58}, Roughness: .35, Wetness: .9}, nil},
	} {
		g := &gfx.SurfaceGraph{Nodes: grain(55, m.amount), Outputs: map[string]int{}, Trail: &m.trail, Glints: m.glints}
		for k, name := range []string{"red", "green", "blue"} {
			g.Nodes = append(g.Nodes, gfx.PixelNode{Op: "parameter", Value: m.color[k]}, gfx.PixelNode{Op: "multiply", Inputs: []int{9, 10 + 2*k}})
			g.Outputs[name] = 11 + 2*k
		}
		if c.soils[i], err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "soil", Surface: g, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: m.rough}}); err != nil {
			return err
		}
		if c.land[i], err = s.r.CreateMesh(strip([]float64{-16, -1.6, 1.4}[i], []float64{-1.6, 1.4, 16}[i])); err != nil {
			return err
		}
	}
	if c.rubber, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "rubber", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.03, .03, .032, 1}, Roughness: .8}}); err != nil {
		return err
	}
	if s.round, err = s.r.CreateMesh(cylinder(48)); err != nil {
		return err
	}
	s.figure, err = s.r.CreateMesh(figureMesh())
	return err
}

func trackStage(s *set, p *gfx.FramePacket, on bool) {
	c := &s.tracks
	s.eye, s.at, s.fov = vec{.1, 1.95, 3.1}, vec{0, 0, -1.9}, .84
	daylight(p, -112, 21, 24)
	p.Environment.Exposure = .62
	for i := range c.land {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: c.land[i], Material: c.soils[i], Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4()})
	}
	t := s.seconds
	on3 := func(x, z float64) vec { return vec{float32(x), float32(swell(x, z)), float32(z)} }

	// Two walkers through the snow, one ahead of the other.
	for w := range 2 {
		x0, z0 := -3.0+1.0*float64(w), 2.6-1.1*float64(w)
		const cycle = walkSteps / walkRate
		phase := t/cycle + .3*float64(w)
		body := func(phase float64) float64 { return z0 - walkSpeed*cycle*(phase-.3*float64(w)) }
		for side := range 2 {
			// A foot rests under the body in the middle of its cycle.
			at := phase + float64(side)/2
			n, f := math.Floor(at), at-math.Floor(at)
			rest := func(n float64) float64 { return body(n + .5 - float64(side)/2) }
			fz := rest(n)
			if f < .25 {
				fz += (rest(n-1) - fz) * (.5 - 2*f)
			} else if f > .75 {
				fz += (rest(n+1) - fz) * (2*f - 1.5)
			}
			out := float64(1 - 2*side)
			c.rec.Move(&render.TrailSource{ID: uint64(1 + 2*w + side), Shape: gfx.TrailFoot, At: on3(x0-.1*out, fz-.04), Heading: float32(.12 * out),
				Half: mgl32.Vec2{.062, .155}, Depth: .12, Rim: .022, Wall: 4}, t)
		}
		at := on3(x0, body(phase))
		palette, m := p.AddPalette(jointCount)
		joints := walking(phase, .46).matrices()
		copy(m, joints[:])
		p.Instances = append(p.Instances, gfx.Instance{Mesh: s.figure, Material: s.paint, Color: mgl32.Vec4{.5, .16, .1, 1}, Palette: palette,
			Transform: mgl32.Translate3D(at[0], at[1]-.1, at[2]).Mul4(mgl32.HomogRotate3DY(math.Pi)), MotionID: uint64(50 + w)})
	}
	// A ball rolls through the sand in a curve.
	ball := func(t float64) (float64, float64) { return .1 + .75*math.Sin(t*.95+.3), 1.9 - 1.15*t }
	bx, bz := ball(t)
	const r = .32
	c.rec.Move(&render.TrailSource{ID: 9, Shape: gfx.TrailRound, At: on3(bx, bz), Half: mgl32.Vec2{r}, Depth: .12, Rim: .035, Wall: .75}, t)
	at := on3(bx, bz)
	add(p, s.m.Sphere, s.paint, vec{.55, .5, .42}, at.Add(vec{0, r - .12, 0}), vec{r, r, r})
	// Two wheels in the mud.
	for w := range 2 {
		x := 2.0 + 1.0*float64(w)
		z := 2 - 1.25*t
		c.rec.Move(&render.TrailSource{ID: uint64(20 + w), Shape: gfx.TrailBox, At: on3(x, z), Half: mgl32.Vec2{.13, .12}, Depth: .115, Rim: .04, Wall: 1.6, Tread: .13}, t)
		at := on3(x, z)
		p.Instances = append(p.Instances, gfx.Instance{Mesh: s.round, Material: c.rubber, Color: mgl32.Vec4{1, 1, 1, 1}, MotionID: uint64(60 + w),
			Transform: mgl32.Translate3D(at[0], at[1]+.36, at[2]).Mul4(mgl32.HomogRotate3DZ(math.Pi / 2)).Mul4(mgl32.Scale3D(.45, .125, .45))})
	}
	if on {
		p.Trails = gfx.TrailField{Size: 20, Center: vec{0, 0, -5}, Seconds: t}
		c.rec.Fill(p)
	}
}
