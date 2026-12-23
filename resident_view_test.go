package render

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func checkViewSubmit(t *testing.T, r *Renderer, p *gfx.FramePacket, revision uint64, want bool) {
	t.Helper()
	if got, err := r.RenderIfChanged(p, revision); got != want || err != nil {
		t.Fatalf("RenderIfChanged(%d) = %v, %v, want %v, nil", revision, got, err, want)
	}
}

func TestRenderIfChangedIdle(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 1)
	checkViewSubmit(t, r, p, 1, true)
	if !r.Settled(0).GPUBusy {
		t.Fatal("expected a submission in flight")
	}
	before, submits := d.Counts(), d.Stats().Submits
	q := *p
	q.Views = append([]gfx.View(nil), p.Views...)
	if allocs := testing.AllocsPerRun(100, func() {
		q.Frame++
		if drawn, err := r.RenderIfChanged(&q, 1); drawn || err != nil {
			t.Fatalf("idle frame = %v, %v", drawn, err)
		}
	}); allocs != 0 {
		t.Fatalf("idle frame allocated %v times", allocs)
	}
	if d.Counts().Writes != before.Writes || d.Stats().Submits != submits || r.stats.Frames != 1 {
		t.Fatal("idle frames wrote or submitted GPU data")
	}
	if got := r.GPUInstanceStats(); got != (GPUInstanceStats{ReusedViews: 1}) {
		t.Fatalf("idle stats = %+v", got)
	}
	if _, err := r.ReadIDs(&q); err != nil {
		t.Fatal(err)
	}
	if err := r.ReadView(0, make([]byte, 64*32*4)); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, &q, 1, false)
	if r.deletion.pending() != 0 {
		t.Fatal("idle view retained temporary picking textures")
	}
}

func TestRenderIfChangedInvalidation(t *testing.T) {
	r, _ := iblRenderer(t, 16)
	p := packet(nil, 0)
	draw := func(revision uint64) {
		t.Helper()
		checkViewSubmit(t, r, p, revision, true)
		checkViewSubmit(t, r, p, revision, false)
	}
	draw(1)
	p.Views[0].View[12]++
	draw(1)
	p.Views = append(p.Views, p.Views[0])
	draw(1)
	p.Views[1].Width++
	draw(1)
	p.Views[0].Lens.Contrast = .5
	draw(1)
	p.Revision++
	draw(1)
	p.Sun.Ambient++
	draw(1)
	p.Environment.Exposure++
	draw(1)
	p.Environment.Irradiance = &gfx.IrradianceVolume{Res: [3]int{1, 1, 1}, SH: make([][4][3]float32, 1)}
	draw(1)
	p.Environment.Irradiance.Version++
	draw(1)
	draw(2)
	if err := r.SetExposure(1); err != nil {
		t.Fatal(err)
	}
	draw(2)
	r.InvalidateViewCache()
	draw(2)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	draw(2)
	checkViewSubmit(t, r, p, 0, true)
	checkViewSubmit(t, r, p, 0, true)
	draw(2)
}

func TestRenderIfChangedShaderReload(t *testing.T) {
	r, _ := iblRenderer(t, 16)
	p := packet(nil, 0)
	if err := r.RegisterShader(r.MaterialProgram("test.hot", customShader)); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, false)
	if err := r.ReloadShader("test.hot", customShader+"// sync\n"); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, false)
	if err := r.RequestShaderReload("test.hot", customShader+"// async\n"); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, p, 1, true)
}

func TestRenderIfChangedRetry(t *testing.T) {
	r, d := iblRenderer(t, 16)
	p := packet(nil, 0)
	checkViewSubmit(t, r, p, 1, true)
	d.failSubmit = true
	if drawn, err := r.RenderIfChanged(p, 2); drawn || !errors.Is(err, errIBL) {
		t.Fatalf("failed submission = %v, %v", drawn, err)
	}
	d.failSubmit = false
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, false)
	p.Views[0].Width = 0
	checkViewSubmit(t, r, p, 1, false)
	if err := r.ReadView(0, nil); err == nil {
		t.Fatal("collapsed view retained output")
	}
	p.Views[0].Width = 64
	checkViewSubmit(t, r, p, 1, true)
}

func TestRenderIfChangedSurface(t *testing.T) {
	r, d := newRenderer(t, null.Config{SurfaceWidth: 64, SurfaceHeight: 32}, Config{})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Views = append(p.Views, p.Views[0])
	for _, target := range []gfx.ViewTarget{gfx.TargetSurface, gfx.TargetPanel} {
		p.Views[1].Target = target
		checkViewSubmit(t, r, p, 1, true)
		checkViewSubmit(t, r, p, 1, true)
	}
	if r.stats.SurfaceFrames != 4 {
		t.Fatal("reused swapchain image")
	}
}

func TestRenderIfChangedProbes(t *testing.T) {
	r, _ := iblRenderer(t, 16)
	id, err := r.CreateProbe("room")
	if err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Probes = []gfx.ProbePlacement{{Probe: id}}
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, false)
	if err := r.CaptureProbe(id); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, false)
	r.autoGI.active, r.autoGI.remaining = true, 1
	checkViewSubmit(t, r, p, 1, true)
	p.Probes[0].RefreshFrames = 2
	checkViewSubmit(t, r, p, 2, true)
	checkViewSubmit(t, r, p, 2, true)
}

func TestRenderIfChangedTemporal(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	for range 2 {
		for range 1 + len(temporalOffsets()) {
			checkViewSubmit(t, r, p, 1, true)
		}
		checkViewSubmit(t, r, p, 1, false)
		p.Views[0].View[12]++
	}
}

func TestRenderIfChangedLens(t *testing.T) {
	r, _ := iblRenderer(t, 16)
	p := packet(nil, 0)
	p.Views[0].Lens.MotionBlur = .5
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, false)
	p.Views[0].Lens = gfx.Lens{Grain: .1}
	checkViewSubmit(t, r, p, 1, true)
	p.Frame++
	checkViewSubmit(t, r, p, 1, true)
	p.Views[0].Lens = gfx.Lens{AutoExposure: true}
	p.Elapsed = .01
	checkViewSubmit(t, r, p, 1, true)
	checkViewSubmit(t, r, p, 1, true)
}

// Same 100k visible instances as BenchmarkPropFrame. The idle call should
// visit only the view, regardless of the number of objects in the packet.
func BenchmarkRenderIfChangedIdle(b *testing.B) {
	r, d := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		b.Fatal(err)
	}
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		b.Fatal(err)
	}
	p := propPacket(mesh, 1)
	if _, err := r.RenderIfChanged(p, 1); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		p.Frame++
		if drawn, err := r.RenderIfChanged(p, 1); drawn || err != nil {
			b.Fatalf("idle frame = %v, %v", drawn, err)
		}
	}
}
