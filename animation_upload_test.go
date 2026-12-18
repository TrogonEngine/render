package render

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Exercise format switches, block boundaries and the address of a dense
// target immediately after a sparse target with an odd number of words.
func TestCompactMorphLayout(t *testing.T) {
	if gpuMorphActiveSize != 16 {
		t.Fatalf("%d bytes per active weight", gpuMorphActiveSize)
	}
	const n = 65
	sparse := []uint32{0, 31, 32, 64}
	values := [][3]float32{{1}, {0, 1}, {0, 0, 1}, {-1}}
	var dense gfx.MorphTarget
	for i := range uint32(n) {
		dense.Vertices = append(dense.Vertices, i)
		dense.Position = append(dense.Position, [3]float32{0, 1})
	}
	mesh := &gfx.MeshData{Morphs: []gfx.MorphTarget{
		{Vertices: sparse, Position: values},
		{Vertices: sparse[:3], Normal: values[:3]},
		dense,
		{Vertices: sparse, Tangent: values},
		{},
	}}
	targets, words, err := packMorphs(mesh, n)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []uint32{1, 2, 0, 3} {
		if got := targets[i].address & 3; got != want {
			t.Fatalf("target %d format %d want %d", i, got, want)
		}
	}
	if targets[4].stride != 0 {
		t.Fatal("empty morph allocated")
	}
	if words[0] != 0x80000001 || words[2] != 1 || words[4] != 1 || words[1] != 6 || words[3] != 10 || words[5] != 12 || words[12] != 0x8001 {
		t.Fatalf("sparse positions: %x", words[:14])
	}
	start := targets[2].address
	if start != 32 || words[start] != 0x7fff0000 || words[start+2*(n-1)] != words[start] {
		t.Fatalf("dense target starts at %d", start)
	}
	if len(words) != 164+6+4*5 {
		t.Fatalf("unexpected packed length %d", len(words))
	}
}

type animationMirror struct {
	gfx.Device
	r       *Renderer
	buffers map[gfx.BufferID][]byte
	written [3]int
	fail    gfx.BufferID
}

func (d *animationMirror) WriteBuffer(id gfx.BufferID, offset uint64, data []byte) error {
	for k, buf := range []gfx.BufferID{d.r.morphs.buf, d.r.gpuCasters.bounds, d.r.gpuCasters.blocks} {
		if id != buf {
			continue
		}
		if id == d.fail {
			return errSpanWrite
		}
		if d.buffers[id] == nil {
			d.buffers[id] = make([]byte, d.Bytes(id.Resource()))
		}
		copy(d.buffers[id][offset:], data)
		d.written[k] += len(data)
	}
	return d.Device.WriteBuffer(id, offset, data)
}

func TestAnimationUploadRanges(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{GPUShadowCulling: true, NoInstanceCulling: true, ShadowSize: 64})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(many(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	d := &animationMirror{Device: dev, r: r, buffers: make(map[gfx.BufferID][]byte)}
	r.dev = d
	const n = 1024
	p := packet([]gfx.MeshID{id}, n+1)
	p.Sun.Shadows = true
	for i := range p.Instances {
		p.Instances[i].Morphs = p.AddMorphs([]float32{.5})
	}
	p.Instances = p.Instances[:n]
	check := func(weights, bounds, blocks int) {
		t.Helper()
		d.written = [3]int{}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if want := [3]int{weights, bounds, blocks}; d.written != want {
			t.Fatalf("uploaded %v bytes, want %v", d.written, want)
		}
		s := &r.gpuCasters
		for id, data := range map[gfx.BufferID][]byte{r.morphs.buf: r.morphs.data, s.bounds: s.boundData[:16*len(p.Instances)], s.blocks: s.blockData[:s.active*gpuCasterBlockSize]} {
			if !bytes.Equal(d.buffers[id][:len(data)], data) {
				t.Fatalf("GPU buffer %d stale", id)
			}
		}
	}
	const jobs = n / casterLanes * gpuCasterBlockSize
	check(n*16, n*16, jobs)
	check(0, 0, 0)
	p.Morphs[42].Weight = .75
	check(16, 16, 0)
	p.Instances[1].Transform[12] += 4
	p.Instances[n-1].Transform[12] -= 5
	check(0, 32, 0)
	for _, id := range []gfx.BufferID{r.morphs.buf, r.gpuCasters.bounds} {
		p.Morphs[2].Weight += .25
		d.fail = id
		if err := r.Render(p); !errors.Is(err, errSpanWrite) {
			t.Fatalf("upload failure: %v", err)
		}
		d.fail = 0
		if id == r.morphs.buf {
			check(n*16, 16, 0)
		} else {
			check(0, n*16, jobs)
		}
		check(0, 0, 0)
	}
	// Invalid input aborts packing after the first weight has changed.
	p.Morphs[0].Weight = .8
	p.Instances[1].Morphs.First = 2 * n
	if err := r.Render(p); err == nil {
		t.Fatal("invalid packet accepted")
	}
	p.Instances[1].Morphs.First = 1
	check(n*16, 16, 0)
	p.Instances = p.Instances[:n+1]
	check((n+1)*16, (n+1)*16, jobs+gpuCasterBlockSize)
	check(0, 0, 0)
	p.Instances = p.Instances[:n]
	check(0, 0, 0)
	p.Instances = p.Instances[:n+1]
	d.fail = r.gpuCasters.blocks
	if err := r.Render(p); !errors.Is(err, errSpanWrite) {
		t.Fatalf("job failure: %v", err)
	}
	d.fail = 0
	check(0, (n+1)*16, jobs+gpuCasterBlockSize)
}

func TestAnimationRecordMatchesShader(t *testing.T) {
	var dst, ref [gpuMorphActiveSize]byte
	for _, record := range []gpuMorphActive{
		{Scale: [3]float32{1, -2, 3}, Address: 0xffffffff},
		{Scale: [3]float32{0, 0, 0}, Address: 3},
		{Scale: [3]float32{0, 0, math.Float32frombits(1 << 31)}, Address: 3},
	} {
		record.Encode(ref[:])
		for _, want := range []bool{true, false} {
			s := record.Scale
			if changed := updateRecord16(dst[:], s[0], s[1], s[2], record.Address); changed != want || dst != ref {
				t.Fatalf("record %v changed=%v, got %x want %x", record, changed, dst, ref)
			}
		}
	}
}

func TestMorphWeightCapacityLimit(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	id, err := r.CreateMesh(many(1))
	if err != nil {
		t.Fatal(err)
	}
	// A request for 65 weights would normally grow to 128.
	r.limits.MaxStorageBufferBindingSize = 65 * gpuMorphActiveSize
	p := packet([]gfx.MeshID{id}, 66)
	for i := range p.Instances {
		p.Instances[i].Morphs = p.AddMorphs([]float32{1})
	}
	p.Sun.Shadows = true
	if err := r.prepareInstances(p); err != nil {
		t.Fatal(err)
	}
	if r.morphs.capacity != 65 || r.morphs.count != 65 || r.Stats().Morphs.Overflow != 1 {
		t.Fatalf("capacity %d, weights %d, overflow %d", r.morphs.capacity, r.morphs.count, r.Stats().Morphs.Overflow)
	}
}
