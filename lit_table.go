package render

import (
	"errors"

	"github.com/trogonengine/core/contracts/gfx"
)

// extendTable gives the table of the lit pass more room at its end and
// returns where that begins, a multiple of 16. That pass has no binding left,
// so what compute passes prepare for it lies there. What is in the table
// stays. The views are rebuilt around the new buffer.
func (r *Renderer) extendTable(extra uint64) (uint64, error) {
	s := &r.shared
	reader, ok := r.dev.(gfx.BufferReader)
	if !ok || !r.dev.Caps().Backend.DesktopCompute() {
		return 0, gfx.ErrUnsupported
	}
	had := r.dev.Bytes(s.ltc.Resource())
	first := (had + 15) &^ 15
	if first+extra > r.cullLimit() {
		return 0, gfx.ErrUnsupported
	}
	data := make([]byte, had)
	if err := reader.ReadBuffer(s.ltc, 0, data); err != nil {
		return 0, err
	}
	table, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "ltc", Size: first + extra, Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc, Tag: gfx.MemProbe})
	if err != nil {
		return 0, err
	}
	if err := errors.Join(r.dev.WriteBuffer(table, 0, data), r.dev.WriteBuffer(table, first, make([]byte, extra))); err != nil {
		r.Defer(table.Resource())
		return 0, err
	}
	r.Defer(s.ltc.Resource())
	s.ltc = table
	for i := range r.views {
		r.freeTargets(&r.views[i], false)
	}
	r.views = r.views[:0]
	// These hold the table as well and are made again on their next use.
	r.Defer(r.trails.group.Resource())
	r.trails.group = 0
	r.displaced.unbind(r)
	return first, r.remakeLitGroups()
}
