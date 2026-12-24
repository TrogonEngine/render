package render

import (
	"github.com/trogonengine/core/contracts/gfx"
)

// With Config.AsyncCompute a liquid moves on the device's second queue, beside
// the drawing of the frame. The two may not share the particles at any time,
// so the simulation ends with a copy into one of two buffers. A frame draws
// the one that nothing writes meanwhile. That is what the steps before the
// last frame left, so a moving liquid is drawn one frame late.
//
// The device makes the queues wait for each other where a buffer changes
// hands: a step waits for the frame before the current one, which drew from
// the copy that the step writes.
type liquidAsync struct {
	dev    gfx.AsyncDevice // nil without the second queue
	copies [2]gfx.BufferID
	groups [2]gfx.BindGroupID
	used   [2]uint32
	last   int    // the copy that the last step wrote
	frame  uint64 // the frame that the last step ran beside
}

// asyncDevice returns the second queue if the configuration asks for it.
func (r *Renderer) asyncDevice() gfx.AsyncDevice {
	if !r.cfg.AsyncCompute || !r.dev.Caps().Features.Has(gfx.FeatureAsyncCompute) {
		return nil
	}
	dev, _ := r.dev.(gfx.AsyncDevice)
	return dev
}

func (a *liquidAsync) create(r *Renderer, l *Liquid) error {
	a.frame = r.stats.Frames - 1 // no step yet
	for i := range a.copies {
		var err error
		if a.copies[i], err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "liquid.shown", Size: uint64(l.cfg.Particles) * 16,
			Usage: gfx.BufferStorage | gfx.BufferVertex, Tag: gfx.MemMesh, Async: true}); err != nil {
			return err
		}
		if a.groups[i], err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "liquid.shown", Layout: r.liquids.programs.showLayout,
			Entries: []gfx.BindGroupEntry{{Binding: 0, Buffer: l.place}, {Binding: 1, Buffer: a.copies[i]}}}); err != nil {
			return err
		}
	}
	return nil
}

func (a *liquidAsync) drop(r *Renderer) {
	for i := range a.copies {
		r.Defer(a.groups[i].Resource())
		r.Defer(a.copies[i].Resource())
	}
	*a = liquidAsync{}
}

// begin picks the copy of a step. More steps beside the same frame go to the
// same one.
func (a *liquidAsync) begin(r *Renderer) {
	if a.dev != nil && a.frame != r.stats.Frames {
		a.frame, a.last = r.stats.Frames, 1-a.last
	}
}

// beside reports whether the last step runs beside the frame that comes next,
// or that is being drawn.
func (l *Liquid) beside() bool {
	return l.async.dev != nil && l.async.frame == l.r.stats.Frames
}

// shown is what a frame draws of the liquid: the particles and their number.
func (l *Liquid) shown() (gfx.BufferID, uint32) {
	a := &l.async
	if a.dev == nil {
		return l.place, l.used
	}
	i := a.last
	if l.beside() {
		i = 1 - i
	}
	return a.copies[i], a.used[i]
}

func (l *Liquid) visible() bool {
	_, used := l.shown()
	return used != 0
}

// writeStep uploads data for the next step.
func (l *Liquid) writeStep(b gfx.BufferID, data []byte) error {
	if l.async.dev != nil {
		return l.async.dev.WriteAsync(b, 0, data)
	}
	return l.r.dev.WriteBuffer(b, 0, data)
}

// submitStep submits the step that c holds.
func (l *Liquid) submitStep(c *gfx.CommandList, used uint32) error {
	r, a := l.r, &l.async
	if a.dev != nil {
		c.BeginCompute()
		c.SetPipeline(r.liquids.programs.show)
		c.SetBindGroup(0, a.groups[a.last])
		c.Dispatch((used+63)/64, 1, 1)
		c.EndPass()
		if err := a.dev.SubmitAsync(c); err != nil {
			return err
		}
		a.used[a.last] = used
		return nil
	}
	idx, err := r.dev.Submit(c)
	if err != nil {
		return err
	}
	r.last = idx
	return nil
}

// buildShow makes the program of the copy.
func (s *liquidPrograms) buildShow(r *Renderer) (err error) {
	if s.show != 0 {
		return nil
	}
	if s.showLayout == 0 {
		if s.showLayout, err = r.dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "liquid_show", Entries: []gfx.BindingLayout{
			{Binding: 0, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
			{Binding: 1, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer}}}); err != nil {
			return err
		}
	}
	return r.computePipelines("liquid_show.wgsl", "liquid", []gfx.BindGroupLayoutID{s.showLayout}, map[string]*gfx.PipelineID{"cs_liquid_show": &s.show})
}
