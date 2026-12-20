package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"testing"
)

func TestLiveProbeBudget(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ProbeSize: 16})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 1)
	for _, interval := range []uint32{1, 1, 0} {
		id, err := r.CreateProbe("live")
		if err != nil {
			t.Fatal(err)
		}
		p.Probes = append(p.Probes, gfx.ProbePlacement{Probe: id, BoxMin: mgl32.Vec3{-2, -2, -2}, BoxMax: mgl32.Vec3{2, 2, 2}, RefreshFrames: interval})
	}
	for i, want := range []int{0, 1, 2, 0, 1, 2, 0, 1, -1, -1, 0} {
		if i == 5 {
			if err := r.CaptureProbe(p.Probes[2].Probe); err != nil {
				t.Fatal(err)
			}
		}
		if i == 8 {
			p.Probes[0].RefreshFrames = 4
			p.Probes[1].RefreshFrames = 4
		}
		before := r.stats.ProbeCaptures
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		got := -1
		for j, pl := range p.Probes {
			pr, _ := r.probes.Get(probeHandle(pl.Probe))
			if pr.lastCapture == r.stats.Frames {
				got = j
			}
		}
		if got != want || i > 0 && r.stats.ProbeCaptures-before > 1 {
			t.Fatalf("frame %d: capture %d want %d", i, got, want)
		}
	}
}
