package render

import (
	"bytes"
	"errors"
	"image"
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestParticleBounds(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	p := packet(nil, 0)
	p.Views[0].Proj = gfx.PerspectiveReverseZ(math.Pi/2, 1, .1)
	p.Billboards = []gfx.Billboard{
		// Keep all three shapes which overlap a side or the near plane,
		// independent of their emitter's center.
		{Position: mgl32.Vec3{2.2, 0, -2}, HalfSize: mgl32.Vec2{.2, .2}, Spin: math.Pi / 4, Center: mgl32.Vec3{100, 0, -2}},
		{Position: mgl32.Vec3{0, 2.5, -2}, HalfSize: mgl32.Vec2{.1, 1}, Up: mgl32.Vec3{0, 1, 0}},
		{Position: mgl32.Vec3{0, 0, -.05}, HalfSize: mgl32.Vec2{.25, .5}, Right: mgl32.Vec3{1, 0, 0}, Up: mgl32.Vec3{0, 0, 1}},
		{Position: mgl32.Vec3{0, 0, 1}, HalfSize: mgl32.Vec2{.2, .2}},
		{Position: mgl32.Vec3{-4, 0, -2}, HalfSize: mgl32.Vec2{.2, .2}},
		{Position: mgl32.Vec3{0, -4, -2}, HalfSize: mgl32.Vec2{.2, .2}},
	}
	original := slices.Clone(p.Billboards)
	for _, disable := range []bool{false, true} {
		r.cfg.NoInstanceCulling = disable
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		want := 3
		if disable {
			want = len(original)
		}
		if len(r.quadOrder) != want || !slices.Equal(original, p.Billboards) {
			t.Fatal("culling or packet mutation", r.quadOrder)
		}
		for _, q := range r.quadOrder {
			if q.index >= want {
				t.Fatal("wrong surviving index", q.index)
			}
		}
	}
}

func TestParticleViewOffsets(t *testing.T) {
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff})
	if err := s.r.AddParticleShader("plain", plainSurface); err != nil {
		t.Fatal(err)
	}
	s.p.Looks = []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("plain")}}
	s.p.Views = append(s.p.Views, s.p.Views[0])
	s.p.Views[1].View = mgl32.Translate3D(-10, 0, 0)
	s.p.Billboards = []gfx.Billboard{
		{Position: mgl32.Vec3{0, 0, -4}, HalfSize: mgl32.Vec2{1, 1}, Look: 1, Color: mgl32.Vec4{0, 1, 0, 1}},
		{Position: mgl32.Vec3{10, 0, -4}, HalfSize: mgl32.Vec2{1, 1}, Look: 1, Color: mgl32.Vec4{0, 0, 1, 1}},
	}
	second := image.NewNRGBA(image.Rect(0, 0, 48, 48))
	check := func(want mgl32.Vec3) {
		t.Helper()
		wantPixel(t, "first view", s.draw(), 24, 24, mgl32.Vec3{0, 1, 0})
		if err := s.r.ReadView(1, second.Pix); err != nil {
			t.Fatal(err)
		}
		wantPixel(t, "second view", second, 24, 24, want)
		if len(s.r.quadRuns) != 2 || s.r.quadRuns[1].first != 1 || len(s.r.instData) != (len(s.r.order)+2)*instanceStride {
			t.Fatalf("unexpected runs %+v", s.r.quadRuns)
		}
	}
	check(mgl32.Vec3{0, 0, 1})
	// Only the second eye merges particles and transparent mesh draws.
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, .5}}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(10, 0, -3).Mul4(mgl32.Scale3D(1, 1, .1))}}
	check(mgl32.Vec3{.5, 0, .5})
}

func TestParticleSparseUploads(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	p := packet(nil, 0)
	for range 256 {
		p.Billboards = append(p.Billboards, gfx.Billboard{Position: mgl32.Vec3{0, 0, -2}, HalfSize: mgl32.Vec2{.2, .2}})
	}
	m := &instanceMirror{Device: dev, r: r, data: make([]byte, len(p.Billboards)*instanceStride)}
	r.dev = m
	check := func(records int) {
		t.Helper()
		m.writes, m.bytes = 0, 0
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		if m.bytes != records*instanceStride || !bytes.Equal(m.data[:len(r.instData)], r.instData) {
			t.Fatalf("uploaded %d bytes, expected %d records and synchronized mirror", m.bytes, records)
		}
	}
	check(256)
	check(0)
	p.Billboards[0].Color[0] = 1
	p.Billboards[255].Seed = .25
	check(2)
	p.Billboards[0].Spin = .5
	p.Billboards[255].Age = .6
	m.writes, m.failAt = 0, 2
	if err := r.prepareInstances(p); !errors.Is(err, errSpanWrite) {
		t.Fatal(err)
	}
	m.failAt = 0
	check(256)
	p.Views[0].View = mgl32.Translate3D(-20, 0, 0)
	check(0)
	if len(r.quadRuns) != 0 || len(r.instData) != 0 {
		t.Fatal("offscreen particles still packed")
	}
	p.Views[0].View = mgl32.Ident4()
	check(256)
}

func BenchmarkParticleVisibility(b *testing.B) {
	for _, name := range []string{"All", "Frustum"} {
		b.Run(name, func(b *testing.B) {
			r, d := newRenderer(b, null.Config{}, Config{NoInstanceCulling: name == "All"})
			defer closeAll(b, r, d)
			p := packet(nil, 0)
			for i := range 10000 {
				p.Billboards = append(p.Billboards, gfx.Billboard{Position: mgl32.Vec3{float32(i%10) * 100, 0, -1 - float32(i*2311%64)}, HalfSize: mgl32.Vec2{.1, .1}})
			}
			m := &instanceWrites{Device: d, r: r}
			r.dev = m
			if err := r.prepareInstances(p); err != nil {
				b.Fatal(err)
			}
			m.bytes = 0
			b.ReportAllocs()
			for b.Loop() {
				for i := range p.Billboards {
					p.Billboards[i].Age += .001
				}
				if err := r.prepareInstances(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(m.bytes)/float64(b.N), "upload-B/op")
		})
	}
}
