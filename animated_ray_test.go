package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Capture what the trace will actually read, including byte offsets.
type rayUploads struct {
	gfx.Device
	scene   *rtScene
	data    map[gfx.BufferID][]byte
	written int
}

func (d *rayUploads) WriteBuffer(id gfx.BufferID, at uint64, data []byte) error {
	if id == d.scene.blasNodes || id == d.scene.blasTris {
		if d.data[id] == nil {
			d.data[id] = make([]byte, d.Bytes(id.Resource()))
		}
		copy(d.data[id][at:], data)
		d.written += len(data)
	}
	return d.Device.WriteBuffer(id, at, data)
}

func rayPosition(b []byte) (v mgl32.Vec3) {
	for k := range v {
		v[k] = math.Float32frombits(binary.LittleEndian.Uint32(b[k*4:]))
	}
	return v
}

func TestAnimatedRayPoses(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	s := &r.rt
	writes := &rayUploads{Device: dev, scene: s, data: make(map[gfx.BufferID][]byte)}
	r.dev = writes
	rest, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	m := cube()
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i] = gfx.Influence{Joints: [4]uint16{0, 1}, Weights: [4]float32{.5, .5}}
	}
	m.Morphs = []gfx.MorphTarget{
		{Vertices: []uint32{0, 1, 2}, Position: [][3]float32{{0, 0, 2}, {0, 0, 2}, {0, 0, 2}}},
		{Vertices: []uint32{0, 1, 2}, Normal: [][3]float32{{1, 0, -1}, {1, 0, -1}, {1, 0, -1}}},
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	// The caller can reuse the source immediately, even during the build.
	clear(m.Skin)
	clear(m.Vertices)
	clear(m.Indices)
	clear(m.Morphs[0].Position)
	p := packet([]gfx.MeshID{rest, id, id, id}, 4)
	p.Environment.RayTracing = true
	p.Morphs = []gfx.MorphWeight{{Weight: .5}, {Target: 1, Weight: 1}}
	pal, joints := p.AddPalette(2)
	joints[0] = mgl32.Scale3D(-2, 1, 2)
	joints[1] = mgl32.Translate3D(6, 0, 0).Mul4(joints[0])
	for i := 1; i < 4; i++ {
		p.Instances[i].Palette = pal
		p.Instances[i].Morphs = gfx.MorphRange{Count: 2}
	}
	pal, joints = p.AddPalette(2)
	joints[0], joints[1] = mgl32.Ident4(), mgl32.Ident4()
	p.Instances[2].Palette = pal
	settle(t, r, p)
	if !s.on || len(s.geometry) != 4 || len(s.poses.cache) != 2 || s.poses.count != 6 {
		t.Fatalf("geometry %+v, %d posed vertices", s.geometry, s.poses.count)
	}
	first := s.geometry[1]
	if first != s.geometry[3] || first.triOff != 1 || first.nodeOff != 1 || s.geometry[2].triOff != 2 {
		t.Fatalf("poses do not share the expected offsets: %+v", s.geometry)
	}
	if first.lo != (mgl32.Vec3{1, 0, 2}) || first.hi != (mgl32.Vec3{3, 1, 2}) || s.tlas.lo[3] != (mgl32.Vec3{4, 0, 2}) {
		t.Fatalf("wrong local or world bounds: %+v, %v", first, s.tlas.lo)
	}
	for i, k := range s.tlas.order {
		g := s.geometry[k]
		if got := s.inst[i].Offsets; got != ([4]uint32{g.nodeOff, g.triOff}) {
			t.Fatalf("wrong instance offsets for %d: %v", k, got)
		}
	}
	nodes, tris := writes.data[s.blasNodes], writes.data[s.blasTris]
	if !bytes.Equal(tris[:rayTriangleSize], s.meshes[rest].tris) || rayPosition(nodes[gpuBvhNodeSize:]) != first.lo {
		t.Fatal("invalid static prefix or refitted node upload")
	}
	v := tris[rayTriangleSize:]
	if rayPosition(v) != (mgl32.Vec3{3, 0, 2}) || binary.LittleEndian.Uint32(v[12:]) != octNormal(mgl32.Vec3{-1, 0, 0}) {
		t.Fatalf("wrong skinned position or mirrored normal: %v %#x", rayPosition(v), binary.LittleEndian.Uint32(v[12:]))
	}

	// Reuse both palette and morph indices, but change their contents.
	writes.written = 0
	p.Joints[1][12] = 10
	p.Morphs[0].Weight = -1
	p.Revision++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if got := rayPosition(tris[rayTriangleSize:]); got != (mgl32.Vec3{5, 0, -4}) {
		t.Fatalf("stale pose: %v", got)
	}
	if writes.written != 2*(gpuBvhNodeSize+rayTriangleSize) {
		t.Fatalf("wrote %d bytes, expected only two posed triangles and two nodes", writes.written)
	}

	// Exceed the device limit with the tail alone. A later frame can trace again.
	limit := r.limits.MaxStorageBufferBindingSize
	r.limits.MaxStorageBufferBindingSize = 2 * rayTriangleSize
	if err := r.prepareRayTracing(p); err != nil || s.on {
		t.Fatalf("missing raster fallback: on=%v, err=%v", s.on, err)
	}
	r.limits.MaxStorageBufferBindingSize = limit
	if err := r.prepareRayTracing(p); err != nil || !s.on {
		t.Fatalf("did not recover after fallback: on=%v, err=%v", s.on, err)
	}

	// Growing only the animated tails must copy the rigid prefix into
	// both replacement buffers.
	oldNodes, oldTris := s.blasNodes, s.blasTris
	for range 8 {
		pal, joints := p.AddPalette(2)
		joints[0], joints[1] = mgl32.Ident4(), mgl32.Ident4()
		in := p.Instances[1]
		in.Palette = pal
		p.Instances = append(p.Instances, in)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if oldNodes == s.blasNodes || oldTris == s.blasTris ||
		!bytes.HasPrefix(writes.data[s.blasNodes], s.meshes[rest].nodes) ||
		!bytes.HasPrefix(writes.data[s.blasTris], s.meshes[rest].tris) {
		t.Fatal("lost the rigid prefix when the animated buffers grew")
	}
}

func TestAnimatedRaySparseRefit(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m := grid(7) // 64 vertices, multiple leaves and mask blocks
	m.Morphs = []gfx.MorphTarget{
		{Vertices: []uint32{31, 63}, Position: [][3]float32{{-5, 0, 0}, {0, 0, 5}}},
		{Vertices: []uint32{32, 33}, Position: [][3]float32{{0, 0, 1}, {0, 0, 10}}, Tangent: [][3]float32{{1, 0, 0}, {0, 1, 0}}},
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 2)
	p.Environment.RayTracing = true
	p.Instances[1].Morphs = gfx.MorphRange{Count: 2}
	p.Morphs = []gfx.MorphWeight{{Weight: 1}, {Target: 1, Weight: 1}}
	settle(t, r, p)
	a := &r.rt.poses
	if len(a.tree) < 3 || a.tree[0].lo[0] != -4 || a.tree[0].hi[2] != 10+m.Vertices[33*6+2] {
		t.Fatalf("wrong root after sparse deformation: %+v", a.tree)
	}
	for i, n := range a.tree {
		var b bvhBin
		if n.count == 0 {
			for _, child := range a.tree[n.leftOrFirst:][:2] {
				b.include(child.lo, child.hi, 1)
			}
		} else {
			for j := n.leftOrFirst * 3; j < (n.leftOrFirst+n.count)*3; j++ {
				v := rayPosition(a.tris[j*16:])
				b.include(v, v, 1)
			}
		}
		if b.lo != n.lo || b.hi != n.hi {
			t.Errorf("node %d bounds %v..%v, want %v..%v", i, n.lo, n.hi, b.lo, b.hi)
		}
	}
	if r.rt.geometry[0].hi[2] >= 1 {
		t.Fatal("refitting overwrote the rest shape")
	}
}

func TestAnimatedRaySubmeshes(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m := cube()
	m.Vertices = append(m.Vertices, 9, 0, 0, 0, 0, 1)
	m.Indices = append(m.Indices, 0, 2, 3)
	m.Submeshes = []gfx.IndexRange{{Count: 3}, {First: 3, Count: 3}}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{3}, Position: [][3]float32{{1, 0, 0}}}}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	glass, err := r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 3)
	p.Environment.RayTracing = true
	p.Instances[1].Submesh, p.Instances[1].Material = 1, glass
	p.Instances[2].Submesh = 1
	p.Morphs = []gfx.MorphWeight{{Weight: 1}}
	for i := range p.Instances {
		p.Instances[i].Morphs = gfx.MorphRange{Count: 1}
	}
	settle(t, r, p)
	s := &r.rt
	if !slices.Equal(s.instOrder, []int32{0, 2}) || s.geometry[0].hi[0] != 1 || s.geometry[1].hi[0] != 10 || s.poses.count != 4 {
		t.Fatalf("unexpected submesh inclusion: %v %+v, %d vertices", s.instOrder, s.geometry, s.poses.count)
	}
	p.Morphs[0].Weight = 0
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(s.poses.tris) != 0 || s.geometry[1].triOff != 1 || s.geometry[1].hi[0] != 9 {
		t.Fatalf("wrong static submesh after removing morph: %+v", s.geometry)
	}
}
