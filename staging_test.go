package render

import (
	"bytes"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

type stagingDevice struct {
	gfx.Device
	r    *Renderer
	data []byte
}

func (s *stagingDevice) WriteBuffer(id gfx.BufferID, off uint64, data []byte) error {
	if id == s.r.shared.joints {
		if n := int(s.Bytes(id.Resource())); len(s.data) < n {
			s.data = make([]byte, n)
		}
		copy(s.data[off:off+uint64(len(data))], data)
	}
	return s.Device.WriteBuffer(id, off, data)
}

func BenchmarkStagedCrowd(b *testing.B) {
	r, p := skinnedCrowd(b, 512)
	s := &stagingDevice{Device: r.dev, r: r}
	r.dev = s
	// skinnedCrowd already uploaded the initial pose before we began
	// observing writes. Seed the staging image before timing sparse edits.
	r.jointData = r.jointData[:0]
	if err := r.uploadJoints(p); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		p.Joints[0][0] += 1
		if err := r.prepareInstances(p); err != nil {
			b.Fatal(err)
		}
	}
	var ref [jointStride]byte
	for i := range p.Joints {
		putFloats(ref[:], p.Joints[i][:])
		if !bytes.Equal(ref[:], s.data[i*jointStride:(i+1)*jointStride]) {
			b.Fatalf("matrix %d", i)
		}
	}
}
