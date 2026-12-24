//go:build !rust && !(js && wasm)

package wgpu

import (
	"fmt"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

// Resolve in the same submission as the compute writes. Mapping is polled
// on subsequent render ticks, never waited upon in the frame loop.
type feedbackCopy struct {
	source, staging *gw.Buffer
	size            uint64
}

func (*feedbackCopy) compute() *gw.ComputePassDescriptor   { return nil }
func (*feedbackCopy) beginRender(*gw.RenderPassDescriptor) {}
func (*feedbackCopy) endRender(*gw.RenderPassDescriptor)   {}
func (f *feedbackCopy) resolve(enc *gw.CommandEncoder) {
	enc.CopyBufferToBuffer(f.source, 0, f.staging, 0, f.size)
}

// SubmitFeedback queues commands followed by a copy of the requested bytes.
// Call the returned poll function until it returns true, or pass nil to
// abandon the result after waiting for the submission. A nonzero index on
// error means the commands were submitted.
func (d *Device) SubmitFeedback(cmd *gfx.CommandList, id gfx.BufferID, size uint64) (gfx.SubmissionIndex, func([]byte) (bool, error), error) {
	d.mu.Lock()
	obj, ok := d.buffers.Get(core.Handle[bufferObj](id))
	if !ok || size == 0 || size%4 != 0 || size > obj.size {
		d.mu.Unlock()
		return 0, nil, fmt.Errorf("wgpu: invalid feedback source or size")
	}
	src := obj.b
	d.mu.Unlock()
	staging, err := d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "feedback.read", Size: size, Usage: gw.BufferUsageCopyDst | gw.BufferUsageMapRead})
	if err != nil {
		return 0, nil, err
	}
	idx, err := d.submit(cmd, &feedbackCopy{src, staging, size})
	if err != nil {
		staging.Release()
		return idx, nil, err
	}
	m, err := staging.MapAsync(gw.MapModeRead, 0, size)
	if err != nil {
		staging.Release()
		return idx, nil, err
	}
	return idx, func(dst []byte) (bool, error) {
		if staging == nil {
			return true, gfx.ErrClosed
		}
		d.dev.Poll(gw.PollPoll)
		ready, err := m.Status()
		if !ready && dst != nil {
			return false, nil
		}
		defer func() { m.Release(); staging.Release(); staging = nil }()
		if err != nil {
			return true, err
		}
		if dst == nil {
			return true, staging.Unmap()
		}
		if uint64(len(dst)) != size {
			_ = staging.Unmap()
			return true, fmt.Errorf("wgpu: invalid feedback destination")
		}
		view, err := staging.MappedRange(0, size)
		if err != nil {
			_ = staging.Unmap()
			return true, err
		}
		copy(dst, view.Bytes())
		view.Release()
		return true, staging.Unmap()
	}, nil
}
