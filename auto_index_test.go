package render

import (
	"slices"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func warmIndex(t testing.TB, r *Renderer, p *gfx.FramePacket) {
	t.Helper()
	for range 2 {
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
	}
	if r.index.pending == nil {
		t.Fatal("no background build")
	}
	select {
	case r.index.current = <-r.index.pending:
		r.index.pending = nil
	case <-time.After(10 * time.Second):
		t.Fatal("index timed out")
	}
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	if r.index.current == nil || !r.index.current.reject(1, &p.Instances[1]) {
		t.Fatal("did not reject distant prop")
	}
}

func TestAutoIndexChanges(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{AutoInstanceIndex: true})
	defer closeAll(t, r, dev)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := propPacket(mesh, 100)
	p.Instances = p.Instances[:4096]
	warmIndex(t, r, p)
	check := func() {
		t.Helper()
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		got := slices.Clone(r.order)
		r.cfg.AutoInstanceIndex = false
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		r.cfg.AutoInstanceIndex = true
		if !slices.Equal(got, r.order) {
			t.Fatalf("ordinary and indexed draws differ, counts %d and %d", len(r.order), len(got))
		}
	}
	p.Instances[1].Transform = mgl32.Translate3D(0, 0, -6)
	p.Instances[0], p.Instances[2] = p.Instances[2], p.Instances[0]
	p.Instances = append(p.Instances, p.Instances[1])
	check()
	if !slices.Contains(r.order, 1) || !slices.Contains(r.order, 2) {
		t.Fatal("moved prop disappeared")
	}
	p.Instances = p.Instances[:3072]
	p.Sun.Shadows = true
	check()
	p.Sun.Shadows = false
	p.Probes = []gfx.ProbePlacement{{}}
	check()
	p.Probes = nil
	p.Views = append(p.Views, p.Views[0])
	check()
	p.Views = p.Views[:1]
	p.Views[0].View = mgl32.Translate3D(-10000, 0, 0)
	check()
	if !slices.Contains(r.order, 3) {
		t.Fatal("camera did not reveal indexed prop")
	}
}

func TestAutoIndexCloseDuringBuild(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{AutoInstanceIndex: true})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := propPacket(id, 100)
	for range 2 {
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
	}
	if r.index.pending == nil {
		t.Fatal("no build")
	}
	clear(p.Instances)
}

func BenchmarkAutomaticPropFrame(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{AutoInstanceIndex: true})
	defer closeAll(b, r, dev)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		b.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		b.Fatal(err)
	}
	p := propPacket(mesh, 100)
	warmIndex(b, r, p)
	if err := r.Render(p); err != nil {
		b.Fatal(err)
	}
	writes := &instanceWrites{Device: r.dev, r: r}
	r.dev = writes
	b.ReportAllocs()
	for b.Loop() {
		if err := r.Render(p); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(r.order)), "instances/frame")
}
