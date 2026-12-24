package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// plumes are a fire, a chimney in the wind, steam and a smouldering barrel.
type plume struct {
	min, wind vec
	width     float32
	source    []render.SmokeSource
	look      gfx.Volume
}

var plumes = []plume{
	{min: vec{-3.2, 0, -7}, width: 4.5, wind: vec{.35, 0, 0}, source: []render.SmokeSource{
		{Position: vec{-1.1, .45, -4.75}, Radius: .42, Density: 3, Heat: 26, Updraft: 9}}},
	{min: vec{.2, .9, -8.2}, width: 5, wind: vec{-1.1, .1, .1}, source: []render.SmokeSource{
		{Position: vec{3.9, 2.35, -5.6}, Radius: .42, Density: 16, Heat: 2.2, Updraft: 8}},
		look: gfx.Volume{Albedo: vec{.3, .29, .28}}},
	{min: vec{-5.6, -.3, -6.6}, width: 4, wind: vec{.8, 0, 0}, source: []render.SmokeSource{
		{Position: vec{-4.6, .35, -4.4}, Radius: .36, Density: 7, Heat: 1.6, Updraft: 7}},
		look: gfx.Volume{Albedo: vec{.96, .96, .97}, Anisotropy: .4, Density: 1.5}},
}

func (s *set) smokes() (err error) {
	for _, p := range plumes {
		k, err := s.r.NewSmoke(render.SmokeConfig{Grid: 64, Look: p.look})
		if err != nil {
			return err
		}
		s.smoke = append(s.smoke, k)
	}
	s.glass, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "glass", Alpha: gfx.AlphaBlend, NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.2, .5, .45, .4}, Roughness: .08}})
	return err
}

func yard(s *set, p *gfx.FramePacket, tick int, on bool) error {
	s.eye, s.at, s.fov = vec{-.4, 1.9, 2.6}, vec{0, 1.75, -5}, .85
	dir := vec{.55, .55, -.62}.Normalize()
	p.Sun = gfx.DirectionalLight{Direction: dir.Mul(-1), Color: vec{2.6, 2.3, 1.9}, Shadows: true, ShadowDistance: 30}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.09, .16, .3}, Horizon: vec{.32, .36, .42}, Ground: vec{.09, .08, .07}}
	add(p, s.m.Cube, s.stone, vec{.34, .33, .3}, vec{0, -.5, -8}, vec{20, .5, 14})
	add(p, s.m.Cube, s.stone, vec{.42, .2, .14}, vec{0, 1.6, -11}, vec{9, 1.6, .3})
	add(p, s.m.Cube, s.stone, vec{.45, .21, .15}, vec{3.9, 1.1, -5.6}, vec{.45, 1.1, .45})
	add(p, s.m.Cube, s.stone, vec{.4, .4, .42}, vec{-4.6, .1, -4.4}, vec{.5, .1, .5})
	for i := range 5 {
		a := float64(i) * 1.257
		add(p, s.m.Cube, s.stone, vec{.16, .09, .05}, vec{-1.1 + .3*float32(math.Cos(a)), .12, -4.75 + .3*float32(math.Sin(a))}, vec{.1, .12, .1})
	}
	p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightPoint, Position: vec{-1.1, .9, -4.75}, Color: vec{1, .45, .12}, Intensity: 4, Range: 9})
	// A pane that stands inside the steam.
	pane := gfx.Instance{Mesh: s.m.Cube, Material: s.glass, Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(-3.3, 1, -4.7).Mul4(mgl32.HomogRotate3DY(.6)).Mul4(mgl32.Scale3D(.9, 1.1, .02))}
	p.Instances = append(p.Instances, pane)
	if !on {
		return s.r.StepSmoke(render.SmokeStep{Min: plumes[0].min, Width: plumes[0].width, Wind: plumes[0].wind, Seconds: 1. / 60, Sources: plumes[0].source})
	}
	if err := s.r.StepSmoke(render.SmokeStep{}); err != nil {
		return err
	}
	for i, k := range s.smoke {
		q := plumes[i]
		if err := k.Step(render.SmokeStep{Min: q.min, Width: q.width, Wind: q.wind, Seconds: 1. / 60, Sources: q.source}); err != nil {
			return err
		}
		k.Append(p)
	}
	return nil
}
