package render

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestStaticBatchMovingCamera(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 5000)
	rng := rand.New(rand.NewPCG(77, 314))
	for i := range p.Instances {
		s := rng.Float32()*4 + .01
		p.Instances[i].Transform = mgl32.Translate3D(rng.Float32()*400-200, rng.Float32()*100-50, rng.Float32()*400-200).Mul4(mgl32.HomogRotate3DY(rng.Float32() * 6)).Mul4(mgl32.Scale3D(-s, s, s))
		p.Instances[i].Entity[0] = byte(i)
		p.Instances[i].Entity[1] = byte(i >> 8)
	}
	original := slices.Clone(p.Instances)
	set, err := r.NewStaticBatch(p.Instances)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(original, p.Instances) {
		t.Fatal("reordered caller's packet")
	}
	marker := gfx.Instance{Color: mgl32.Vec4{1, 0, 0, 1}}
	for i := range 24 {
		p.Views[0].View = mgl32.HomogRotate3DY(float32(i) * .23).Mul4(mgl32.Translate3D(41, 0, -12))
		p.Instances = original
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		seen := make(map[gfx.Instance]bool, len(r.order))
		for _, j := range r.order {
			seen[original[j]] = true
		}
		p.Instances = []gfx.Instance{marker}
		if err := r.AppendStatic(p, set); err != nil {
			t.Fatal(err)
		}
		if p.Instances[0] != marker || len(p.Instances) >= len(original) {
			t.Fatal("no spatial reduction or missing existing draw")
		}
		p.Instances = p.Instances[1:]
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		for _, j := range r.order {
			in := p.Instances[j]
			if !seen[in] {
				t.Fatal("unexpected or duplicate instance", i, j)
			}
			delete(seen, in)
		}
		if len(seen) != 0 {
			t.Fatal("lost visible instances", i, len(seen))
		}
	}
}

func TestStaticBatchFallbacks(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 200)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(100, 0, 2)
	}
	src := p.Instances
	p.Instances = nil
	set, err := r.NewStaticBatch(src)
	if err != nil {
		t.Fatal(err)
	}
	check := func(n int) {
		t.Helper()
		p.Instances = p.Instances[:0]
		if err := r.AppendStatic(p, set); err != nil {
			t.Fatal(err)
		}
		if len(p.Instances) != n {
			t.Fatalf("got %d, want %d", len(p.Instances), n)
		}
	}
	check(0)
	p.Environment.RayTracing = true
	check(200)
	p.Environment.RayTracing = false
	p.Probes = []gfx.ProbePlacement{{}}
	check(200)
	p.Probes = nil
	p.Sun.Shadows = true
	check(200)
	m := defaultMaterialDesc()
	m.NoCastShadows = true
	mat, err := r.CreateMaterial(&m)
	if err != nil {
		t.Fatal(err)
	}
	for i := range src {
		src[i].Material = mat
	}
	set, err = r.NewStaticBatch(src)
	if err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := r.AppendStatic(p, nil); err == nil {
		t.Fatal("accepted nil batch")
	}
	src[0].Transform[12] = float32(math.NaN())
	if _, err := r.NewStaticBatch(src); err == nil {
		t.Fatal("accepted invalid bounds")
	}
	src[0].Transform = mgl32.Ident4()
	src[0].Palette = 1
	if _, err := r.NewStaticBatch(src); err == nil {
		t.Fatal("accepted pose palette")
	}
	if _, err := r.NewStaticBatch([]gfx.Instance{{}}); err == nil {
		t.Fatal("accepted unknown mesh")
	}
}

func TestStaticBatchRelativeOrigin(t *testing.T) {
	for _, declared := range []bool{false, true} {
		cfg := Config{}
		if declared {
			cfg.RigidShaders = []string{"fixed"}
		}
		r, dev := newRenderer(t, null.Config{}, cfg)
		defer closeAll(t, r, dev)
		if err := r.RegisterShader(r.MaterialProgram("fixed", customShader)); err != nil {
			t.Fatal(err)
		}
		desc := defaultMaterialDesc()
		desc.Shader = "fixed"
		mat, err := r.CreateMaterial(&desc)
		if err != nil {
			t.Fatal(err)
		}
		mesh, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		p := packet([]gfx.MeshID{mesh}, 128)
		for i := range p.Instances {
			p.Instances[i].Material = mat
			p.Instances[i].Transform = mgl32.Translate3D(100, 0, -6)
		}
		set, err := r.NewStaticBatch(p.Instances)
		if !declared {
			if err == nil {
				t.Fatal("accepted undeclared vertex program")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		camera, marker := p.Views[0].View, p.Instances[0]
		p.Instances = make([]gfx.Instance, 1, 129)
		p.Instances[0] = marker
		for _, x := range []float32{-100, 5, -99} {
			p.Instances = p.Instances[:1]
			if err := r.AppendStaticAt(p, set, mgl32.Vec3{x, 0, 0}); err != nil {
				t.Fatal(err)
			}
			want := 129
			if x > 0 {
				want = 1
			}
			if len(p.Instances) != want || p.Instances[0] != marker || p.Views[0].View != camera {
				t.Fatal("unexpected candidates or packet mutation", x, len(p.Instances))
			}
			for _, in := range p.Instances[1:] {
				if in.Transform != mgl32.Translate3D(100+x, 0, -6) {
					t.Fatal("incorrect world transform")
				}
			}
		}
	}
}

func TestStaticBatchRange(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m := cube()
	// Geometry bounds do not contain the pivot for this asset.
	for i := 0; i < len(m.Vertices); i += 6 {
		m.Vertices[i] += 50
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 4096)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i%64-32)*4, float32(i%5), -float32(i/64)*4)
	}
	b, err := r.NewStaticBatch(p.Instances)
	if err != nil {
		t.Fatal(err)
	}
	marker := p.Instances[0]
	for _, mode := range []string{"camera", "shadows", "probes", "multi", "rays"} {
		q := *p
		switch mode {
		case "shadows":
			q.Sun.Shadows = true
		case "probes":
			q.Probes = []gfx.ProbePlacement{{}}
		case "multi":
			q.Views = []gfx.View{p.Views[0], p.Views[0]}
		case "rays":
			q.Environment.RayTracing = true
		}
		for _, shift := range []mgl32.Vec3{{}, {12.5, -1.5, 63.25}, {-27.25, 1.75, 104}} {
			q.Instances = nil
			if err := r.AppendStaticAt(&q, b, shift); err != nil {
				t.Fatal(err)
			}
			candidates := q.Instances
			if mode != "camera" && len(candidates) != len(p.Instances) {
				t.Fatalf("%s: fallback lost candidates", mode)
			}
			lo, hi := mgl32.Vec3{-80, 1, -128}.Add(shift), mgl32.Vec3{20, 4, -80}.Add(shift)
			want := []gfx.Instance{marker}
			for _, in := range candidates {
				v := in.Transform.Col(3).Vec3()
				if lo[0] <= v[0] && v[0] <= hi[0] && lo[1] <= v[1] && v[1] <= hi[1] && lo[2] <= v[2] && v[2] <= hi[2] {
					want = append(want, in)
				}
			}
			q.Instances = []gfx.Instance{marker}
			if err := r.AppendStaticRange(&q, b, shift, lo, hi); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(want, q.Instances) {
				t.Fatalf("%s shift %v: got %d entries, expected %d", mode, shift, len(q.Instances), len(want))
			}
		}
	}
	p.Instances = []gfx.Instance{marker}
	zero := mgl32.Vec3{}
	nan := mgl32.Vec3{float32(math.NaN())}
	if r.AppendStaticRange(p, b, zero, nan, zero) == nil || r.AppendStaticRange(p, b, nan, zero, zero) == nil || r.AppendStaticRange(p, b, zero, mgl32.Vec3{1}, zero) == nil || len(p.Instances) != 1 {
		t.Fatal("invalid window accepted or packet mutated")
	}
}

// A moving camera with a 718 m draw distance inside a 1 km forest.
func BenchmarkStaticBatchWindow(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		b.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 128*128)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i%128-64)*8, 0, -float32(i/128)*8).Mul4(mgl32.Scale3D(12, 12, 12))
	}
	set, err := r.NewStaticBatch(p.Instances)
	if err != nil {
		b.Fatal(err)
	}
	lo, hi := mgl32.Vec3{-500, -math.MaxFloat32, -718}, mgl32.Vec3{500, math.MaxFloat32, math.MaxFloat32}
	for _, name := range []string{"append-then-filter", "bounded"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				p.Instances = p.Instances[:0]
				shift := mgl32.Vec3{0, 0, float32(i%256) + .25}
				if name == "bounded" {
					if err := r.AppendStaticRange(p, set, shift, lo, hi); err != nil {
						b.Fatal(err)
					}
					continue
				}
				if err := r.AppendStaticAt(p, set, shift); err != nil {
					b.Fatal(err)
				}
				write := 0
				for j := range p.Instances {
					t := &p.Instances[j].Transform
					if t[12] < lo[0] || t[12] > hi[0] || t[14] < lo[2] {
						continue
					}
					if j != write {
						p.Instances[write] = p.Instances[j]
					}
					write++
				}
				p.Instances = p.Instances[:write]
			}
		})
	}
}
