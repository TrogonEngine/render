package render

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type rejectInstanceBuffer struct{ gfx.Device }

var errInstanceAllocation = errors.New("no space for another instance buffer")

func (d rejectInstanceBuffer) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Label == "instances" {
		return 0, errInstanceAllocation
	}
	return d.Device.CreateBuffer(desc)
}

func TestInstanceCapacityAfterRoomUnload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	use := func(n, want uint32) {
		t.Helper()
		if err := r.resizeInstances(n); err != nil || r.instCap != want {
			t.Fatalf("instances=%d capacity=%d want=%d error=%v", n, r.instCap, want, err)
		}
	}
	use(0, 0)
	use(9500, 16384)
	original := r.instBuf
	for range instanceTrimFrames - 1 {
		use(100, 16384)
	}
	use(9000, 16384)
	// A failed optional resize keeps the old allocation valid. A required
	// growth must report the error instead of packing beyond capacity.
	r.dev = rejectInstanceBuffer{dev}
	for range instanceTrimFrames {
		use(100, 16384)
	}
	if err := r.resizeInstances(20000); !errors.Is(err, errInstanceAllocation) || r.instBuf != original {
		t.Fatal(err, r.instBuf)
	}
	r.dev = dev
	use(1400, 16384)
	for range instanceTrimFrames - 2 {
		use(0, 16384)
	}
	use(300, 2048)
	if r.instBuf == original {
		t.Fatal("oversized buffer retained")
	}
	for range instanceTrimFrames * 2 {
		use(900, 2048)
	}
	use(9500, 16384)
}

// The cull pass's per-frame buffers, grown for the store's 9,000
// culled bottles, trim after sustained low use as the instance buffer
// does; the meshes' own meshlet buffers never trim.
func TestCullBuffersTrimAfterRoomUnload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	c := &r.cull
	use := func(k int, size, want uint64) {
		t.Helper()
		bufs := [5]*gfx.BufferID{&c.meshlets, &c.indices, &c.jobs, &c.out, &c.args}
		if err := r.cullEnsure(k, bufs[k], "test", size, gfx.BufferStorage); err != nil || c.caps[k] != want {
			t.Fatalf("buffer %d: size %d capacity %d want %d error %v", k, size, c.caps[k], want, err)
		}
	}
	const store = 9000 * 288 * 4
	use(3, store, 16<<20)
	for range instanceTrimFrames - 1 {
		use(3, 3*288*4, 16<<20)
	}
	use(3, store, 16<<20) // one busy frame restarts the count
	for range instanceTrimFrames - 1 {
		use(3, 3*288*4, 16<<20)
	}
	use(3, 3*288*4, 4096)
	use(0, store, 16<<20)
	for range instanceTrimFrames * 2 {
		use(0, 64, 16<<20)
	}
}
