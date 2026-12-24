package dynamicgi

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

type probeWrite struct {
	id     gfx.BufferID
	offset uint64
	size   int
}

// Record actual storage contents so partial updates can be checked against
// packing the same world from scratch.
type probeDevice struct {
	gfx.Device
	buf        [][]byte
	writes     []probeWrite
	failWrite  gfx.BufferID
	failSubmit bool
}

func (*probeDevice) Caps() (c gfx.Caps) {
	c.Limits = gfx.BaselineLimits()
	c.Limits.MaxBufferSize, c.Limits.MaxStorageBufferBindingSize = 1<<24, 1<<24
	return c
}

func (d *probeDevice) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	d.buf = append(d.buf, make([]byte, desc.Size))
	return gfx.BufferID(len(d.buf)), nil
}

func (*probeDevice) CreateBindGroup(*gfx.BindGroupDesc) (gfx.BindGroupID, error) { return 1, nil }
func (*probeDevice) Release(gfx.Resource) error                                  { return nil }
func (*probeDevice) Wait(gfx.SubmissionIndex) error                              { return nil }

func (d *probeDevice) WriteBuffer(id gfx.BufferID, offset uint64, data []byte) error {
	if id == d.failWrite {
		return errors.New("failed write")
	}
	copy(d.buf[id-1][offset:offset+uint64(len(data))], data)
	d.writes = append(d.writes, probeWrite{id, offset, len(data)})
	return nil
}

func (d *probeDevice) Submit(*gfx.CommandList) (gfx.SubmissionIndex, error) {
	if d.failSubmit {
		return 0, errors.New("failed submission")
	}
	return 1, nil
}

func TestProbeUploadResidency(t *testing.T) {
	p, src := room()
	s := sceneForTest(t, 3)
	d := &probeDevice{}
	c := &compute{dev: d}
	s.gpu = c
	dispatch := func(out gfx.BufferID) {
		t.Helper()
		d.writes = d.writes[:0]
		if _, _, err := s.Compute(d, out, &p, src, 3, true); err != nil {
			t.Fatal(err)
		}
	}
	dispatch(100)
	if len(d.writes) != len(c.input) {
		t.Fatal("first upload", d.writes)
	}
	for i, w := range d.writes {
		if w != (probeWrite{c.input[i], 0, int(c.sizes[i])}) {
			t.Fatalf("input %d: %+v", i, w)
		}
	}
	// Both rebinding the output and growing the lamp buffer leave all
	// immutable data and the geometry buffers resident.
	dispatch(101)
	if len(d.writes) != 1 || d.writes[0].id != c.input[0] {
		t.Fatal("output change", d.writes)
	}
	p.Lights = []gfx.Light{{Range: 1}, {Range: 2}}
	dispatch(101)
	if len(d.writes) != 1 || d.writes[0].id != c.input[0] {
		t.Fatal("light change", d.writes)
	}
	c.dirty = true
	dispatch(101)
	if len(d.writes) != 3 || d.writes[1].id != c.input[1] || d.writes[2].id != c.input[2] {
		t.Fatal("rebuild", d.writes)
	}
	for _, i := range []int{3, 4} {
		previous := c.input[i]
		c.sizes[i] = 0 // force replacement of just this buffer
		dispatch(101)
		if c.input[i] == previous || len(d.writes) != 2 || d.writes[1].id != c.input[i] {
			t.Fatalf("replaced input %d: %v", i, d.writes)
		}
	}
}

func TestProbeRefitRetries(t *testing.T) {
	p, src := room()
	s := sceneForTest(t, 2)
	d := &probeDevice{}
	c := &compute{dev: d}
	s.gpu = c
	dispatch := func(failure bool) {
		t.Helper()
		d.writes = d.writes[:0]
		_, _, err := s.Compute(d, 100, &p, src, 3, true)
		if (err != nil) != failure {
			t.Fatalf("want failure %t, got %v", failure, err)
		}
	}
	dispatch(false)
	s.world.nodes[3].lo[0] = -4
	s.world.tris[5].a[2] = 8
	indices := []int{5}
	c.refit([]int{3}, indices)
	indices[0] = 0 // caller reuses the index scratch space
	d.failWrite = c.input[2]
	dispatch(true)
	d.failWrite = 0
	s.world.nodes[1].hi[0] = 7
	s.world.tris[4].a[2] = 9
	c.refit([]int{1, 3}, []int{4})
	d.failSubmit = true
	dispatch(true)
	d.failSubmit = false
	s.world.nodes[2].hi[1] = 9
	s.world.tris[1].albedo[1] = .25
	c.refit([]int{2}, []int{1, 4})
	dispatch(false)
	want := []probeWrite{
		{c.input[0], 0, 208},
		{c.input[1], 48, 3 * 48},
		{c.input[2], 80, 80},
		{c.input[2], 4 * 80, 2 * 80},
	}
	if !slices.Equal(d.writes, want) {
		t.Fatalf("retry writes %v, want %v", d.writes, want)
	}
	dispatch(false)
	if len(d.writes) != 1 || d.writes[0].id != c.input[0] {
		t.Fatal("stale writes", d.writes)
	}
	nodes, tris := slices.Clone(d.buf[c.input[1]-1]), slices.Clone(d.buf[c.input[2]-1])
	c.dirty = true
	dispatch(false)
	if !bytes.Equal(nodes, d.buf[c.input[1]-1]) || !bytes.Equal(tris, d.buf[c.input[2]-1]) {
		t.Fatal("refit differs from full upload")
	}
}

// Many disjoint color edits must neither update bounds nor issue one queue
// write per object. Compare the bytes including the tail coalesced at the cap.
func TestProbeFragmentedMaterialEdits(t *testing.T) {
	p, src := room()
	for i := 1; i < 160; i++ {
		instance := p.Instances[0]
		instance.Transform[12] = float32(i * 3)
		p.Instances = append(p.Instances, instance)
	}
	s := sceneForTest(t, 2)
	d := &probeDevice{}
	c := &compute{dev: d}
	s.gpu = c
	dispatch := func() {
		t.Helper()
		d.writes = d.writes[:0]
		if _, _, err := s.Compute(d, 100, &p, src, 3, true); err != nil {
			t.Fatal(err)
		}
	}
	dispatch()
	for i := 1; i < len(p.Instances); i += 2 {
		p.Instances[i].Color[0] = .25
	}
	dispatch()
	if len(d.writes) < 2 || len(d.writes) > 65 {
		t.Fatalf("got %d writes", len(d.writes))
	}
	for _, w := range d.writes[1:] {
		if w.id != c.input[2] || w.size >= int(c.sizes[2]) {
			t.Fatalf("expected partial triangle updates, got %+v", w)
		}
	}
	tris := slices.Clone(d.buf[c.input[2]-1])
	c.dirty = true
	dispatch()
	if !bytes.Equal(tris, d.buf[c.input[2]-1]) {
		t.Fatal("fragmented edits differ from full upload")
	}
}

func TestProbeOneMovingObject(t *testing.T) {
	p, src, middle := cubeGrid(false)
	s := sceneForTest(t, 1)
	d := &probeDevice{}
	c := &compute{dev: d}
	s.gpu = c
	dispatch := func() {
		t.Helper()
		d.writes = d.writes[:0]
		if _, _, err := s.Compute(d, 100, &p, src, 3, false); err != nil {
			t.Fatal(err)
		}
	}
	dispatch()
	p.Instances[middle].Transform[13] = .25
	dispatch()
	var uploaded [6]int
	for _, write := range d.writes {
		uploaded[slices.Index(c.input[:], write.id)] += write.size
	}
	if uploaded[1] == 0 || uploaded[1] > 32*nodeStride || uploaded[2] != 12*triangleStride || uploaded[3]+uploaded[4]+uploaded[5] != 0 {
		t.Fatalf("unexpected upload after moving one cube: %v", uploaded)
	}
	t.Logf("geometry bytes %d of %d", uploaded[1]+uploaded[2], c.sizes[1]+c.sizes[2])
	nodes, tris := slices.Clone(d.buf[c.input[1]-1]), slices.Clone(d.buf[c.input[2]-1])
	c.dirty = true
	if _, _, err := s.Compute(d, 100, &p, src, 3, true); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(nodes, d.buf[c.input[1]-1]) || !bytes.Equal(tris, d.buf[c.input[2]-1]) {
		t.Fatal("sparse movement differs from full upload")
	}
}

func TestProbeTextureResidencyAndRetry(t *testing.T) {
	p, src := sheetScene()
	src.Materials[1].Textures.BaseColor = 1
	src.Textures[1] = sheetMap(1, 1, 255, 0, 0, 255)
	s := sceneForTest(t, 1)
	d := &probeDevice{}
	c := &compute{dev: d}
	s.gpu = c
	dispatch := func(wantWrite bool) {
		t.Helper()
		d.writes = d.writes[:0]
		if _, _, err := s.Compute(d, 100, &p, src, 3, false); err != nil {
			t.Fatal(err)
		}
		written := slices.Contains(d.writes, probeWrite{c.input[5], 0, int(c.sizes[5])})
		if written != wantWrite {
			t.Fatalf("expected texture upload %t, writes %v", wantWrite, d.writes)
		}
	}
	dispatch(true)
	id := c.input[5]
	initial := slices.Clone(d.buf[id-1])
	p.Instances[0].Transform[12] = .25
	dispatch(false)
	src.Textures[1] = sheetMap(1, 1, 0, 255, 0, 255)
	d.failWrite = id
	if _, _, err := s.Compute(d, 100, &p, src, 3, false); err == nil {
		t.Fatal("missed failed texture reload")
	}
	d.failWrite = 0
	dispatch(true)
	if c.input[5] != id || bytes.Equal(initial, d.buf[id-1]) || len(d.writes) != 2 {
		t.Fatalf("expected only lamp and texture updates in place, writes %v", d.writes)
	}
	dispatch(false)
	if len(d.writes) != 0 {
		t.Fatal("unexpected writes after convergence", d.writes)
	}
}
