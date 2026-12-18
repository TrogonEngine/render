package render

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
