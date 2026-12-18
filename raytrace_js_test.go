package render

import (
	"testing"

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
