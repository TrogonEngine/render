package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// effectsScene is a floor under a cloud of particles and a ring of lights.
// The plain variant uses only what every frame had before textured, soft
// particles and area lights; the others add them.
func effectsScene(floor gfx.MeshID, particles, lights int, variant string) *gfx.FramePacket {
	p := packet([]gfx.MeshID{floor}, 1)
	v := &p.Views[0]
	v.Width, v.Height = 64, 64
	v.Proj = gfx.PerspectiveReverseZ(1.2, 1, 0.1)
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 2, 4}, mgl32.Vec3{0, 0, -2}, mgl32.Vec3{0, 1, 0})
	p.Environment.NoBloom = true
	p.Instances[0].Transform = mgl32.Ident4()
	p.Looks = []gfx.ParticleLook{{}, {Light: 1, Scatter: .5}, {Blend: gfx.ParticleAdditive}}
	for i := range particles {
		f := float32(i)
		p.Billboards = append(p.Billboards, gfx.Billboard{
			Position: mgl32.Vec3{float32(i%9)*.5 - 2, .2 + float32(i%5)*.3, -float32(i%7) * .6},
			HalfSize: mgl32.Vec2{.3, .3}, Color: mgl32.Vec4{1, .8, .6, .5}, Emitter: uint32(i % 3),
			Look: uint32(i%3) + 1, Age: float32(i%10) / 10, Seconds: f * .01, Seed: float32(i%13) / 13,
		})
	}
	for i := range lights {
		l := gfx.Light{Type: gfx.LightType(i % 2), Position: mgl32.Vec3{float32(i%4)*1.5 - 2, 1, -float32(i/4) * 1.5}, Direction: mgl32.Vec3{0, -1, 0},
			Color: mgl32.Vec3{1, .9, .8}, Intensity: 2, Range: 4}
		p.Lights = append(p.Lights, l)
	}
	applyEffectsVariant(p, variant)
	return p
}

func floorMesh() *gfx.MeshData {
	return &gfx.MeshData{Label: "floor", Vertices: []float32{
		-6, 0, 3, 0, 1, 0, 6, 0, 3, 0, 1, 0, 6, 0, -8, 0, 1, 0, -6, 0, -8, 0, 1, 0,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3}}
}

// BenchmarkEffectsFrame is the renderer's own per-frame cost on the null
// device for a frame with 2,000 particles in three looks and 32 lights.
func BenchmarkEffectsFrame(b *testing.B) {
	for _, variant := range effectsVariants {
		b.Run(variant, func(b *testing.B) {
			r, dev := newRenderer(b, null.Config{}, Config{})
			defer closeAll(b, r, dev)
			floor, err := r.CreateMesh(floorMesh())
			if err != nil {
				b.Fatal(err)
			}
			prepareEffectsVariant(b, r, variant)
			_ = r.PrewarmBuiltins()
			p := effectsScene(floor, 2000, 32, variant)
			_ = r.Render(p)
			b.ReportAllocs()
			for b.Loop() {
				for i := range p.Billboards {
					p.Billboards[i].Age += .0001
				}
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkEffectsSoftware draws the scene on the software device, so the
// particle and lit passes' shaders run: 200 particles and 8 lights in a 64
// by 64 view.
func BenchmarkEffectsSoftware(b *testing.B) {
	for _, variant := range effectsVariants {
		b.Run(variant, func(b *testing.B) {
			r := cloudRenderer(b)
			if err := r.SetAntiAliasing(AAOff); err != nil {
				b.Fatal(err)
			}
			if err := r.PrewarmBuiltins(); err != nil {
				b.Fatal(err)
			}
			floor, err := r.CreateMesh(floorMesh())
			if err != nil {
				b.Fatal(err)
			}
			prepareEffectsVariant(b, r, variant)
			p := effectsScene(floor, 200, 8, variant)
			for range 2 {
				p.Frame++
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			waitSettled(b, r.Pipelines())
			b.ReportAllocs()
			for b.Loop() {
				p.Frame++
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
