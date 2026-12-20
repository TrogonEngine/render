package render

import (
	"bytes"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// A native frame has no portable traversal nodes to reuse. A failed refit
// must restore the whole tree for the current pose in that same frame.
func TestNativeRayAnimatedFallback(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: true})
	defer closeAll(t, r, dev)
	s := &r.rt
	writes := &rayUploads{Device: dev, scene: s, data: make(map[gfx.BufferID][]byte)}
	cache := &rayCacheTestDevice{Device: writes}
	r.dev = cache
	rigid, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	mesh := cube()
	mesh.Skin = make([]gfx.Influence, 3)
	for i := range mesh.Skin {
		mesh.Skin[i].Weights[0] = 1
	}
	skinned, err := r.CreateMesh(mesh)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{rigid, skinned}, 2)
	p.Environment.RayTracing = true
	pal, joints := p.AddPalette(1)
	p.Instances[1].Palette = pal
	joints[0] = mgl32.Ident4()
	settle(t, r, p)
	if !r.HardwareRayQueriesActive() || len(s.tlas.nodes) != 0 || len(s.poses.nodes) != 0 ||
		len(writes.data[s.blasNodes]) != 0 || len(s.poses.tris) != rayTriangleSize {
		t.Fatal("native frame should prepare shading triangles without portable nodes")
	}

	cache.fail = true
	joints[0] = mgl32.Translate3D(2, 3, 4)
	p.Instances[1].Transform = mgl32.Translate3D(5, 0, 0)
	p.Revision++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.HardwareRayQueriesActive() || !r.views[0].rtOn || len(s.tlas.nodes) != 3 ||
		s.tlas.nodes[0].hi != (mgl32.Vec3{8, 4, 4}) {
		t.Fatalf("missing portable scene or stale world-space bounds: %+v", s.tlas.nodes)
	}
	nodes, tris := writes.data[s.blasNodes], writes.data[s.blasTris]
	if !bytes.HasPrefix(nodes, s.meshes[rigid].nodes) || !bytes.HasPrefix(tris, s.meshes[rigid].tris) {
		t.Fatal("portable scene is missing the static prefix")
	}
	want := mgl32.Vec3{2, 3, 4}
	if rayPosition(nodes[gpuBvhNodeSize:]) != want || rayPosition(tris[rayTriangleSize:]) != want {
		t.Fatal("portable node and triangle uploads must include the updated joint")
	}
	posed := bytes.Clone(s.poses.tris)
	cache.fail = false
	writes.written = 0
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.RayBuildStats() != (RayBuildStats{Built: 2}) || len(s.tlas.nodes) != 0 ||
		len(s.poses.nodes) != 0 || !bytes.Equal(s.poses.tris, posed) || writes.written != rayTriangleSize {
		t.Fatal("native recovery must preserve the pose and upload only the animated triangle")
	}
}

// A driver may expose ray queries but reject combined storage/BLAS usage.
// The same frame must then submit CPU-posed positions to native traversal.
type noRayVertices struct {
	*rayCacheTestDevice
	attempts int
}

func (d *noRayVertices) CreateRayVertexBuffer(*gfx.BufferDesc) (gfx.BufferID, error) {
	d.attempts++
	return 0, gfx.ErrUnsupported
}

func TestNativeRayVertexFallback(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: true})
	defer closeAll(t, r, dev)
	d := &noRayVertices{rayCacheTestDevice: &rayCacheTestDevice{Device: dev}}
	r.dev = d
	m := cube()
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	p.Environment.RayTracing = true
	pal, joints := p.AddPalette(1)
	p.Instances[0].Palette = pal
	for _, x := range []float32{1, 2} {
		joints[0] = mgl32.Translate3D(x, 0, 0)
		p.Revision++
		settle(t, r, p)
		if d.attempts != 1 || !r.rt.gpu.failed || !r.HardwareRayQueriesActive() ||
			len(r.rt.poses.tris) != rayTriangleSize || rayPosition(r.rt.poses.tris)[0] != x {
			t.Fatalf("missing native CPU pose after failed vertex buffer allocation at x=%v, attempts %d", x, d.attempts)
		}
	}
}
