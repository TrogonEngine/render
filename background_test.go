package render

import (
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// grid is a mesh of 2*n*n triangles over the unit square.
func grid(n int) *gfx.MeshData {
	m := &gfx.MeshData{Label: "grid", Format: gfx.MeshPosNormal}
	for y := 0; y <= n; y++ {
		for x := 0; x <= n; x++ {
			m.Vertices = append(m.Vertices, float32(x)/float32(n), float32(y)/float32(n), float32((x*7+y*13)%17)/100, 0, 0, 1)
		}
	}
	for y := range n {
		for x := range n {
			i := uint32(y*(n+1) + x)
			m.Indices = append(m.Indices, i, i+1, i+uint32(n)+1, i+1, i+uint32(n)+2, i+uint32(n)+1)
		}
	}
	return m
}

// settle renders p until the renderer settles, and returns the number of
// frames it took.
func settle(t *testing.T, r *Renderer, p *gfx.FramePacket) int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for n := 1; ; n++ {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if s := r.Settled(p.Revision); s.Settled {
			return n
		}
		if time.Now().After(deadline) {
			t.Fatalf("not settled after %d frames: %+v", n, r.Settled(p.Revision))
		}
		time.Sleep(time.Millisecond)
	}
}

// By default New queues the built-in pipelines for the background builder
// (§15.18): the first frames with a mesh compile nothing; what waits for
// a pipeline is left out, and the renderer settles once they are built.
func TestBuiltinsBuildInBackground(t *testing.T) {
	dev := null.New(null.Config{RejectShader: func(string) error {
		time.Sleep(5 * time.Millisecond) // a compile takes a while
		return nil
	}})
	r, err := New(dev, Config{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 3)
	p.Revision = 1
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Settled(1); s.Settled || !s.Incomplete {
		t.Fatalf("the first frame drew everything while the built-ins were building: %+v", s)
	}
	frames := settle(t, r, p)
	s := r.Stats().Pipelines
	if s.InFrame != 0 || s.Background < uint64(len(r.BuiltinKeys())) {
		t.Fatalf("pipelines %+v after %d frames", s, frames)
	}
	if r.Stats().Instances == 0 {
		t.Fatal("nothing was drawn once settled")
	}
	// PrewarmBuiltins still works, and builds nothing twice.
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if n := r.Stats().Pipelines.Pipelines; n != s.Pipelines {
		t.Fatalf("PrewarmBuiltins built %d more pipelines", n-s.Pipelines)
	}
}

// PrewarmBuiltins right after New builds the queued keys itself instead
// of waiting for the builder or building them twice.
func TestPrewarmTakesQueuedBuiltins(t *testing.T) {
	dev := null.New(null.Config{})
	r, err := New(dev, Config{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	waitPipelines(t, r)
	s := r.Stats().Pipelines
	if s.Prewarmed+s.Background < uint64(len(r.BuiltinKeys())) || s.Pipelines != len(r.BuiltinKeys()) || s.InFrame != 0 {
		t.Fatalf("pipelines %+v for %d built-in keys", s, len(r.BuiltinKeys()))
	}
}

// A mesh's ray-tracing BVH is built on the background builder, not by
// CreateMesh (§15.18: a large mesh takes long enough to hitch the frame
// that uploads it). Until it is built, frames with ray tracing are not
// settled; then they are, and the mesh is in the scene's buffers.
func TestBVHBuildsInBackground(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	big := grid(300) // 180,000 triangles: about 150 ms of BVH build
	t0 := time.Now()
	m, err := r.CreateMesh(big)
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(t0)
	p := packet([]gfx.MeshID{m}, 2)
	p.Revision = 1
	p.Environment.RayTracing = true
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.rt.bvh.pending() > 0 && r.rt.on {
		// Tracing a scene with no BVH in it hangs lavapipe.
		t.Error("the frame traced rays before any instance had a BVH")
	}
	frames := 1 + settle(t, r, p)
	if frames < 2 {
		t.Errorf("settled at the first frame: the BVH did not wait")
	}
	t0 = time.Now()
	bvhJob{m: big}.build(nil)
	build := time.Since(t0)
	t.Logf("CreateMesh took %v; the BVH takes %v to build; settled after %d frames", took, build, frames)
	if took > build/2 {
		t.Errorf("CreateMesh took %v, the BVH build %v: it built the BVH", took, build)
	}
	rm := r.rt.meshes[m]
	if rm == nil || rm.nTris != uint32(len(big.Indices)/3) || len(rm.tris) != len(big.Indices)*16 {
		t.Fatalf("mesh BVH %+v", rm)
	}
	if r.rt.caps[1] < uint64(len(rm.tris)) {
		t.Fatalf("the triangle buffer holds %d bytes, want %d", r.rt.caps[1], len(rm.tris))
	}

	// A mesh destroyed before its BVH is built never joins the scene.
	gone, err := r.CreateMesh(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyMesh(gone); err != nil {
		t.Fatal(err)
	}
	settle(t, r, p)
	if _, ok := r.rt.meshes[gone]; ok || r.rt.bvh.pending() != 0 {
		t.Fatalf("a destroyed mesh's BVH joined the scene (pending %d)", r.rt.bvh.pending())
	}
}

// Closing the renderer while a BVH is building abandons it.
func TestBVHBuildAbandonedOnClose(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	if _, err := r.CreateMesh(grid(600)); err != nil { // about 0.6 s of BVH build
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	t0 := time.Now()
	closeAll(t, r, dev)
	if d := time.Since(t0); d > 300*time.Millisecond {
		t.Errorf("Close took %v: it waited for the BVH build", d)
	}
}

// Pending room probes are captured one a frame (§15.18): eight probes
// placed at once take eight frames, none of which draws more than one
// probe's six faces, and the renderer settles once all are captured.
func TestProbeCapturesSpreadOverFrames(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	m, _ := r.CreateMesh(cube())
	p := packet([]gfx.MeshID{m}, 3)
	p.Revision = 1
	for i := range MaxProbes {
		id, err := r.CreateProbe("room")
		if err != nil {
			t.Fatal(err)
		}
		x := float32(i * 10)
		p.Probes = append(p.Probes, gfx.ProbePlacement{Probe: id, Position: mgl32.Vec3{x, 1, 0},
			BoxMin: mgl32.Vec3{x - 4, 0, -4}, BoxMax: mgl32.Vec3{x + 4, 3, 4}})
	}
	var perFrame []uint64
	for n := 0; ; n++ {
		before := r.Stats().ProbeCaptures
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		perFrame = append(perFrame, r.Stats().ProbeCaptures-before)
		if r.Settled(1).Settled {
			break
		}
		if n > 100 {
			t.Fatalf("not settled: %+v", r.Settled(1))
		}
	}
	var probes uint64
	for i, c := range perFrame {
		probes += c
		limit := uint64(1)
		if i == 0 {
			limit = 2 // the sky, besides a probe
		}
		if c > limit {
			t.Fatalf("frame %d made %d captures (per frame: %v)", i, c, perFrame)
		}
	}
	if probes != MaxProbes+1 || len(perFrame) < MaxProbes {
		t.Fatalf("captures per frame %v: want the sky and %d probes over at least %d frames", perFrame, MaxProbes, MaxProbes)
	}
}

// Close can race a slow compiler. A valid result retired during shutdown
// is not a failed shader and must not enter the failure cache.
func TestCloseDuringPipelineBuild(t *testing.T) {
	started := make(chan struct{})
	var cache *pipelineCache
	dev := null.New(null.Config{RejectShader: func(string) error {
		close(started)
		<-cache.done
		return nil
	}})
	cache = newPipelineCache(dev, quietLogger(), 0, nil)
	if err := cache.register(&gfx.ShaderProgram{Name: "closing", WGSL: "@vertex fn main() {}"}); err != nil {
		t.Fatal(err)
	}
	cache.Request(gfx.PipelineKey{Shader: "closing"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Error("compiler did not start")
	}
	if err := cache.close(); err != nil {
		t.Fatal(err)
	}
	if err := dev.Close(); err != nil {
		t.Fatal(err)
	}
	if stats := cache.Stats(); stats.Failed != 0 || stats.Pending != 0 || stats.Pipelines != 0 {
		t.Fatalf("shutdown counted a build failure or left work: %+v %v", stats, cache.failed)
	}
}

func TestDisableRayTracingSkipsMeshBuild(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{DisableRayTracing: true})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 2)
	p.Environment.RayTracing = true
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.rt.on || r.rt.bvh.pending() != 0 || len(r.rt.meshes) != 0 {
		t.Fatal("ray tracing or mesh construction active on raster-only renderer")
	}
}
