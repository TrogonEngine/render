package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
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

func TestAnimatedSkyBudgetAndPause(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ProbeSize: 16})
	defer closeAll(t, r, dev)
	p := shadowScene(t, r, 1)
	id, err := r.CreateProbe("promenade")
	if err != nil {
		t.Fatal(err)
	}
	p.Probes = []gfx.ProbePlacement{{Probe: id, RefreshFrames: 5, BoxMin: mgl32.Vec3{-2, -1, -2}, BoxMax: mgl32.Vec3{2, 5, 2}}}
	p.Environment.Daylight.SunRadius = .02
	p.Environment.SkyRefreshFrames = 3
	for i, want := range []int{2, 0, 0, 1, 0, 1, 1, 1, 0, 2, 1} {
		if i < 7 || i >= 9 {
			p.Environment.Sky.Zenith[0] += 0.07
		}
		if i == 7 {
			p.Environment.SkyRefreshFrames = 0
		} // exact cube but stale room
		if i == 9 {
			p.Environment.Daylight.SunRadius = 0
			p.Environment.SkyRefreshFrames = 3
		}
		if i == 10 {
			p.Environment.Daylight.SunRadius = .02
			if err := r.CaptureProbe(id); err != nil {
				t.Fatal(err)
			}
		}
		before := r.stats.ProbeCaptures
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if got := int(r.stats.ProbeCaptures - before); got != want {
			t.Fatalf("frame %d captured %d cubes, want %d", i, got, want)
		}
	}
}

func TestDefersLiveProbeOnceOnSkyFrame(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ProbeSize: 16})
	defer closeAll(t, r, dev)
	p := shadowScene(t, r, 1)
	id, err := r.CreateProbe("moving sky")
	if err != nil {
		t.Fatal(err)
	}
	p.Probes = []gfx.ProbePlacement{{Probe: id, RefreshFrames: 2, BoxMin: mgl32.Vec3{-2, -2, -2}, BoxMax: mgl32.Vec3{2, 2, 2}}}
	p.Environment.SkyRefreshFrames = 2
	p.Environment.Daylight.SunRadius = .02
	for i, want := range []int{2, 0, 1, 1, 2} {
		p.Environment.Sky.Zenith[0] += .05
		if i == 4 {
			if err := r.CaptureProbe(id); err != nil {
				t.Fatal(err)
			}
		}
		before := r.Stats().ProbeCaptures
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if got := int(r.Stats().ProbeCaptures - before); got != want {
			t.Fatalf("frame %d: %d captures, want %d", i, got, want)
		}
	}
}
