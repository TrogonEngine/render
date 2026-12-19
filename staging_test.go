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
		if off != 0 {
			panic("unexpected joint offset")
		}
		s.data = append(s.data[:0], data...)
	}
	return s.Device.WriteBuffer(id, off, data)
}

func BenchmarkStagedCrowd(b *testing.B) {
	r, p := skinnedCrowd(b, 512)
	s := &stagingDevice{r.dev, r, make([]byte, len(p.Joints)*jointStride)}
	r.dev = s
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
