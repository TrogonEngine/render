package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// SmokeSource injects smoke density and normalized heat per second, plus
// optional upward acceleration (m/s²) within a spherical falloff.
type SmokeSource struct {
	Position                       mgl32.Vec3
	Radius, Density, Heat, Updraft float32
}

// SmokeStep advances a local cubic volume. Min is the packet-space
// lower corner. Moving it translates the entire field, including history.
type SmokeStep struct {
	Min, Wind      mgl32.Vec3
	Width, Seconds float32
	Sources        []SmokeSource
	Reset          bool
}

type smokeField struct {
	box                                          mgl32.Vec4
	layout                                       gfx.BindGroupLayoutID
	group                                        [2]gfx.BindGroupID
	buffer                                       [2]gfx.BufferID
	params                                       gfx.BufferID
	clear, advect, divergence, pressure, project gfx.PipelineID
	data                                         [gpuSmokeParamsSize]byte
	cmd                                          gfx.CommandList
}

func (s *smokeField) init(r *Renderer) error {
	n := r.cfg.SmokeGrid
	if n == 0 {
		return nil
	}
	if n < 8 || n > 64 {
		return fmt.Errorf("render: SmokeGrid must be 8..64")
	}
	size := uint64(n*n*n) * 32
	if !r.dev.Caps().Backend.DesktopCompute() || size > r.cullLimit() || r.limits.MaxStorageBuffersPerShaderStage < 2 ||
		r.checkWorkgroup("smoke", 64, 1) != nil || uint64((n*n*n+63)/64) > r.limits.MaxComputeWorkgroupsPerDimension {
		return fmt.Errorf("render: smoke needs desktop compute and two %d-byte storage buffers: %w", size, gfx.ErrUnsupported)
	}
	var err error
	desc := layoutSmokeCompute()
	if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	if err = r.computePipelines("smoke_compute.wgsl", "smoke", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{
		"cs_smoke_clear": &s.clear, "cs_advect": &s.advect, "cs_divergence": &s.divergence, "cs_pressure": &s.pressure, "cs_project": &s.project,
	}); err != nil {
		return err
	}
	if s.params, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "smoke.params", Size: gpuSmokeParamsSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
		return err
	}
	for i := range s.buffer {
		if s.buffer[i], err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "smoke.field", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopySrc, Tag: gfx.MemInstance}); err != nil {
			return err
		}
	}
	for i := range s.group {
		b := smokeComputeBindings{SmokeParams: s.params, SmokeSrc: s.buffer[i], SmokeDst: s.buffer[1-i]}
		if s.group[i], err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "smoke", Layout: s.layout, Entries: b.entries()}); err != nil {
			return err
		}
	}
	return nil
}

func (s *smokeField) free(r *Renderer) {
	for _, id := range s.group {
		r.Defer(id.Resource())
	}
	for _, id := range [...]gfx.PipelineID{s.clear, s.advect, s.divergence, s.pressure, s.project} {
		r.Defer(id.Resource())
	}
	for _, id := range s.buffer {
		r.Defer(id.Resource())
	}
	r.Defer(s.params.Resource())
	r.Defer(s.layout.Resource())
}

// StepSmoke runs semi-Lagrangian advection, buoyancy and a pressure
// projection on the GPU. Call between frames, once per simulation tick.
// A zero SmokeStep hides and retires the current field.
func (r *Renderer) StepSmoke(step SmokeStep) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: step smoke between frames")
	}
	s := &r.shared.smoke
	n := r.cfg.SmokeGrid
	if s.layout == 0 {
		return fmt.Errorf("render: configure SmokeGrid first: %w", gfx.ErrUnsupported)
	}
	if step.Width == 0 && step.Seconds == 0 && len(step.Sources) == 0 {
		s.box = mgl32.Vec4{}
		return nil
	}
	if !(step.Width >= .1 && step.Width <= 1000 && step.Seconds > 0 && step.Seconds <= .1 && step.Wind.LenSqr() <= 900) ||
		!finite(step.Min[:]...) || len(step.Sources) > 8 {
		return fmt.Errorf("render: invalid smoke step")
	}
	scale := float32(n-1) / step.Width
	u := gpuSmokeParams{Grid: [4]uint32{uint32(n), uint32(len(step.Sources))}, Scale: mgl32.Vec4{scale},
		StepWind: mgl32.Vec4{step.Seconds, step.Wind[0], step.Wind[1], step.Wind[2]}}
	for i, a := range step.Sources {
		p := a.Position.Sub(step.Min).Mul(scale)
		if !(min(p[0], p[1], p[2]) >= 0 && max(p[0], p[1], p[2]) <= float32(n-1) && a.Radius*scale >= 1 && a.Radius <= step.Width &&
			min(a.Heat, a.Density, a.Updraft) >= 0 && max(a.Heat, a.Density, a.Updraft) <= 100) {
			return fmt.Errorf("render: invalid smoke source %d", i)
		}
		u.Source[i] = p.Vec4(1 / (a.Radius * scale))
		u.Rates[i] = mgl32.Vec4{a.Density, a.Heat, a.Updraft}
	}
	u.Encode(s.data[:])
	if err := r.dev.WriteBuffer(s.params, 0, s.data[:]); err != nil {
		return err
	}
	cmd := &s.cmd
	cmd.Reset()
	dispatch := func(pipe gfx.PipelineID, src int) {
		cmd.BeginCompute()
		cmd.SetPipeline(pipe)
		cmd.SetBindGroup(groupSmokeCompute, s.group[src])
		cmd.Dispatch(uint32((n*n*n+63)/64), 1, 1)
		cmd.EndPass()
	}
	if step.Reset || step.Width != s.box[3] {
		dispatch(s.clear, 1)
	}
	dispatch(s.advect, 0)
	dispatch(s.divergence, 1)
	// Odd iteration count leaves pressure in buffer 1. Rendering always
	// consumes buffer 0, so cached view bind groups stay valid.
	for i := range 7 {
		dispatch(s.pressure, i%2)
	}
	dispatch(s.project, 1)
	idx, err := r.dev.Submit(cmd)
	if err != nil {
		return err
	}
	r.last = idx
	s.box = step.Min.Vec4(step.Width)
	return nil
}
