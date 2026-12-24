package render

import "math"

// StripWindow partitions a route into equal-length terrain strips. Distances
// increase along the route. Behind and Ahead bound the visible interval in
// world units. Prefetch counts additional whole strips in front of it.
// Use positive Size, nonnegative distances and a nonnegative Prefetch.
type StripWindow struct {
	Size, Behind, Ahead float64
	Prefetch            int64
}

// StripRange contains inclusive strip indices. Keep [First, Last] resident
// for the duration of Current and draw [DrawFirst, DrawLast]. A strip
// covers [index*Size, (index+1)*Size), including for negative indices.
type StripRange struct {
	Current             int64
	First, Last         int64
	DrawFirst, DrawLast int64
}

// At tests the entire extent of a strip. Its origin can leave the rear
// boundary while its far edge is still visible. Keep route coordinates in
// double precision until the caller builds camera-relative transforms.
func (w StripWindow) At(position float64) StripRange {
	current := int64(math.Floor(position / w.Size))
	// Compare against the two local thresholds. Adding the viewing
	// distance to a long route position can round up to the next strip.
	local := position - float64(current)*w.Size
	back := int64(math.Ceil(w.Behind / w.Size))
	front := int64(math.Ceil(w.Ahead / w.Size))
	first, last := current-back, current+front
	drawFirst, drawLast := first, last
	if local >= w.Behind-float64(back-1)*w.Size {
		drawFirst++
	}
	if local < float64(front)*w.Size-w.Ahead {
		drawLast--
	}
	return StripRange{Current: current, First: first, Last: last + w.Prefetch, DrawFirst: drawFirst, DrawLast: drawLast}
}

// ForwardLimit is a safe inclusive travel limit if a producer stalls after
// loading last. Leave the next missing strip beyond the visible interval.
func (w StripWindow) ForwardLimit(last int64) float64 {
	return float64(last-int64(math.Floor(w.Ahead/w.Size))) * w.Size
}
