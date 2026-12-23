package render

import (
	"bytes"
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type meshRecorder struct {
	gfx.Device
	data    map[gfx.BufferID][]byte
	written int
	fail    bool
}

func (d *meshRecorder) WriteBuffer(id gfx.BufferID, offset uint64, b []byte) error {
	if d.fail {
		return gfx.ErrClosed
	}
	if int(offset) != len(d.data[id]) {
		return errors.New("non-contiguous mesh upload")
	}
	d.data[id] = append(d.data[id], b...)
	d.written += len(b)
	return d.Device.WriteBuffer(id, offset, b)
}

func TestStagedMeshUpload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	rec := &meshRecorder{Device: dev, data: make(map[gfx.BufferID][]byte)}
	r.dev = rec
	src := cube()
	ref, err := r.CreateMesh(src)
	if err != nil {
		t.Fatal(err)
	}
	u, err := r.BeginMeshUpload(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.Step(3); err == nil {
		t.Fatal("accepted a sub-word budget")
	}
	for step := 0; step < 10; step++ {
		rec.written = 0
		id, err := u.Step(23) // 20 bytes, including a split across buffers
		if err != nil || rec.written > 20 || rec.written == 0 {
			t.Fatalf("step %d wrote %d bytes: %v", step, rec.written, err)
		}
		if id == 0 {
			if step >= 7 || rec.written != 20 {
				t.Fatalf("incomplete step %d", step)
			}
			continue
		}
		a, _ := r.meshes.Get(meshHandle(ref))
		b, ok := r.meshes.Get(meshHandle(id))
		if !ok || step != 7 || a.center != b.center || a.radius != b.radius || !bytes.Equal(rec.data[a.vbuf], rec.data[b.vbuf]) || !bytes.Equal(rec.data[a.ibuf], rec.data[b.ibuf]) {
			t.Fatal("staged mesh differs from immediate upload")
		}
		u.Cancel()
		if _, err := u.Step(4); !errors.Is(err, gfx.ErrClosed) {
			t.Fatal("published twice")
		}
		return
	}
	t.Fatal("upload never completed")
}

func TestStagedMeshCleanup(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	bad := cube()
	bad.Indices[1] = 3
	if _, err := r.BeginMeshUpload(bad); err == nil {
		t.Fatal("accepted invalid indices")
	}
	rec := &meshRecorder{Device: dev, data: make(map[gfx.BufferID][]byte)}
	r.dev = rec
	for _, end := range []string{"cancel", "write error", "close"} {
		u, err := r.BeginMeshUpload(cube())
		if err != nil {
			t.Fatal(err)
		}
		if id, err := u.Step(144); err != nil || id != 0 {
			t.Fatal("published before indices", err)
		}
		switch end {
		case "cancel":
			u.Cancel()
			u.Cancel()
		case "write error":
			rec.fail = true
			if id, err := u.Step(12); id != 0 || err == nil {
				t.Fatal("ignored failed index upload")
			}
			rec.fail = false
		case "close":
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if len(r.pendingMeshes) != 0 || u.source != nil || u.owner != nil {
			t.Fatal("retained unfinished mesh", end)
		}
	}
}

func TestBatchEndsAfterGrouping(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{NoInstanceCulling: true})
	defer closeAll(t, r, d)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 7)
	// Alternating mirrored and ordinary instances sort into two batches.
	// A later single-group frame must ignore the old rank scratch.
	for i := range p.Instances {
		if i%2 == 0 {
			p.Instances[i].Transform[0] = -1
		}
	}
	p.Instances[5].Fade = .5
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	if len(r.batches) != 2 {
		t.Fatalf("got %d batches", len(r.batches))
	}
	a, b := r.batches[0], r.batches[1]
	if a.first != 0 || a.count != 3 || !a.fading || a.mirrored || b.first != 3 || b.count != 4 || b.fading || !b.mirrored {
		t.Fatalf("wrong ranges %+v %+v", a, b)
	}
	for i := range p.Instances {
		p.Instances[i].Transform[0] = 1
		p.Instances[i].Fade = 0
	}
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	if len(r.batches) != 1 || r.batches[0].count != 7 || r.batches[0].fading {
		t.Fatalf("stale range %+v", r.batches)
	}
}

func TestStagedMorphPayload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{DisableRayTracing: true})
	defer closeAll(t, r, dev)
	rec := &meshRecorder{Device: dev, data: make(map[gfx.BufferID][]byte)}
	r.dev = rec
	src := motionTriangle(true)
	ref, err := r.CreateMesh(src)
	if err != nil {
		t.Fatal(err)
	}
	u, err := r.BeginMeshUpload(src)
	if err != nil {
		t.Fatal(err)
	}
	size := u.Size()
	rec.written = 0
	if id, err := u.Step(size - 4); err != nil || id != 0 || rec.written != size-4 {
		t.Fatal("premature publication", id, err, rec.written)
	}
	id, err := u.Step(4)
	if err != nil || id == 0 || rec.written != size {
		t.Fatal("wrong transfer size", id, err, rec.written, size)
	}
	a, _ := r.meshes.Get(meshHandle(ref))
	b, _ := r.meshes.Get(meshHandle(id))
	if !bytes.Equal(rec.data[a.morphs.deltas], rec.data[b.morphs.deltas]) {
		t.Fatal("morph upload differs")
	}
}
