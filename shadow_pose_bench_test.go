package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Four disjoint cones each cover 256 rigid and 256 skinned, morphed
// instances. Measure CPU preparation and submission, not GPU raster cost.
// The shared pose spans two cones, with unrelated palettes in between.
func BenchmarkShadowCacheCrowd(b *testing.B) {
	const n = 1024
	for _, mode := range []string{"settled", "rigid-1", "rigid-128", "joint-1", "morph-128", "shared-256", "offscreen-1024", "all-2048"} {
		b.Run(mode, func(b *testing.B) {
			r, d := newRenderer(b, null.Config{}, Config{VirtualShadows: true, ShadowSize: 256, ProbeSize: 16})
			defer closeAll(b, r, d)
			p := posedShadowScene(b, r, n)
			p.Sun.Shadows = false
			id, err := r.CreateMesh(cube())
			if err != nil {
				b.Fatal(err)
			}
			p.Instances = append(p.Instances, packet([]gfx.MeshID{id}, n).Instances...)
			for _, x := range []float32{-12, -4, 4, 12} {
				p.Lights = append(p.Lights, gfx.Light{
					Type: gfx.LightSpot, Position: mgl32.Vec3{x, 8, -18}, Direction: mgl32.Vec3{0, -1, 0},
					Outer: .3, Color: mgl32.Vec3{1, 1, 1}, Intensity: 80, Range: 16, Shadows: true,
				})
			}
			for i := range n {
				x := p.Lights[i/256].Position[0] + float32(i%16)*.16 - 1.2
				z := -18 + float32(i/16%16)*.16 - 1.2
				p.Instances[i].Transform = mgl32.Translate3D(x, 0, z).Mul4(mgl32.Scale3D(.1, .1, .1))
				if mode == "shared-256" && (i < 128 || i >= n-128) {
					p.Instances[i].Palette = p.Instances[0].Palette
				}
				if mode == "offscreen-1024" {
					x += 100
				}
				p.Instances[n+i].Transform = mgl32.Translate3D(x, 0, z+.08).Mul4(mgl32.Scale3D(.1, .1, .1))
			}
			draw := func() {
				p.Frame++
				shift := float32(p.Frame%2) * .125
				switch mode {
				case "joint-1", "shared-256":
					p.Joints[1][12] = shift
				case "morph-128":
					for i := range 128 {
						p.Morphs[i].Weight = .25 + shift
					}
				case "rigid-1":
					p.Instances[n].Transform[13] = shift
				case "rigid-128":
					for i := range 128 {
						p.Instances[n+i].Transform[13] = shift
					}
				case "offscreen-1024", "all-2048":
					for i := range n {
						p.Instances[n+i].Transform[13] = shift
					}
					if mode == "all-2048" {
						for i := range n {
							p.Joints[2*i+1][12] = shift
							p.Morphs[i].Weight = .25 + shift
						}
					}
				}
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			for range 4 {
				draw()
			}
			if pages := r.VirtualShadowStats().Pages; pages != 16 {
				b.Fatalf("expected four full spot maps, got %d pages", pages)
			}
			b.ReportAllocs()
			var rendered, reused int
			for b.Loop() {
				draw()
				stats := r.ShadowCacheStats()
				rendered += stats.Rendered
				reused += stats.Reused
			}
			b.ReportMetric(float64(rendered)/float64(b.N), "drawn/frame")
			b.ReportMetric(float64(reused)/float64(b.N), "reused/frame")
		})
	}
}
