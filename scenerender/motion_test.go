package scenerender

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestPoseBounds(t *testing.T) {
	data, err := gridAsset(1).MeshData()
	if err != nil {
		t.Fatal(err)
	}
	data.Skin = []gfx.Influence{
		{Joints: [4]uint16{0, 2}, Weights: [4]float32{1}},
		{Joints: [4]uint16{1}, Weights: [4]float32{1}},
		{Joints: [4]uint16{0, 1}, Weights: [4]float32{.25, .75}},
		{Joints: [4]uint16{1}, Weights: [4]float32{1}},
	}
	data.Morphs = []gfx.MorphTarget{
		{Vertices: []uint32{0, 3}, Position: [][3]float32{{.5, 0, 0}, {0, -.25, .125}}},
		{Vertices: []uint32{0, 2}, Position: [][3]float32{{-.125, 0, .5}, {0, 0, -.25}}},
		{Vertices: []uint32{0}, Normal: [][3]float32{{1, 0, 0}}},
	}
	b := meshBounds(&data, 3)
	p := New(Config{})
	p.packet = &gfx.FramePacket{}
	// Offsets matter when many placements share a packet.
	p.packet.AddPalette(1)
	p.packet.AddMorphs([]float32{100})
	id, joints := p.packet.AddPalette(3)
	joints[0], joints[1], joints[2] = mgl32.Ident4(), mgl32.Ident4(), mgl32.Translate3D(100, 0, 0)
	normal := p.packet.AddMorphs([]float32{0, 0, 1})
	if got := p.motionFor(&b, id, normal); got != (displacement{}) {
		t.Fatal("normal-only morph or unused joint changed the rest bound", got)
	}
	joints[0] = mgl32.Translate3D(1, 0, 0).Mul4(mgl32.Scale3D(2, 1, 1))
	// Joint 0 affects only x=-1. Its translation cancels the scaling at
	// those positions, but the signed morph is doubled by the joint.
	m := p.packet.AddMorphs([]float32{-2})
	if got := p.motionFor(&b, id, m); got.unknown || got.radius < 2 || got.radius > 2.1 {
		t.Fatal("expected the scaled signed morph", got)
	}
	if got := p.motionFor(&b, 0, m); got.unknown || got.radius < 1 || got.radius > 1.2 {
		t.Fatal("morph-only bound", got)
	}
	if n := testing.AllocsPerRun(100, func() { p.motionFor(&b, id, m) }); n != 0 {
		t.Fatal("per-pose allocations", n)
	}
	joints[0][3] = .25
	if got := p.motionFor(&b, id, m); !got.unknown {
		t.Fatal("projective pose accepted", got)
	}
	joints[0] = mgl32.Ident4()
	joints[0][0] = float32(math.NaN())
	if got := p.motionFor(&b, id, m); !got.unknown {
		t.Fatal("non-finite pose accepted", got)
	}
	p.cfg.MotionRadius = 5
	if got := p.motionFor(&b, id, m); got != (displacement{radius: 5}) {
		t.Fatal("missing explicit override", got)
	}
	p.cfg.MotionRadius = 0

	// Compare the conservative calculation against vertex-by-vertex
	// morphing followed by blended skinning, including shears and mirrors.
	rng := rand.New(rand.NewPCG(10, 33))
	value := func() float32 { return rng.Float32()*4 - 2 }
	for sample := range 500 {
		for j := range 2 {
			for col := range 4 {
				for row := range 3 {
					joints[j][4*col+row] = value()
				}
			}
		}
		weights := []float32{value(), value()}
		bound := p.motionFor(&b, id, p.packet.AddMorphs(weights))
		if bound.unknown {
			t.Fatalf("valid sample %d rejected", sample)
		}
		for i, inf := range data.Skin {
			pos := mgl32.Vec3(data.Vertices[i*data.Format.Floats():][:3])
			morphed := pos
			for k, w := range weights {
				for n, v := range data.Morphs[k].Vertices {
					if int(v) == i {
						morphed = morphed.Add(mgl32.Vec3(data.Morphs[k].Position[n]).Mul(w))
					}
				}
			}
			var moved mgl32.Vec3
			for k, w := range inf.Weights {
				moved = moved.Add(joints[inf.Joints[k]].Mul4x1(morphed.Vec4(1)).Vec3().Mul(w))
			}
			if d := moved.Sub(pos).Len(); d > bound.radius+1e-5 {
				t.Fatalf("sample %d vertex %d moved %g beyond radius %g", sample, i, d, bound.radius)
			}
		}
	}
}
