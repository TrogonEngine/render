package render

import (
	"fmt"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
)

// PassSample records render-thread CPU time and recorded commands for one
// pass in one view. Encode excludes submission, device execution and waits.
// A draw or dispatch counts once, even when indirect.
type PassSample struct {
	Name                        string
	View                        int
	Encode                      time.Duration
	GPU                         time.Duration // sum of measured GPU pass intervals, only for ProfileFrame
	GPUIntervals                int           // zero if no pass was timed
	Commands, Draws, Dispatches int
}

// SetPassProfiler installs an optional synchronous observer. Set it between
// frames. The observer should copy samples only and must not reenter the
// renderer. Pass nil to disable timing and command counting.
func (r *Renderer) SetPassProfiler(observe func(PassSample)) {
	r.profile = observe
}

type passTimer struct {
	begin time.Time
	first int
}

func (p *passTimer) start(r *Renderer) {
	p.first = len(r.cmds.Cmds)
	p.begin = time.Now()
}

func (p *passTimer) finish(r *Renderer, name string, view int) {
	sample := PassSample{Name: name, View: view, Encode: time.Since(p.begin), Commands: len(r.cmds.Cmds) - p.first}
	for _, cmd := range r.cmds.Cmds[p.first:] {
		switch cmd.Op {
		case gfx.OpDraw, gfx.OpDrawIndexed, gfx.OpDrawIndirect, gfx.OpDrawIndexedIndirect:
			sample.Draws++
		case gfx.OpDispatch, gfx.OpDispatchIndirect:
			sample.Dispatches++
		}
	}
	if r.profile != nil {
		r.profile(sample)
	}
	if f := r.captureProfile; f != nil {
		f.samples = append(f.samples, sample)
		f.starts = append(f.starts, p.first)
	}
}

// A successful submit always returns a nonzero index, even when reading
// timestamps subsequently fails. A duration corresponds to each pass begin.
type timedSubmitter interface {
	SubmitTimed(*gfx.CommandList, []time.Duration) (gfx.SubmissionIndex, error)
}

type frameProfile struct {
	samples []PassSample
	starts  []int
	readErr error
}

// ProfileFrame renders one frame and returns CPU and, on devices with
// timestamp queries, GPU samples. Native query readback blocks. Use at a
// capture boundary, not in a continuous render loop. A readback error may
// accompany valid CPU samples for an already submitted frame.
func (r *Renderer) ProfileFrame(p *gfx.FramePacket) ([]PassSample, error) {
	if r.inFrame || r.captureProfile != nil {
		return nil, fmt.Errorf("render: cannot profile inside a frame")
	}
	f := new(frameProfile)
	r.captureProfile = f
	defer func() { r.captureProfile = nil }()
	if err := r.Render(p); err != nil {
		return nil, err
	}
	return f.samples, f.readErr
}

func (r *Renderer) submitFrame() (gfx.SubmissionIndex, error) {
	f := r.captureProfile
	if f == nil || !r.dev.Caps().Features.Has(gfx.FeatureTimestampQuery) {
		return r.dev.Submit(&r.cmds)
	}
	timed, ok := r.dev.(timedSubmitter)
	if !ok {
		return r.dev.Submit(&r.cmds)
	}
	// Include pre-view probe captures and trailing blits in the query order,
	// but only attribute subpasses inside each registered pass to its sample.
	var starts []int
	for i, c := range r.cmds.Cmds {
		if c.Op == gfx.OpBeginPass || c.Op == gfx.OpBeginCompute {
			starts = append(starts, i)
		}
	}
	// An oversized capture still renders with CPU samples. WebGPU limits
	// a single timestamp query set to 2048 queries (two per interval).
	if len(starts) == 0 || len(starts) > 1024 {
		return r.dev.Submit(&r.cmds)
	}
	times := make([]time.Duration, len(starts))
	idx, err := timed.SubmitTimed(&r.cmds, times)
	if err != nil {
		if idx == 0 {
			return 0, err
		}
		f.readErr = fmt.Errorf("render: frame submitted, GPU timing unavailable: %w", err)
		return idx, nil
	}
	f.assign(starts, times)
	return idx, nil
}
func (f *frameProfile) assign(starts []int, times []time.Duration) {
	k := 0
	for i, first := range f.starts {
		s := &f.samples[i]
		for k < len(starts) && starts[k] < first {
			k++
		}
		for k < len(starts) && starts[k] < first+s.Commands {
			s.GPU += times[k]
			s.GPUIntervals++
			k++
		}
	}
}
