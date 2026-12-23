//go:build !rust && !(js && wasm)

package wgpu

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

type timestampBatch struct {
	set              *gw.QuerySet
	results, staging *gw.Buffer
	next             uint32
	// Nonzero only for a whole-submission interval. Interior passes do
	// not write timestamps and retain normal render-pass merging.
	first     bool
	remaining int
}

func (q *timestampBatch) pair() (*uint32, *uint32) {
	if q.remaining > 0 {
		q.remaining--
		var begin, end *uint32
		if q.first {
			begin = new(uint32)
			q.first = false
		}
		if q.remaining == 0 {
			last := uint32(1)
			end = &last
		}
		return begin, end
	}
	begin, end := q.next, q.next+1
	q.next += 2
	return &begin, &end
}
func (q *timestampBatch) compute() *gw.ComputePassDescriptor {
	a, b := q.pair()
	if a == nil && b == nil {
		return nil
	}
	return &gw.ComputePassDescriptor{TimestampWrites: &gw.ComputePassTimestampWrites{QuerySet: q.set, BeginningOfPassWriteIndex: a, EndOfPassWriteIndex: b}}
}
func (q *timestampBatch) beginRender(d *gw.RenderPassDescriptor) {
	a, b := q.pair()
	if a == nil && b == nil {
		return
	}
	d.TimestampWrites = &gw.RenderPassTimestampWrites{QuerySet: q.set, BeginningOfPassWriteIndex: a, EndOfPassWriteIndex: b}
}
func (*timestampBatch) endRender(d *gw.RenderPassDescriptor) { d.TimestampWrites = nil }
func (q *timestampBatch) resolve(enc *gw.CommandEncoder) {
	enc.ResolveQuerySet(q.set, 0, q.next, q.results, 0)
	enc.CopyBufferToBuffer(q.results, 0, q.staging, 0, uint64(q.next)*8)
}

// SubmitTimed submits once and synchronously resolves a pair of timestamps
// for every render or compute pass in command order. A nonzero index on
// error means submission succeeded, but timing retrieval failed.
func (d *Device) SubmitTimed(l *gfx.CommandList, dst []time.Duration) (gfx.SubmissionIndex, error) {
	if !d.Caps().Features.Has(gfx.FeatureTimestampQuery) {
		return 0, gfx.ErrUnsupported
	}
	count := 0
	for _, c := range l.Cmds {
		if c.Op == gfx.OpBeginPass || c.Op == gfx.OpBeginCompute {
			count++
		}
	}
	if count != len(dst) || count == 0 || count > 1024 {
		return 0, fmt.Errorf("wgpu: need one timing per pass (1..1024), got %d for %d passes", len(dst), count)
	}
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return 0, gfx.ErrClosed
	}
	period := float64(d.queue.GetTimestampPeriod())
	if !(period > 0) || math.IsInf(period, 0) {
		return 0, fmt.Errorf("wgpu: invalid timestamp period %g", period)
	}
	q, err := d.newTimestampBatch(count)
	if err != nil {
		return 0, err
	}
	defer q.release()
	size := uint64(count) * 16
	idx, err := d.submit(l, q)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), readbackTimeout)
	defer cancel()
	if err := q.staging.Map(ctx, gw.MapModeRead, 0, size); err != nil {
		return idx, err
	}
	defer d.freeCommandBuffers()
	mapping, err := q.staging.MappedRange(0, size)
	if err != nil {
		_ = q.staging.Unmap()
		return idx, err
	}
	err = decodeTimes(mapping.Bytes(), period, dst)
	mapping.Release()
	if unmap := q.staging.Unmap(); err == nil {
		err = unmap
	}
	return idx, err
}

func decodeTimes(raw []byte, period float64, dst []time.Duration) error {
	for i := range dst {
		a, b := binary.LittleEndian.Uint64(raw[16*i:]), binary.LittleEndian.Uint64(raw[16*i+8:])
		ns := float64(b-a) * period
		if b < a || ns >= float64(math.MaxInt64) {
			return fmt.Errorf("wgpu: invalid timestamp interval %d: %d..%d", i, a, b)
		}
		dst[i] = time.Duration(math.Round(ns))
	}
	return nil
}

func (d *Device) newTimestampBatch(count int) (*timestampBatch, error) {
	q := new(timestampBatch)
	var err error
	q.set, err = d.dev.CreateQuerySet(&gw.QuerySetDescriptor{Label: "profile.timestamps", Type: gw.QueryTypeTimestamp, Count: uint32(count * 2)})
	if err != nil {
		return nil, err
	}
	size := uint64(count) * 16
	q.results, err = d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "profile.resolve", Size: size, Usage: gw.BufferUsageQueryResolve | gw.BufferUsageCopySrc})
	if err != nil {
		q.set.Release()
		return nil, err
	}
	q.staging, err = d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "profile.readback", Size: size, Usage: gw.BufferUsageMapRead | gw.BufferUsageCopyDst})
	if err != nil {
		q.results.Release()
		q.set.Release()
		return nil, err
	}
	return q, nil
}

func (q *timestampBatch) release() {
	q.staging.Release()
	q.results.Release()
	q.set.Release()
}

// SubmitFrameTime spans the first through last pass of a submission, including
// any intervening work. Poll without blocking until ready or discard on close.
// An error with a nonzero index affects timing only. No poll means this frame
// was submitted without instrumentation.
func (d *Device) SubmitFrameTime(l *gfx.CommandList) (gfx.SubmissionIndex, func(bool) (time.Duration, bool, error), error) {
	plain := func(timingErr error) (gfx.SubmissionIndex, func(bool) (time.Duration, bool, error), error) {
		idx, err := d.Submit(l)
		if err != nil {
			return idx, nil, err
		}
		return idx, nil, timingErr
	}
	if !d.Caps().Features.Has(gfx.FeatureTimestampQuery) || len(l.Cmds) == 0 ||
		(l.Cmds[0].Op != gfx.OpBeginCompute && l.Cmds[0].Op != gfx.OpBeginPass) ||
		l.Cmds[len(l.Cmds)-1].Op != gfx.OpEndPass {
		return plain(nil)
	}
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return 0, nil, gfx.ErrClosed
	}
	period := float64(d.queue.GetTimestampPeriod())
	if !(period > 0) || math.IsInf(period, 0) {
		return plain(fmt.Errorf("wgpu: invalid timestamp period %g", period))
	}
	q, err := d.newTimestampBatch(1)
	if err != nil {
		return plain(err)
	}
	q.next, q.first = 2, true
	for _, c := range l.Cmds {
		if c.Op == gfx.OpBeginPass || c.Op == gfx.OpBeginCompute {
			q.remaining++
		}
	}
	idx, err := d.submit(l, q)
	if err != nil {
		q.release()
		return idx, nil, err
	}
	mapping, err := q.staging.MapAsync(gw.MapModeRead, 0, 16)
	if err != nil {
		q.release()
		return idx, nil, err
	}
	return idx, func(discard bool) (time.Duration, bool, error) {
		if q == nil {
			return 0, true, gfx.ErrClosed
		}
		d.dev.Poll(gw.PollPoll)
		ready, err := mapping.Status()
		if !ready && !discard && err == nil {
			return 0, false, nil
		}
		defer func() { mapping.Release(); q.release(); q = nil }()
		if err != nil {
			return 0, true, err
		}
		if discard {
			return 0, true, q.staging.Unmap()
		}
		view, err := q.staging.MappedRange(0, 16)
		if err != nil {
			_ = q.staging.Unmap()
			return 0, true, err
		}
		var times [1]time.Duration
		err = decodeTimes(view.Bytes(), period, times[:])
		view.Release()
		if e := q.staging.Unmap(); err == nil {
			err = e
		}
		return times[0], true, err
	}, nil
}
