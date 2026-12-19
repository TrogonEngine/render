package render

import (
	"testing"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestBrowserDefersBVHUntilRayTracing(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 1)
	p.Revision = 1
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.rt.bvh.tasks != nil {
		t.Fatal("raster frame started BVH worker")
	}
	p.Environment.RayTracing = true
	p.Revision++
	settle(t, r, p)
	if !r.rt.on || r.rt.meshes[m] == nil {
		t.Fatal("switching to ray tracing did not build the queued mesh")
	}
}

func TestBrowserBVHWorkFollowsTraceRequests(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh := func() gfx.MeshID {
		id, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := mesh(), mesh()
	p := packet([]gfx.MeshID{first, second}, 2)
	p.Revision = 1
	p.Environment.RayTracing = true
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	// Let the worker run to its next wait without submitting another frame.
	time.Sleep(time.Millisecond)
	if n := r.rt.bvh.pending(); n != 1 {
		t.Fatalf("after one ray-traced frame got %d queued builds, want one", n)
	}

	p.Environment.RayTracing = false
	p.Revision++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	third := mesh()
	time.Sleep(time.Millisecond)
	if n := r.rt.bvh.pending(); n != 2 {
		t.Fatalf("after raster upload got %d queued builds, want two", n)
	}

	p.Environment.RayTracing = true
	p.Revision++
	settle(t, r, p)
	for _, id := range []gfx.MeshID{first, second, third} {
		if r.rt.meshes[id] == nil {
			t.Fatalf("missing BVH for mesh %v after resuming", id)
		}
	}
}
