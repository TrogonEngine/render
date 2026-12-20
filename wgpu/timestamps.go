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
}

func (q *timestampBatch) pair() (*uint32, *uint32) {
	begin, end := q.next, q.next+1
	q.next += 2
	return &begin, &end
}
func (q *timestampBatch) compute() *gw.ComputePassDescriptor {
	a, b := q.pair()
	return &gw.ComputePassDescriptor{TimestampWrites: &gw.ComputePassTimestampWrites{QuerySet: q.set, BeginningOfPassWriteIndex: a, EndOfPassWriteIndex: b}}
}
func (q *timestampBatch) beginRender(d *gw.RenderPassDescriptor) {
	a, b := q.pair()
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
	var q timestampBatch
	var err error
	q.set, err = d.dev.CreateQuerySet(&gw.QuerySetDescriptor{Label: "profile.timestamps", Type: gw.QueryTypeTimestamp, Count: uint32(count * 2)})
	if err != nil {
		return 0, err
	}
	defer q.set.Release()
	size := uint64(count) * 16
	q.results, err = d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "profile.resolve", Size: size, Usage: gw.BufferUsageQueryResolve | gw.BufferUsageCopySrc})
	if err != nil {
		return 0, err
	}
	defer q.results.Release()
	q.staging, err = d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "profile.readback", Size: size, Usage: gw.BufferUsageMapRead | gw.BufferUsageCopyDst})
	if err != nil {
		return 0, err
	}
	defer q.staging.Release()
	idx, err := d.submit(l, &q)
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
