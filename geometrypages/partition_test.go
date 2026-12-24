package geometrypages

import (
	"math"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func grid(n int) *gfx.MeshData {
	m := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangent}
	for y := 0; y <= n; y++ {
		for x := 0; x <= n; x++ {
			u, v := float32(x)/float32(n), float32(y)/float32(n)
			m.Vertices = append(m.Vertices, 4*u-2, 4*v-2, -3, 0, 0, 1, u, v, 1, 0, 0, 1)
		}
	}
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			a := uint32(y*(n+1) + x)
			d := a + uint32(n+1)
			m.Indices = append(m.Indices, a, a+1, d+1, a, d+1, d)
		}
	}
	return m
}

// vertexMap recovers original indices using the grid's authored UVs.
func vertexMap(t *testing.T, m, src *gfx.MeshData) []uint32 {
	t.Helper()
	source := make([]uint32, len(m.Vertices)/12)
	for k := range source {
		v := m.Vertices[k*12:][:12]
		i := int(v[7]*16)*17 + int(v[6]*16)
		if !slices.Equal(v, src.Vertices[12*i:][:12]) {
			t.Fatal("modified source attribute")
		}
		source[k] = uint32(i)
	}
	indices := make([]uint32, len(m.Indices))
	for k, i := range m.Indices {
		indices[k] = source[i]
	}
	return indices
}

// Oppositely wound interior edges cancel. Every exterior edge must match
// the source, including at mixed levels of detail.
func edgesOf(indices []uint32) map[[2]uint32]int {
	edges := make(map[[2]uint32]int)
	for i := 0; i < len(indices); i += 3 {
		for j := range 3 {
			a, b := indices[i+j], indices[i+(j+1)%3]
			if a > b {
				edges[[2]uint32{b, a}]--
			} else {
				edges[[2]uint32{a, b}]++
			}
		}
	}
	for k, v := range edges {
		if v == 0 {
			delete(edges, k)
		}
	}
	return edges
}

func TestPartition(t *testing.T) {
	m := grid(16)
	h, err := Partition(m, 8192, nil)
	if err != nil {
		t.Fatal(err)
	}
	if h.Roots != 1 || len(h.Pages) != 7 || len(h.meshes[0].Indices) >= len(m.Indices) {
		t.Fatal("no coarse representation", h.Roots, len(h.Pages))
	}
	h2, err := Partition(m, 8192, nil)
	if err != nil || !reflect.DeepEqual(h, h2) {
		t.Fatal("non-deterministic build", err)
	}
	expected := map[triangle]int{}
	for i := 0; i < len(m.Indices); i += 3 {
		expected[triangle(m.Indices[i:][:3])]++
	}
	children := make([][]int, len(h.Pages))
	for i, p := range h.Pages {
		if p.Parent != -1 {
			children[p.Parent] = append(children[p.Parent], i)
		}
	}
	for i, p := range h.Pages {
		mesh, err := h.Load(i)
		if err != nil || !fits(len(mesh.Vertices)/12, len(mesh.Indices)/3, 8192, 12) {
			t.Fatal("invalid page", i, err)
		}
		indices := vertexMap(t, mesh, m)
		for k := 0; k < len(indices); k += 3 {
			tri := triangle(indices[k:][:3])
			var points [3]mgl32.Vec3
			for n, v := range tri {
				points[n] = mgl32.Vec3(m.Vertices[v*12:][:3])
				for parent := i; parent != -1; parent = h.Pages[parent].Parent {
					bound := h.Pages[parent]
					if points[n].Sub(bound.Center).Len() > bound.Radius || bound.Error < p.Error {
						t.Fatal("bad subtree bounds")
					}
				}
			}
			if points[1].Sub(points[0]).Cross(points[2].Sub(points[0]))[2] <= 0 {
				t.Fatal("flipped or collapsed triangle")
			}
			if len(children[i]) == 0 {
				expected[tri]--
			}
		}
		if len(children[i]) > 0 {
			var fine []uint32
			for _, j := range children[i] {
				fine = append(fine, vertexMap(t, h.meshes[j], m)...)
			}
			if p.Error <= 0 || !reflect.DeepEqual(edgesOf(indices), edgesOf(fine)) {
				t.Fatal("patch boundary changed", i)
			}
		}
	}
	for tri, count := range expected {
		if count != 0 {
			t.Fatal("triangle coverage", tri, count)
		}
	}
	m.Vertices[0] = 999
	if !reflect.DeepEqual(h, h2) {
		t.Fatal("source mesh still aliased")
	}
}

func TestPartitionValidation(t *testing.T) {
	for _, modify := range []func(m *gfx.MeshData){
		func(m *gfx.MeshData) { m.Format = 4 },
		func(m *gfx.MeshData) { m.Vertices = m.Vertices[:3] },
		func(m *gfx.MeshData) { m.Indices[0] = 8 },
		func(m *gfx.MeshData) { m.Vertices[1] = float32(math.NaN()) },
		func(m *gfx.MeshData) { m.Indices = m.Indices[:5] },
		func(m *gfx.MeshData) { m.Submeshes = []gfx.IndexRange{{First: math.MaxUint32, Count: 6}} },
		func(m *gfx.MeshData) { m.Skin = []gfx.Influence{{}} },
		func(m *gfx.MeshData) { m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{99}}} },
	} {
		m := patch(-1, 1)
		modify(m)
		if _, err := Partition(m, 8192, nil); err == nil {
			t.Fatalf("accepted bad mesh %#v", m)
		}
	}
	if _, err := Partition(patch(-1, 1), 155, nil); err == nil {
		t.Fatal("tiny budget accepted")
	}
	if _, err := Partition(patch(-1, 1), 156, []gfx.MaterialID{1, 2}); err == nil {
		t.Fatal("material count accepted")
	}
	h, err := Partition(patch(-1, 1), 156, nil)
	if err != nil || h.Roots != 2 {
		t.Fatal("border-only triangles should stay pinned", err)
	}
	if _, err := h.Load(2); err == nil {
		t.Fatal("invalid index accepted")
	}
	r := device(t, null.New(null.Config{}))
	if _, err := New(r, h.Config(1, 1)); err == nil {
		t.Fatal("insufficient slots")
	}
	s := start(t, r, h.Config(2, 1))
	p := camera(0, 0)
	if st, err := s.Append(p, 0); err != nil || st.Drawn != 2 {
		t.Fatal(st, err)
	}
}

func TestPartitionRenderedSubmeshes(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	r := device(t, dev)
	var ids []gfx.MaterialID
	for _, color := range []mgl32.Vec4{{1, 0, 0, 1}, {0, 1, 0, 1}} {
		id, err := r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: color}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	m := grid(16)
	half := uint32(len(m.Indices) / 2)
	m.Submeshes = []gfx.IndexRange{{Count: half}, {First: half, Count: half}}
	h, err := Partition(m, 8192, ids)
	if err != nil || h.Roots != 2 || len(h.Pages) != 6 {
		t.Fatal("submesh split", err)
	}
	s := start(t, r, h.Config(len(h.Pages), .01))
	for i, want := range []int{2, 3, 4} {
		p := camera(0, 0)
		st, err := s.Append(p, min(i, 1)*16384)
		if err != nil || st.Drawn != want {
			t.Fatal(st, err)
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		pix := make([]byte, 4*size*size)
		if err := r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		for y := range size {
			for x := range size {
				off := 4 * (y*size + x)
				channel := 0
				if y < size/2 {
					channel = 1
				}
				if pix[off+channel] < 180 || pix[off+1-channel] > 2 {
					t.Fatalf("step %d at %d,%d: %v", i, x, y, pix[off:off+4])
				}
			}
		}
	}
}
