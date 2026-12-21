package render

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestPassProfiler(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Views = append(p.Views, p.Views[0])
	var samples []PassSample
	r.SetPassProfiler(func(s PassSample) { samples = append(samples, s) })
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	n := r.Stats().Passes
	if len(samples) != 2*n {
		t.Fatalf("got %d events for %d passes, two views", len(samples), n)
	}
	var draws [2]int
	for j, s := range samples {
		if s.View != j/n || s.Name != r.passes.entries[j%n].pass.Name() || s.Encode < 0 || s.Commands < s.Draws+s.Dispatches {
			t.Fatalf("event %d: %+v", j, s)
		}
		draws[s.View] += s.Draws
	}
	if draws[0] == 0 || draws[1] == 0 {
		t.Fatal(draws)
	}
	r.SetPassProfiler(nil)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(samples) != 2*n {
		t.Fatal("callback ran after disable")
	}
}

func TestGPUFrameProfile(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	p := s.p
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-.1, -1, -1}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true}
	p.Environment.RayTracing = true
	before := s.draw()
	samples, err := s.r.ProfileFrame(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) == 0 {
		t.Fatal("no pass samples")
	}
	var total time.Duration
	var intervals int
	for _, sample := range samples {
		total += sample.GPU
		intervals += sample.GPUIntervals
		if sample.Commands != 0 {
			t.Log(sample.Name, sample.GPUIntervals, sample.GPU)
		}
	}
	if s.r.dev.Caps().Features.Has(gfx.FeatureTimestampQuery) {
		if total <= 0 || intervals < 3 {
			t.Fatalf("invalid GPU samples: %v, %d", total, intervals)
		}
	} else if total != 0 || intervals != 0 {
		t.Fatal("invented timestamp on unsupported device")
	}
	if !bytes.Equal(before.Pix, s.read().Pix) || !bytes.Equal(before.Pix, s.draw().Pix) {
		t.Fatal("profiling altered pixels")
	}
}

type failedReadbackDevice struct {
	gfx.Device
	err error
}

func (d failedReadbackDevice) SubmitTimed(cmds *gfx.CommandList, _ []time.Duration) (gfx.SubmissionIndex, error) {
	idx, err := d.Submit(cmds)
	if err != nil {
		return idx, err
	}
	return idx, d.err
}

func TestProfileFrameReadbackError(t *testing.T) {
	d := null.New(null.Config{Features: gfx.FeatureTimestampQuery})
	failure := errors.New("readback failed")
	r, err := New(failedReadbackDevice{d, failure}, Config{NoBackgroundPrewarm: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	samples, err := r.ProfileFrame(p)
	if !errors.Is(err, failure) || len(samples) == 0 || r.Stats().Frames != 1 || r.captureProfile != nil {
		t.Fatalf("expected CPU samples and one submitted frame, got %d samples, %d frames, %v", len(samples), r.Stats().Frames, err)
	}
	for _, s := range samples {
		if s.GPUIntervals != 0 || s.GPU != 0 {
			t.Fatalf("reported failed measurement: %+v", s)
		}
	}
	if err := r.Render(p); err != nil || r.Stats().Frames != 2 {
		t.Fatalf("next frame after readback failure: %v", err)
	}
}

func TestProfileSubpasses(t *testing.T) {
	f := frameProfile{starts: []int{4, 9, 9, 13}, samples: []PassSample{{Commands: 5}, {}, {Commands: 3}, {Commands: 3}}}
	f.assign([]int{0, 4, 6, 9, 12, 13, 16}, []time.Duration{100, 30, 20, 10, 100, 5, 100})
	for i, want := range []time.Duration{50, 0, 10, 5} {
		if f.samples[i].GPU != want {
			t.Errorf("sample %d: %+v", i, f.samples[i])
		}
	}
}

func TestVulkanPassCapture(t *testing.T) {
	// Exercise both compute and raster intervals with enough pixels to
	// exceed the device timestamp quantum, even on discrete adapters.
	s := newStage(t, 640, 384, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	s.p.Environment.RayTracing = true
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-.1, -1, -1}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true}
	r, p := s.r, s.p
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}}
	s.draw()
	var samples []PassSample
	calls := 0
	capture := func(rows []PassSample, err error) {
		if err != nil {
			t.Fatal(err)
		}
		calls++
		samples = rows
	}
	if err := r.CaptureNextFrame(capture); err != nil {
		t.Fatal(err)
	}
	if r.CaptureNextFrame(capture) == nil {
		t.Fatal("replaced capture")
	}
	profile := r.BeginStreamingProfile("Geometry streaming")
	id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Size: 128, Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Defer(id.Resource())
	if err = r.dev.WriteBuffer(id, 0, make([]byte, 128)); err != nil {
		t.Fatal(err)
	}
	profile(Residency{Pending: 3, Evicted: 1})
	p.Frame++
	s.draw()
	if len(samples) < r.Stats().Passes+4 || samples[0].UploadBytes != 128 || samples[0].Residency.Pending != 3 || samples[0].Residency.Evicted != 1 {
		t.Fatalf("missing streaming stage: %+v", samples)
	}
	var hits, bytes uint64
	var gpu time.Duration
	var draws, dispatches int
	for _, s := range samples {
		if s.LiveBytes == 0 || s.Wait < 0 || s.Wait > s.Encode {
			t.Errorf("invalid memory or wait: %+v", s)
		}
		hits += s.PipelineHits
		bytes += s.UploadBytes
		gpu += s.GPU
		draws += s.Draws
		dispatches += s.Dispatches
	}
	t.Logf("%d stages, %v GPU, %d draws, %d dispatches, %d upload bytes, %d pipeline hits", len(samples), gpu, draws, dispatches, bytes, hits)
	if hits == 0 || bytes <= 128 || draws == 0 || dispatches == 0 || (r.dev.Caps().Features.Has(gfx.FeatureTimestampQuery) && gpu <= 0) {
		t.Fatal("missing per-pass measurements")
	}
	if r.BeginStreamingProfile("ignored") != nil {
		t.Fatal("capture persisted")
	}
	if err := r.CaptureNextFrame(capture); err != nil {
		t.Fatal(err)
	}
	if err := r.CaptureNextFrame(nil); err != nil {
		t.Fatal(err)
	}
	s.draw()
	if calls != 1 {
		t.Fatal("duplicate or cancelled capture", calls)
	}
}
