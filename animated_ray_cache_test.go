package render

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Measure only ray preparation, including uploads on a null device. All
// instances use the same mesh but distinct palettes, as in a crowd.
func BenchmarkPortableRayPoses(b *testing.B) {
	for _, motion := range []string{"static", "one", "all"} {
		b.Run(motion, func(b *testing.B) {
			r, dev := newRenderer(b, null.Config{}, Config{})
			defer closeAll(b, r, dev)
			writes := &rayUploads{Device: dev, scene: &r.rt, data: make(map[gfx.BufferID][]byte)}
			r.dev = writes
			m := grid(31)
			m.Skin = make([]gfx.Influence, len(m.Vertices)/6)
			for i := range m.Skin {
				m.Skin[i].Weights[0] = 1
			}
			id, err := r.CreateMesh(m)
			if err != nil {
				b.Fatal(err)
			}
			p := packet([]gfx.MeshID{id}, 32)
			p.Environment.RayTracing = true
			for i := range p.Instances {
				pal, joints := p.AddPalette(1)
				joints[0] = mgl32.Translate3D(float32(i), 0, 0)
				p.Instances[i].Palette = pal
			}
			deadline := time.Now().Add(30 * time.Second)
			for r.collectBVHs() {
				if time.Now().After(deadline) {
					b.Fatal("ray build did not finish")
				}
				time.Sleep(time.Millisecond)
			}
			if err := r.prepareRayTracing(p); err != nil || !r.rt.on || len(r.rt.geometry) != 32 {
				b.Fatal(err, len(r.rt.geometry))
			}
			writes.written = 0
			b.ReportAllocs()
			for b.Loop() {
				if motion == "one" {
					p.Joints[4][12] += .01
				}
				if motion == "all" {
					for i := range p.Joints {
						p.Joints[i][12] += .01
					}
				}
				if err := r.prepareRayTracing(p); err != nil || !r.rt.on {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(writes.written)/float64(b.N), "blas-B/op")
		})
	}
}

type interruptedPoseDevice struct {
	*rayUploads
	fail error
}

func (d *interruptedPoseDevice) WriteBuffer(id gfx.BufferID, at uint64, data []byte) error {
	if d.fail != nil && id == d.scene.blasTris {
		return d.fail
	}
	return d.rayUploads.WriteBuffer(id, at, data)
}

func TestPortablePoseCache(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	s := &r.rt
	d := &interruptedPoseDevice{rayUploads: &rayUploads{Device: dev, scene: s, data: make(map[gfx.BufferID][]byte)}}
	r.dev = d
	rest, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	m := cube()
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0}, Position: [][3]float32{{0, 0, 2}}}}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 3)
	p.Environment.RayTracing = true
	p.Morphs = make([]gfx.MorphWeight, 3)
	for i := range p.Instances {
		pal, joints := p.AddPalette(1)
		joints[0] = mgl32.Translate3D(float32(i), 0, 0)
		p.Instances[i].Palette = pal
		p.Morphs[i].Weight = .5
		p.Instances[i].Morphs = gfx.MorphRange{First: uint32(i), Count: 1}
	}
	settle(t, r, p)
	const size = gpuBvhNodeSize + rayTriangleSize
	check := func(want int) {
		t.Helper()
		d.written = 0
		if err := r.Render(p); err != nil || !s.on {
			t.Fatal(err)
		}
		if d.written != want {
			t.Fatalf("wrote %d BLAS bytes, want %d", d.written, want)
		}
		if !bytes.Equal(d.data[s.blasNodes][s.staticNodes:][:len(s.poses.nodes)], s.poses.nodes) ||
			!bytes.Equal(d.data[s.blasTris][s.staticTris:][:len(s.poses.tris)], s.poses.tris) {
			t.Fatal("resident GPU geometry differs from packed poses")
		}
		for i, in := range p.Instances {
			g := s.geometry[i]
			want := mgl32.Vec3{p.Joints[in.Palette-1][12], 0, 2 * p.Morphs[in.Morphs.First].Weight}
			if got := rayPosition(d.data[s.blasTris][g.triOff*rayTriangleSize:]); got != want || g.lo[0] != want[0] || g.hi[2] != want[2] {
				t.Fatalf("instance %d: got %v bounds %+v, want %v", i, got, g, want)
			}
		}
	}
	check(0)
	p.Instances[0].Transform = mgl32.Translate3D(5, 0, 0)
	check(0)
	if s.tlas.lo[0][0] != 5 || s.poses.verticesReady {
		t.Fatal("world transform should only update top-level bounds")
	}
	p.Joints[1][12] = 6
	check(size)
	p.Morphs[0].Weight = 1
	check(size)
	check(0)

	// Reordering poses with different geometry must update both offsets.
	p.Instances[0], p.Instances[2] = p.Instances[2], p.Instances[0]
	check(3 * size) // one tiny gap coalesced into the upload
	check(0)

	// A failed triangle write leaves nodes at the new pose but triangles at
	// the old pose. Do not publish these inputs until both writes succeed.
	p.Joints[0][12] = 7
	d.fail = errors.New("interrupted pose upload")
	if err := r.Render(p); !errors.Is(err, d.fail) {
		t.Fatalf("missing injected upload error: %v", err)
	}
	d.fail = nil
	check(3 * size)
	check(0)

	// Reallocation must restore all CPU tails even on a hit in the first
	// slots. A subsequent mesh removal moves the tails to offset zero.
	old := s.blasTris
	for i := 3; i < 9; i++ {
		pal, joints := p.AddPalette(1)
		joints[0] = mgl32.Translate3D(float32(i), 0, 0)
		in := p.Instances[0]
		in.Palette = pal
		p.Instances = append(p.Instances, in)
	}
	check(10 * size)
	if old == s.blasTris {
		t.Fatal("expected larger buffer")
	}
	check(0)
	if err := r.DestroyMesh(rest); err != nil {
		t.Fatal(err)
	}
	check(9 * size)
	check(0)
}

func TestPortablePoseNewPart(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m := cube()
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	m.Indices = append(m.Indices, 2, 1, 0)
	m.Submeshes = []gfx.IndexRange{{Count: 3}, {First: 3, Count: 3}}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 2)
	p.Environment.RayTracing = true
	for i := range p.Instances {
		pal, joints := p.AddPalette(1)
		joints[0] = mgl32.Translate3D(float32(i*10), 0, 0)
		p.Instances[i].Palette = pal
	}
	settle(t, r, p)
	// Scratch vertices contain the previous frame's second palette. The
	// first part is cached but the new second part needs the first palette.
	p.Instances[1].Palette = p.Instances[0].Palette
	p.Instances[1].Submesh = 1
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if g := r.rt.geometry[1]; g.lo[0] != 0 || g.hi[0] != 1 {
		t.Fatal("new part used unrelated scratch vertices", g)
	}
}

// Stable input at the same slot cannot reuse an old tail offset after
// another mesh ahead of it changes size. Excess slots must still render.
func TestPortablePoseLayout(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	s := &r.rt
	d := &rayUploads{Device: dev, scene: s, data: make(map[gfx.BufferID][]byte)}
	r.dev = d
	create := func(m *gfx.MeshData) gfx.MeshID {
		m.Skin = make([]gfx.Influence, len(m.Vertices)/6)
		for i := range m.Skin {
			m.Skin[i].Weights[0] = 1
		}
		id, err := r.CreateMesh(m)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	small, large := create(cube()), create(grid(4))
	p := packet([]gfx.MeshID{small}, maxPortablePoseSlots+1)
	p.Environment.RayTracing = true
	for i := range p.Instances {
		pal, joints := p.AddPalette(1)
		joints[0] = mgl32.Translate3D(float32(i), 0, 0)
		p.Instances[i].Palette = pal
	}
	settle(t, r, p)
	d.written = 0
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(s.poses.slots) != maxPortablePoseSlots || d.written != gpuBvhNodeSize+rayTriangleSize {
		t.Fatalf("cache slots %d, uncached bytes %d", len(s.poses.slots), d.written)
	}
	p.Instances[0].Mesh = large
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s.geometry[1].triOff != 32 {
		t.Fatal(s.geometry[1])
	}
	for i, g := range s.geometry[1:] {
		want := mgl32.Vec3{float32(i + 1), 0, 0}
		if rayPosition(d.data[s.blasTris][g.triOff*rayTriangleSize:]) != want || rayPosition(d.data[s.blasNodes][g.nodeOff*gpuBvhNodeSize:]) != want {
			t.Fatalf("stale data for pose %d at updated offsets %+v", i+1, g)
		}
	}
}
