package main

import (
	"errors"
	"os"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// film is a baked mesh that another program animated, such as an Alembic
// file that package assets imported.
type film struct {
	mesh  gfx.MeshID
	paint []gfx.MaterialID // by part
}

func (s *set) played() error {
	b, err := os.ReadFile(*cache)
	if err != nil {
		return err
	}
	_, m, err := assets.DecodeMesh(b, assets.DefaultLimits())
	if err != nil {
		return err
	}
	if m.Baked == nil {
		return errors.New("the mesh does not move")
	}
	d, err := m.MeshData()
	if err != nil {
		return err
	}
	if s.film.mesh, err = s.r.CreateMesh(&d); err != nil {
		return err
	}
	colors := []vec{{.55, .06, .05}, {.75, .73, .68}, {.12, .25, .42}, {.7, .5, .2}}
	for i := range m.Submeshes {
		c := colors[i%len(colors)]
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "part", DoubleSided: i == 0,
			Params: gfx.MaterialParams{BaseColor: c.Vec4(1), Roughness: .7, Sheen: float32((i + 1) % 2)}})
		if err != nil {
			return err
		}
		s.film.paint = append(s.film.paint, id)
	}
	return nil
}

func playedStage(s *set, p *gfx.FramePacket, on bool) {
	daylight(p, 40, 42, 14)
	p.Environment.Exposure = .62
	s.eye, s.at, s.fov = vec{.9, 1.7, 5.6}, vec{.15, 1.18, 0}, .56
	add(p, s.m.Cube, s.ground, vec{.36, .34, .32}, vec{0, -.5, 0}, vec{900, .5, 900})
	p.PlaySeconds = s.seconds
	// The file starts at its first frame, not at zero.
	play := p.AddPlay(gfx.ClipPlay{Speed: 1})
	for i, mat := range s.film.paint {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: s.film.mesh, Submesh: uint32(i), Material: mat, Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: mgl32.Ident4(), Play: play, MotionID: uint64(i + 1)})
	}
}
