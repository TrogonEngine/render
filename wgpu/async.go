package wgpu

import (
	"fmt"

	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

var _ gfx.AsyncDevice = (*Device)(nil)

// WriteAsync implements [gfx.AsyncDevice].
func (d *Device) WriteAsync(id gfx.BufferID, offset uint64, data []byte) error {
	q := d.dev.AsyncQueue()
	if q == nil {
		return fmt.Errorf("%w: a second queue", gfx.ErrUnsupported)
	}
	return d.writeBuffer(q, id, offset, data)
}

// SubmitAsync implements [gfx.AsyncDevice]. The gpu module refuses bindings
// that belong to the first queue.
func (d *Device) SubmitAsync(l *gfx.CommandList) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.ErrClosed
	}
	q := d.dev.AsyncQueue()
	if q == nil {
		return fmt.Errorf("%w: a second queue", gfx.ErrUnsupported)
	}
	enc, err := d.dev.CreateCommandEncoder(&gw.CommandEncoderDescriptor{AsyncCompute: true})
	if err != nil {
		return fmt.Errorf("wgpu: command encoder: %w", err)
	}
	var pass *gw.ComputePassEncoder
	calls := uint64(0)
	record := func(c *gfx.Command) error {
		if (pass == nil) != (c.Op == gfx.OpBeginCompute) {
			return fmt.Errorf("outside a compute pass, or one inside another")
		}
		switch c.Op {
		case gfx.OpBeginCompute:
			pass, err = enc.BeginComputePass(nil)
			return err
		case gfx.OpEndPass:
			err := pass.End()
			pass = nil
			return err
		case gfx.OpSetPipeline:
			p, ok := d.pipelines.Get(core.Handle[pipelineObj](c.ID))
			if !ok {
				return d.invalid(gfx.PipelineID(c.ID).Resource())
			}
			if p.cp == nil {
				return fmt.Errorf("render pipeline in a compute pass")
			}
			pass.SetPipeline(p.cp)
		case gfx.OpSetBindGroup:
			g, ok := d.bindGroups.Get(core.Handle[bindGroupObj](c.ID))
			if !ok {
				return d.invalid(gfx.BindGroupID(c.ID).Resource())
			}
			pass.SetBindGroup(c.Slot, g.g, nil)
		case gfx.OpDispatch:
			if n := uint64(max(c.Count, c.Instances, c.First)); n > d.caps.Limits.MaxComputeWorkgroupsPerDimension {
				return over("dispatch", "MaxComputeWorkgroupsPerDimension", n, d.caps.Limits.MaxComputeWorkgroupsPerDimension)
			}
			pass.Dispatch(c.Count, c.Instances, c.First)
		default:
			return fmt.Errorf("not on the second queue")
		}
		return nil
	}
	for i := range l.Cmds {
		if err := record(&l.Cmds[i]); err != nil {
			if pass != nil {
				_ = pass.End()
			}
			enc.DiscardEncoding()
			return fmt.Errorf("wgpu: command %d (%s): %w", i, l.Cmds[i].Op, err)
		}
		calls++
	}
	if pass != nil {
		_ = pass.End()
		enc.DiscardEncoding()
		return fmt.Errorf("wgpu: command list ends inside a compute pass")
	}
	cb, err := enc.Finish()
	if err != nil {
		return fmt.Errorf("wgpu: finish: %w", err)
	}
	// The queue takes the commands back to its own pool.
	if _, err := q.Submit(cb); err != nil {
		cb.Release()
		return fmt.Errorf("wgpu: submit to the second queue: %w", err)
	}
	d.stats.Submits++
	d.stats.Commands += uint64(len(l.Cmds))
	d.stats.DriverCalls += calls
	return nil
}
