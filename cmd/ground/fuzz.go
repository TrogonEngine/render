package main

import (
	"encoding/binary"
	"math"
	"os"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
)

// face is a head with the down that characters/examples/fuzz grew on it.
type face struct {
	bald, down gfx.MeshID
	flesh      gfx.MaterialID
	hairs      gfx.MaterialID
}

// saveHead writes the head of the scenes as a baked mesh.
func saveHead(path string) error {
	d := headMesh()
	m := &assets.Mesh{Name: "head", Layout: assets.StandardLayout, VertexCount: uint32(len(d.Vertices) / 12), IndexFormat: assets.Index32,
		Bounds: assets.AABB{Min: [3]float32{-1, -1, -1}, Max: [3]float32{1, 1, 1}}}
	for _, v := range d.Vertices {
		m.Vertices = binary.LittleEndian.AppendUint32(m.Vertices, math.Float32bits(v))
	}
	for _, i := range d.Indices {
		m.Indices = binary.LittleEndian.AppendUint32(m.Indices, i)
	}
	m.Materials = []assets.GUID{{}}
	m.Submeshes = []assets.Submesh{{IndexCount: uint32(len(d.Indices)), Bounds: m.Bounds}}
	return os.WriteFile(path, assets.EncodeMesh(assets.NewGUID(), m), 0o644)
}

func (s *set) down() error {
	c := &s.face
	b, err := os.ReadFile(*fuzzFile)
	if err != nil {
		return err
	}
	_, m, err := assets.DecodeMesh(b, assets.DefaultLimits())
	if err != nil {
		return err
	}
	d, err := m.MeshData()
	if err != nil {
		return err
	}
	if c.down, err = s.r.CreateMesh(&d); err != nil {
		return err
	}
	if c.bald, err = s.r.CreateMesh(headMesh()); err != nil {
		return err
	}
	if c.flesh, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "skin", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.56, .33, .23, 1}, Roughness: .5, Scatter: vec{.3, .12, .06}}}); err != nil {
		return err
	}
	c.hairs, err = s.r.CreateMaterial(&gfx.MaterialDesc{Label: "fuzz", Shader: gfx.ShaderFuzz, Alpha: gfx.AlphaBlend, DoubleSided: true, NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.42, .29, .18, 1}, Roughness: .62}})
	return err
}

func faceStage(s *set, p *gfx.FramePacket, on bool) {
	c := &s.face
	s.eye, s.at, s.fov = vec{.02, -.01, .62}, vec{0, -.02, 0}, .36
	daylight(p, -42, 24, 6)
	p.Sun.Color = vec{4.4, 3.9, 3.2}
	p.Environment.Exposure = .62
	// The wall ends above the picture, so that the sun shines over it.
	add(p, s.m.Cube, s.ground, vec{.10, .11, .10}, vec{0, 0, -1.4}, vec{4, .42, .1})
	where := mgl32.HomogRotate3DY(1.05)
	p.Instances = append(p.Instances, gfx.Instance{Mesh: c.bald, Material: c.flesh, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: where, MotionID: 1})
	if on {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: c.down, Material: c.hairs, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: where, MotionID: 2})
	}
}
