package render

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type uploadCounter struct {
	gfx.Device
	r     *Renderer
	bytes int
}

func (d *uploadCounter) WriteBuffer(id gfx.BufferID, at uint64, data []byte) error {
	if id == d.r.morphs.buf || id == d.r.gpuCasters.bounds || id == d.r.gpuCasters.blocks {
		d.bytes += len(data)
	}
	return d.Device.WriteBuffer(id, at, data)
}

// Measure CPU submission and transfer volume independently of GPU timing.
func BenchmarkAnimationUploads(b *testing.B) {
	for _, mode := range []string{"static", "one", "all"} {
		b.Run(mode, func(b *testing.B) {
			r, d := newRenderer(b, null.Config{}, Config{NoInstanceCulling: true, GPUShadowCulling: true, ShadowSize: 64})
			defer closeAll(b, r, d)
			id, err := r.CreateMesh(many(3))
			if err != nil {
				b.Fatal(err)
			}
			if err := r.PrewarmBuiltins(); err != nil {
				b.Fatal(err)
			}
			counter := &uploadCounter{Device: d, r: r}
			r.dev = counter
			p := packet([]gfx.MeshID{id}, 8192)
			p.Sun.Shadows = true
			for i := range p.Instances {
				p.Instances[i].Morphs = p.AddMorphs([]float32{.8, .4, .25})
			}
			if err := r.Render(p); err != nil {
				b.Fatal(err)
			}
			if r.GPUShadowStats().Candidates != 8192 {
				b.Fatal("inactive GPU culling")
			}
			counter.bytes = 0
			b.ReportAllocs()
			for b.Loop() {
				switch mode {
				case "one":
					p.Morphs[0].Weight = 1.5 - p.Morphs[0].Weight
				case "all":
					for i := range p.Morphs {
						p.Morphs[i].Weight = 1.5 - p.Morphs[i].Weight
					}
				}
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(counter.bytes)/float64(b.N), "upload-B/frame")
		})
	}
}
