package main

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// monitors makes three screens that show what a camera sees.
func (s *set) monitors() error {
	for i := range 3 {
		id, err := s.r.CreateViewTexture(fmt.Sprintf("feed%d", i), 640, 360)
		if err != nil {
			return err
		}
		d := gfx.MaterialDesc{Label: "screen", NoCastShadows: true,
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.01, .01, .01, 1}, Roughness: .2, Emissive: vec{.8, .8, .8}}}
		d.Textures.Emissive = id
		m, err := s.r.CreateMaterial(&d)
		if err != nil {
			return err
		}
		s.feeds, s.screen = append(s.feeds, id), append(s.screen, m)
	}
	return nil
}

// hall is the floor and the walls that the view scenes share.
func (s *set) hall(p *gfx.FramePacket) {
	s.tiles(p, s.satin, vec{}, 5, 5, vec{.16, .17, .19}, vec{.42, .41, .39})
	add(p, s.m.Cube, s.paint, vec{.50, .47, .43}, vec{0, 2, -5.6}, vec{5.6, 2, .1})
	add(p, s.m.Cube, s.paint, vec{.22, .34, .42}, vec{-5.6, 2, 0}, vec{.1, 2, 5.6})
	add(p, s.m.Cube, s.paint, vec{.45, .22, .18}, vec{5.6, 2, 0}, vec{.1, 2, 5.6})
	add(p, s.m.Cube, s.paint, vec{.40, .40, .42}, vec{0, 2, 5.6}, vec{5.6, 2, .1})
	p.Sun = gfx.DirectionalLight{Direction: vec{.4, -1, -.45}, Color: vec{.10, .11, .14}, Ambient: 1}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.06, .07, .09}, Horizon: vec{.13, .13, .14}, Ground: vec{.07, .065, .06}}
	for _, l := range []gfx.Light{
		{Position: vec{-2.6, 3.4, 1.2}, Color: vec{1, .78, .55}, Intensity: 11, Range: 11, Shadows: true, Radius: .12},
		{Position: vec{2.8, 3.4, -2.2}, Color: vec{.62, .78, 1}, Intensity: 11, Range: 11, Shadows: true, Radius: .12},
	} {
		p.Lights = append(p.Lights, l)
		add(p, s.m.Sphere, s.lamp(l.Color.Mul(6)), vec{1, 1, 1}, l.Position, vec{.12, .12, .12})
	}
}

// monitorRoom has a security desk whose screens show the room from two
// corners, and the screens themselves.
func monitorRoom(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{.5, 1.75, 3.6}, vec{0, 1.55, -3}, .72
	s.hall(p)
	s.ball(p, s.gloss, vec{.75, .12, .08}, vec{-2.7, 0, 1.2})
	s.ball(p, s.metal, vec{.95, .75, .35}, vec{2.7, 0, .6})
	s.ball(p, s.satin, vec{.1, .4, .7}, vec{-1.2, 0, 3.8})
	add(p, s.m.Cube, s.satin, vec{.12, .10, .09}, vec{0, .8, -4.6}, vec{2.7, .04, .5})
	add(p, s.m.Cube, s.satin, vec{.10, .09, .08}, vec{-2.5, .38, -4.6}, vec{.05, .38, .45})
	add(p, s.m.Cube, s.satin, vec{.10, .09, .08}, vec{2.5, .38, -4.6}, vec{.05, .38, .45})
	for i, turn := range []float32{.36, 0, -.36} {
		pose := mgl32.Translate3D(1.74*(float32(i)-1), 1.55, -4.55+.28*float32(math.Abs(float64(i-1)))).Mul4(mgl32.HomogRotate3DY(turn))
		in := add(p, s.m.Cube, s.satin, vec{.03, .03, .035}, vec{}, vec{})
		in.Transform = pose.Mul4(mgl32.Scale3D(.83, .48, .04))
		foot := add(p, s.m.Cube, s.satin, vec{.03, .03, .035}, vec{}, vec{})
		foot.Transform = pose.Mul4(mgl32.Translate3D(0, -.58, -.05)).Mul4(mgl32.Scale3D(.05, .15, .04))
		face := s.lamp(vec{.004, .005, .008})
		if on {
			face = s.screen[i]
		}
		p.Instances = append(p.Instances, gfx.Instance{Mesh: s.pane, Material: face, Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: pose.Mul4(mgl32.Translate3D(0, 0, .042)).Mul4(mgl32.Scale3D(1.6, .9, 1))})
	}
	if !on {
		return
	}
	for i, c := range []struct {
		eye, at vec
		fov     float32
	}{
		{vec{-5.1, 3.6, -5}, vec{1, .6, 1.8}, 1.0},
		{vec{.0, 1.9, -1.6}, vec{0, 1.5, -4.6}, .8}, // its own screen
		{vec{5.1, 3.6, 5}, vec{-1.4, .7, -1.4}, 1.0},
	} {
		p.Views = append(p.Views, gfx.View{Target: gfx.TargetTexture, Texture: s.feeds[i], WhenSeen: true,
			View: mgl32.LookAtV(c.eye, c.at, vec{0, 1, 0}), Proj: gfx.PerspectiveReverseZ(c.fov, 640./360, .05)})
	}
}

// frame is a border around an opening of the size in the XY plane of pose.
func (s *set) border(p *gfx.FramePacket, pose mgl32.Mat4, w, h, thick float32, color vec) {
	for _, b := range [][4]float32{{0, h/2 + thick/2, w/2 + thick, thick / 2}, {0, -h/2 - thick/2, w/2 + thick, thick / 2},
		{w/2 + thick/2, 0, thick / 2, h / 2}, {-w/2 - thick/2, 0, thick / 2, h / 2}} {
		in := add(p, s.m.Cube, s.metal, color, vec{}, vec{})
		in.Transform = pose.Mul4(mgl32.Translate3D(b[0], b[1], 0)).Mul4(mgl32.Scale3D(b[2], b[3], .05))
	}
}

func facing(at vec, turn float32) mgl32.Mat4 {
	return mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.HomogRotate3DY(turn))
}

// dressingRoom has three mirrors that see each other, and one of rough
// glass: without the feature they are the grey of a missing reflection.
func dressingRoom(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{2.1, 1.75, 3.0}, vec{-.75, 1.3, -2.6}, .9
	s.hall(p)
	s.ball(p, s.gloss, vec{.75, .12, .08}, vec{-.9, 0, -1.9})
	s.ball(p, s.metal, vec{.95, .75, .35}, vec{1.3, 0, -2.3})
	s.ball(p, s.satin, vec{.1, .4, .7}, vec{-2.4, 0, 2.6})
	gold := vec{.9, .68, .35}
	for i, m := range []struct {
		at         vec
		turn, w, h float32
	}{{vec{-.2, 1.55, -5.44}, 0, 3.6, 2.5}, {vec{-5.44, 1.55, -1.6}, math.Pi / 2, 3.6, 2.5}, {vec{5.44, 1.55, -1.6}, -math.Pi / 2, 3.6, 2.5}, {vec{3.3, 1.55, -5.44}, 0, 1.9, 2.5}} {
		pose := facing(m.at, m.turn)
		s.border(p, pose, m.w, m.h, .09, gold)
		q := gfx.Portal{Transform: pose, Size: mgl32.Vec2{m.w, m.h}, Depth: 4, Tint: vec{.93, .95, .94}, Fallback: vec{.05, .055, .06}}
		if i == 3 {
			q.Roughness = .35
		}
		if !on {
			q.Range = 1e-3
		}
		p.Portals = append(p.Portals, q)
	}
}

// gallery has a round portal and a door that lead to a meadow far away.
func gallery(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{.6, 1.7, 3.2}, vec{-.1, 1.45, -3}, .9
	s.hall(p)
	s.ball(p, s.gloss, vec{.75, .12, .08}, vec{-3.3, 0, -3.6})
	// The other place: grass, a row of columns and a warm ball, 200 m off.
	far := vec{200, 0, 0}
	s.tiles(p, s.paint, far, 9, 9, vec{.10, .24, .06}, vec{.14, .30, .07})
	for i := range 5 {
		for _, side := range []float32{-1, 1} {
			at := far.Add(vec{side * 2.4, 0, -2.4*float32(i) + 3})
			add(p, s.m.Cube, s.stone, vec{.85, .8, .7}, at.Add(vec{0, 1.4, 0}), vec{.2, 1.4, .2})
			add(p, s.m.Cube, s.stone, vec{.85, .8, .7}, at.Add(vec{0, 2.9, 0}), vec{.32, .1, .32})
		}
	}
	s.ball(p, s.metal, vec{1, .6, .25}, far.Add(vec{0, 0, -3}))
	sun := gfx.Light{Type: gfx.LightSpot, Position: far.Add(vec{9, 13, 7}), Direction: vec{-9, -13, -10}, Color: vec{1, .74, .42}, Intensity: 900, Range: 60, Inner: .7, Outer: .9, Shadows: true, Radius: .15}
	p.Lights = append(p.Lights, sun)
	p.Environment.Sky = gfx.Sky{Zenith: vec{.12, .25, .55}, Horizon: vec{.75, .55, .42}, Ground: vec{.1, .09, .07}}
	for _, o := range []struct {
		here, there mgl32.Mat4
		w, h        float32
		round       bool
		glow        vec
	}{
		{facing(vec{-1.5, 1.6, -4.2}, .25), facing(far.Add(vec{0, 1.6, 4.4}), math.Pi), 2.2, 2.6, true, vec{4, 1.7, .4}},
		{facing(vec{2, 1.32, -4.4}, -.3), facing(far.Add(vec{-3.6, 1.32, -1.8}), 2.0), 1.4, 2.6, false, vec{.4, 1.6, 4}},
	} {
		s.rim(p, o.here, o.w, o.h, o.round, o.glow)
		q := gfx.Portal{Transform: o.here, Exit: o.there, Size: mgl32.Vec2{o.w, o.h}, Round: o.round, Fallback: o.glow.Mul(.02)}
		if !on {
			q.Range = 1e-3
		}
		p.Portals = append(p.Portals, q)
	}
}

// rim is a row of glowing beads around an opening.
func (s *set) rim(p *gfx.FramePacket, pose mgl32.Mat4, w, h float32, round bool, glow vec) {
	if !round {
		s.border(p, pose, w, h, .1, vec{.35, .35, .38})
		return
	}
	const n = 120
	for i := range n {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / n)
		at := pose.Mul4x1(mgl32.Vec4{float32(cos) * w / 2, float32(sin) * h / 2, 0, 1}).Vec3()
		add(p, s.m.Sphere, s.lamp(glow), vec{1, 1, 1}, at, vec{.05, .05, .05})
	}
}
