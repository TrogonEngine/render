package render

import "github.com/trogonengine/core/contracts/gfx"

// deletionQueue frees GPU objects only after the GPU has finished every
// submission that may use them (§6 deferred destruction).
//
// An object deferred between frames waits for the newest submission so
// far. An object deferred inside a frame may be used by that frame's
// commands, so it waits for the frame's own submission: it is held in open
// until seal gives it that index. Tags never decrease, so the queue is
// FIFO and collect stops at the first object still in use.
//
// The queue also counts the bytes it holds, so a resize storm, which
// replaces every render target each frame, can be bounded by memory as
// well as by frames (§15.11): see [Renderer.boundDeferred].
type deletionQueue struct {
	open  []deferredItem // deferred during the current frame; after unset
	items []deferredItem // sealed, in tag order
	head  int            // items[:head] are freed
	freed uint64
	bytes uint64 // held by open and items[head:]
}

type deferredItem struct {
	res   gfx.Resource
	after gfx.SubmissionIndex // free once the GPU has completed this
	bytes uint64
}

// deferAfter queues r, holding n bytes, to be freed once submission after
// has completed.
func (q *deletionQueue) deferAfter(r gfx.Resource, n uint64, after gfx.SubmissionIndex) {
	q.items = append(q.items, deferredItem{r, after, n})
	q.bytes += n
}

// deferOpen queues r, holding n bytes, until the current frame is sealed.
func (q *deletionQueue) deferOpen(r gfx.Resource, n uint64) {
	q.open = append(q.open, deferredItem{res: r, bytes: n})
	q.bytes += n
}

// seal tags everything deferred during the frame with the frame's
// submission index.
func (q *deletionQueue) seal(frame gfx.SubmissionIndex) {
	for _, it := range q.open {
		it.after = frame
		q.items = append(q.items, it)
	}
	q.open = q.open[:0]
}

// oldest returns the submission the oldest sealed object waits for, and
// false when no sealed object is waiting.
func (q *deletionQueue) oldest() (gfx.SubmissionIndex, bool) {
	if q.head < len(q.items) {
		return q.items[q.head].after, true
	}
	return 0, false
}

// collect frees, in the order they were deferred, the objects whose
// submission has completed. release errors are passed to onErr.
func (q *deletionQueue) collect(completed gfx.SubmissionIndex, release func(gfx.Resource) error, onErr func(gfx.Resource, error)) {
	for q.head < len(q.items) && q.items[q.head].after <= completed {
		it := q.items[q.head]
		q.items[q.head] = deferredItem{}
		q.head++
		q.freed++
		q.bytes -= it.bytes
		if err := release(it.res); err != nil && onErr != nil {
			onErr(it.res, err)
		}
	}
	switch {
	case q.head == len(q.items):
		q.items, q.head = q.items[:0], 0
	case q.head > 64 && q.head > len(q.items)/2:
		n := copy(q.items, q.items[q.head:])
		q.items, q.head = q.items[:n], 0
	}
}

// pending returns the number of objects not yet freed.
func (q *deletionQueue) pending() int { return len(q.open) + len(q.items) - q.head }

// flush frees everything, open objects included. Call it only once the GPU
// is idle.
func (q *deletionQueue) flush(release func(gfx.Resource) error, onErr func(gfx.Resource, error)) {
	q.seal(0)
	for i := q.head; i < len(q.items); i++ {
		q.items[i].after = 0
	}
	q.collect(0, release, onErr)
}
