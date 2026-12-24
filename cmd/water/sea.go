package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

// seas makes the eight swells of an ordinary ocean and a sea raised by wind.
func seas(wind, fetch, swell float32) func(s *set) error {
	return func(s *set) (err error) {
		if s.oceans[0], err = s.r.NewOcean(render.OceanConfig{Workers: 4, Amplitude: min(3, wind/8), WindAngle: 2.4}); err != nil {
			return err
		}
		s.oceans[1], err = s.r.NewOcean(render.OceanConfig{Workers: 4, Grid: 256, Radius: 6000, WindAngle: 2.4,
			Sea: &render.SeaConfig{Wind: wind, Fetch: fetch, Swell: swell, Seed: 4}})
		return err
	}
}

func (s *set) ocean(on bool) *render.Ocean {
	if on {
		return s.oceans[1]
	}
	return s.oceans[0]
}

// day is a low sun over the water, sun to the height given.
func day(p *gfx.FramePacket, sun float32) {
	dir := vec{-.62, sun, -.78}.Normalize()
	p.Sun = gfx.DirectionalLight{Direction: dir.Mul(-1), Color: vec{3.4, 3.1, 2.7}, Shadows: true}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.12, .27, .58}, Horizon: vec{.62, .72, .84}, Ground: vec{.05, .09, .11}}
}

func sail(eye, at vec, sun float32) func(s *set, p *gfx.FramePacket, tick int, on bool) error {
	return func(s *set, p *gfx.FramePacket, tick int, on bool) error {
		day(p, sun)
		s.eye, s.at = eye, at
		f := render.OceanFrame{Seconds: 40 + float64(tick)/60, Center: vec{eye[0], 0, eye[2]}}
		if err := s.ocean(on).Append(p, f); err != nil {
			return err
		}
		if eye[1] > 50 {
			return nil
		}
		// Buoys ride the height that the CPU knows.
		for _, b := range [][2]float32{{-9, -14}, {-26, -24}, {-30, -52}} {
			y, _ := s.ocean(on).HeightAt(b[0], b[1])
			add(p, s.m.Sphere, s.stone, vec{.85, .16, .05}, vec{b[0], y + .15, b[1]}, vec{.7, .7, .7})
			add(p, s.m.Cube, s.stone, vec{.9, .88, .8}, vec{b[0], y + 1.4, b[1]}, vec{.08, 1.1, .08})
		}
		return nil
	}
}

func shoreBed(x, z float32) float32 {
	return -.075*(-z-4) - .35*float32(math.Sin(float64(x)*.12)) - .0009*z*z
}

func beach(s *set, p *gfx.FramePacket, tick int, on bool) error {
	day(p, .5)
	s.eye, s.at = vec{4, 4.5, 14}, vec{-14, 0, -30}
	if s.sand == 0 {
		m := &gfx.MeshData{Label: "sand", Format: gfx.MeshPosNormalUVTangent}
		const n = 160
		for j := range n + 1 {
			for i := range n + 1 {
				x, z := float32(i-n/2)*1.5, float32(j)*1.5-200
				nx, nz := shoreBed(x-.5, z)-shoreBed(x+.5, z), shoreBed(x, z-.5)-shoreBed(x, z+.5)
				v := vec{nx, 1, nz}.Normalize()
				m.Vertices = append(m.Vertices, x, shoreBed(x, z), z, v[0], v[1], v[2], x, z, 1, 0, 0, 1)
				if i > 0 && j > 0 {
					k := uint32(j*(n+1) + i)
					m.Indices = append(m.Indices, k-n-2, k-1, k, k-n-2, k, k-n-1)
				}
			}
		}
		var err error
		if s.sand, err = s.r.CreateMesh(m); err != nil {
			return err
		}
	}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.sand, Material: s.stone, Transform: mgl32.Ident4(), Color: mgl32.Vec4{.34, .26, .17, 1}})
	rock := vec{-9, -.2, -16}
	add(p, s.m.Sphere, s.stone, vec{.23, .21, .2}, rock, vec{2.2, 1.6, 2})
	return s.ocean(on).Append(p, render.OceanFrame{Seconds: 40 + float64(tick)/60, Bed: shoreBed,
		Waterline: func(x, z float32) float32 { return mgl32.Vec2{(x - rock[0]) / 1.1, z - rock[2]}.Len() - 2 }})
}
