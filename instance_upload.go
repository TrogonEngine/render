package render

import (
	"encoding/binary"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// The packing loop visits records in GPU order. Keep the largest clean
// gaps, so a few distant changes don't require uploading the entire buffer.
// Bound queue calls even when every other record changes.
const (
	instanceWriteLimit = 8
	minInstanceGap     = 4096
)

type instanceSpan struct{ start, end int }
type instanceUploads struct {
	spans [instanceWriteLimit]instanceSpan
	count int
}

// add consumes non-overlapping ranges in ascending byte order.
func (u *instanceUploads) add(start, end int) {
	if u.count == 0 {
		u.spans[0] = instanceSpan{start, end}
		u.count = 1
		return
	}
	last := &u.spans[u.count-1]
	if start-last.end < minInstanceGap {
		last.end = end
		return
	}
	u.split(start, end)
}

func (u *instanceUploads) split(start, end int) {
	if u.count == len(u.spans) {
		// Merge across the smallest gap, including the new one.
		gap, index := start-u.spans[u.count-1].end, u.count
		for i := 1; i < u.count; i++ {
			if n := u.spans[i].start - u.spans[i-1].end; n < gap {
				gap, index = n, i
			}
		}
		if index == u.count {
			u.spans[index-1].end = end
			return
		}
		u.spans[index-1].end = u.spans[index].end
		copy(u.spans[index:], u.spans[index+1:])
		u.count--
	}
	u.spans[u.count] = instanceSpan{start, end}
	u.count++
}

// write sends only the changed ranges. A caller that reuses its staging
// bytes as a GPU mirror must invalidate them on error, including when an
// earlier range has already reached the device.
func (u *instanceUploads) write(dev gfx.Device, buf gfx.BufferID, data []byte) error {
	for _, span := range u.spans[:u.count] {
		if err := dev.WriteBuffer(buf, uint64(span.start), data[span.start:span.end]); err != nil {
			return err
		}
	}
	return nil
}

// updateRecord16 handles both XYZ + radius and XYZ + target address.
// Assemble two words in registers to avoid a temporary byte array and a
// second copy per weight. Keep the comparison bitwise, including -0.
func updateRecord16(dst []byte, x, y, z float32, w uint32) bool {
	_ = dst[15]
	lo := uint64(math.Float32bits(x)) | uint64(math.Float32bits(y))<<32
	hi := uint64(math.Float32bits(z)) | uint64(w)<<32
	if binary.LittleEndian.Uint64(dst) == lo && binary.LittleEndian.Uint64(dst[8:]) == hi {
		return false
	}
	binary.LittleEndian.PutUint64(dst, lo)
	binary.LittleEndian.PutUint64(dst[8:], hi)
	return true
}
