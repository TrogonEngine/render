package render

import (
	"bytes"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// writeResidentRecords compares complete, equally sized GPU records against
// the last successful writes to this buffer. A shorter packet leaves the
// tail resident. Reset the mirror to length zero on buffer replacement.
func writeResidentRecords(dev gfx.Device, id gfx.BufferID, mirror *[]byte, data []byte, stride int) error {
	old := *mirror
	known := min(len(old), len(data))

	// Skip unchanged blocks in bulk. Keep disjoint edits separate until
	// we hit the same queue-call bound as instance uploads.
	var uploads instanceUploads
	start := -1
	for first := 0; first < known; {
		end := min(first+64*stride, known)
		if bytes.Equal(old[first:end], data[first:end]) {
			if start >= 0 {
				uploads.split(start, first)
				start = -1
			}
		} else {
			for i := first; i < end; i += stride {
				if !bytes.Equal(old[i:i+stride], data[i:i+stride]) {
					if start < 0 {
						start = i
					}
				} else if start >= 0 {
					uploads.split(start, i)
					start = -1
				}
			}
		}
		first = end
	}
	if start < 0 {
		start = known
	}
	if start < len(data) {
		uploads.split(start, len(data))
	}
	if uploads.count == 0 {
		return nil
	}
	if err := uploads.write(dev, id, data); err != nil {
		// Earlier writes may already have reached the device. Neither
		// the old nor the new image is safe to compare on a retry.
		*mirror = old[:0]
		return err
	}
	if len(old) < len(data) {
		old = slices.Grow(old, len(data)-len(old))[:len(data)]
	}
	for _, span := range uploads.spans[:uploads.count] {
		copy(old[span.start:span.end], data[span.start:span.end])
	}
	*mirror = old
	return nil
}
