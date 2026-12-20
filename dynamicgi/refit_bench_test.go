package dynamicgi

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func cubeGrid(skinned bool) (gfx.FramePacket, Sources, int) {
	const side = 32
	p, src := room()
	mesh := src.Meshes[1]
	if skinned {
		stride := mesh.Format.Floats()
		mesh.Skin = make([]gfx.Influence, len(mesh.Vertices)/stride)
		for i := range mesh.Skin {
			mesh.Skin[i].Weights[0] = 1
			if mesh.Vertices[i*stride+1] > 0 {
				mesh.Skin[i].Joints[0] = 1
			}
		}
	}
	cube := p.Instances[0]
	p.Instances = make([]gfx.Instance, side*side)
	for i := range p.Instances {
		cube.Transform = mgl32.Translate3D(float32(i%side-side/2)*3, 0, float32(i/side-side/2)*3)
		if skinned {
			palette, joints := p.AddPalette(2)
			joints[0], joints[1] = mgl32.Ident4(), mgl32.Ident4()
			cube.Palette = palette
		}
		p.Instances[i] = cube
	}
	return p, src, (side/2)*side + side/2
}

// BenchmarkScenePrepare isolates packet comparison, deformation and BVH
// maintenance from probe tracing and GPU uploads. Each scene has 1,024 cubes
// (12,288 triangles). Only the middle cube or its upper joint moves.
func BenchmarkScenePrepare(b *testing.B) {
	for _, motion := range []string{"Static", "OneRigid", "OnePose"} {
		b.Run(motion, func(b *testing.B) {
			p, src, middle := cubeGrid(motion == "OnePose")
			s, err := NewScene(gfx.IrradianceVolume{Res: [3]int{1, 1, 1}}, 8, 1)
			if err != nil {
				b.Fatal(err)
			}
			target := &p.Instances[middle].Transform
			var offset float32
			if motion == "OnePose" {
				target = &p.Joints[2*middle+1]
			}
			step := func() {
				if motion != "Static" {
					offset = .25 - offset
					*target = mgl32.Translate3D(0, offset, 0)
				}
				if err := s.prepare(&p, src, 1); err != nil {
					b.Fatal(err)
				}
			}
			// Warm both staging buffers and the first geometry update.
			step()
			step()
			b.ReportAllocs()
			for b.Loop() {
				step()
			}
			// A ray above the moving cube must hit the final top face.
			if hit, dist := s.world.hit(vec{0, 2, 0}, vec{0, -1, 0}, 3, -1); hit < 0 || dist != 1-offset {
				b.Fatalf("expected top face at y=%g, got hit %d at distance %g", 1+offset, hit, dist)
			}
		})
	}
}
