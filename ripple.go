package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// RippleConfig anchors a square simulation patch at absolute XZ coordinates.
// Width is in metres, Grid counts intervals per side, Speed is metres/second.
// Defaults are a 32 m patch with 128 intervals and 3 m/s wave speed.
type RippleConfig struct {
	Center       [2]float64
	Width, Speed float32
	Grid         int
}

// WaterImpact applies one signed displacement in metres. Position is in
// packet XZ and Radius is in metres. A frame may submit up to 64 impacts.
type WaterImpact struct {
	Position       mgl32.Vec2
	Radius, Height float32
}

type rippleField struct {
	cfg                        RippleConfig
	clock, lastImpact          int64
	active                     bool
	index                      int
	size                       uint32
	vertices                   uint32
	step, inject, clear, apply gfx.PipelineID
	layout                     gfx.BindGroupLayoutID
	group                      [2]gfx.BindGroupID
	buffer                     [2]gfx.BufferID
	params                     gfx.BufferID
	bytes                      [gpuRippleParamsSize]byte
	cmd                        gfx.CommandList
}

// EnableRipples creates or replaces a Vulkan wave simulation. It adds
// short-lived detail to the live water vertex buffer after CPU buoyancy
// and wake evaluation, without reading back the grid. Call between draws.
func (o *Ocean) EnableRipples(c RippleConfig) error {
	r := o.r
	if r == nil || r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: enable ripples between frames")
	}
	m, ok := r.meshes.Get(meshHandle(o.mesh))
	if !ok {
		return gfx.ErrInvalidHandle
	}
	if c.Width == 0 {
		c.Width = 32
	}
	if c.Speed == 0 {
		c.Speed = 3
	}
	if c.Grid == 0 {
		c.Grid = 128
	}
	// Keep the Courant number below the 2D five-point stencil limit.
	if c.Grid < 16 || c.Grid > 512 || !(c.Width >= 1 && c.Width <= 10000 && c.Speed > 0 &&
		c.Speed*float32(c.Grid)/(60*c.Width) <= .65 && math.Abs(c.Center[0]) < 1e15 && math.Abs(c.Center[1]) < 1e15) {
		return fmt.Errorf("render: invalid ripple grid or unstable wave speed")
	}
	f := &rippleField{cfg: c, size: uint32(c.Grid + 1), vertices: uint32(len(o.data) / meshVertexStride)}
	if err := f.init(r, m); err != nil {
		f.free(r)
		return err
	}
	m.ripples.free(r)
	m.ripples = f
	// Keep HeightAt backed by the previous successful upload on errors.
	if len(o.scratch) == 0 || &o.data[0] == &o.scratch[0] {
		o.scratch = make([]byte, len(o.data))
	}
	return nil
}

func (f *rippleField) init(r *Renderer, m *mesh) error {
	size := uint64(f.size) * uint64(f.size) * 8
	limit := r.limits.MaxComputeWorkgroupsPerDimension
	if r.dev.Caps().Backend != gfx.BackendVulkan || !m.storage || r.limits.MaxStorageBuffersPerShaderStage < 3 ||
		size > r.cullLimit() || uint64(f.vertices)*meshVertexStride > r.cullLimit() ||
		r.checkWorkgroup("ripple", 8, 8) != nil || r.checkWorkgroup("ripple", 64, 1) != nil ||
		uint64((f.size+7)/8) > limit || uint64((f.vertices+63)/64) > limit {
		return fmt.Errorf("render: ripple patch needs Vulkan compute and ocean vertex storage: %w", gfx.ErrUnsupported)
	}
	var err error
	desc := layoutRippleCompute()
	f.layout, err = r.dev.CreateBindGroupLayout(&desc)
	if err != nil {
		return err
	}
	if err = r.computePipelines("ripple_compute.wgsl", "ocean.ripple", []gfx.BindGroupLayoutID{f.layout}, map[string]*gfx.PipelineID{
		"cs_ripple_clear": &f.clear, "cs_impact": &f.inject, "cs_propagate": &f.step, "cs_ripple_mesh": &f.apply,
	}); err != nil {
		return err
	}
	f.params, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "ripple.controls", Size: gpuRippleParamsSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
	if err != nil {
		return err
	}
	for i := range f.buffer {
		f.buffer[i], err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "ripple.heights", Size: size, Usage: gfx.BufferStorage, Tag: gfx.MemMesh})
		if err != nil {
			return err
		}
	}
	for i := range f.group {
		b := rippleComputeBindings{RippleParams: f.params, RippleSrc: f.buffer[i], RippleDst: f.buffer[1-i], RippleMesh: m.vbuf}
		f.group[i], err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "ripple", Layout: f.layout, Entries: b.entries()})
		if err != nil {
			return err
		}
	}
	return nil
}

func (f *rippleField) free(r *Renderer) {
	if f == nil {
		return
	}
	for _, g := range f.group {
		r.Defer(g.Resource())
	}
	for _, p := range [...]gfx.PipelineID{f.step, f.inject, f.clear, f.apply} {
		r.Defer(p.Resource())
	}
	for _, b := range f.buffer {
		r.Defer(b.Resource())
	}
	r.Defer(f.params.Resource())
	r.Defer(f.layout.Resource())
}

func (f *rippleField) validate(frame OceanFrame) error {
	if f == nil {
		if len(frame.Impacts) != 0 {
			return fmt.Errorf("render: impacts require Ocean.EnableRipples")
		}
		return nil
	}
	if len(frame.Impacts) > 64 || !(math.Abs(frame.Origin[0]) < 1e15 && math.Abs(frame.Origin[1]) < 1e15) {
		return fmt.Errorf("render: invalid water impacts or origin")
	}
	spacing := f.cfg.Width / float32(f.cfg.Grid)
	for i, v := range frame.Impacts {
		if !finite(v.Position[0], v.Position[1], v.Height, v.Radius) || v.Radius < spacing || v.Radius > f.cfg.Width || mgl32.Abs(v.Height) > .2 {
			return fmt.Errorf("render: invalid water impact %d", i)
		}
	}
	return nil
}

func (f *rippleField) advance(r *Renderer, frame OceanFrame) error {
	tick := int64(math.Floor(frame.Seconds*60 + 1e-6))
	steps := tick - f.clock
	reset := !f.active || steps < 0 || steps > 8 || tick-f.lastImpact > 900
	cfg := f.cfg
	x := float32(cfg.Center[0]-frame.Origin[0]) - cfg.Width/2
	z := float32(cfg.Center[1]-frame.Origin[1]) - cfg.Width/2
	inv := float32(cfg.Grid) / cfg.Width
	courant := cfg.Speed * inv / 60
	u := gpuRippleParams{Dimensions: [4]uint32{f.size}, Origin: mgl32.Vec4{x - frame.Center[0], z - frame.Center[2], inv, courant * courant}}
	for _, hit := range frame.Impacts {
		dx, dz := hit.Position[0]-x, hit.Position[1]-z
		if hit.Height == 0 || min(dx, dz) < -hit.Radius || max(dx, dz) > cfg.Width+hit.Radius {
			continue
		}
		radius := hit.Radius * inv
		u.Impacts[u.Dimensions[1]] = mgl32.Vec4{dx * inv, dz * inv, 1 / (radius * radius), hit.Height}
		u.Dimensions[1]++
	}
	if reset && u.Dimensions[1] == 0 {
		f.active = false
		return nil
	}
	u.Encode(f.bytes[:])
	if err := r.dev.WriteBuffer(f.params, 0, f.bytes[:]); err != nil {
		return err
	}
	cmd := &f.cmd
	cmd.Reset()
	index := f.index
	dispatch := func(pipe gfx.PipelineID, x, y uint32) {
		cmd.BeginCompute()
		cmd.SetPipeline(pipe)
		cmd.SetBindGroup(groupRippleCompute, f.group[index])
		cmd.Dispatch(x, y, 1)
		cmd.EndPass()
	}
	side := (f.size + 7) / 8
	if reset {
		dispatch(f.clear, side, side)
		index = 1 - index
	} else {
		for range steps {
			dispatch(f.step, side, side)
			index = 1 - index
		}
	}
	if u.Dimensions[1] > 0 {
		dispatch(f.inject, side, side)
		index = 1 - index
	}
	dispatch(f.apply, (f.vertices+63)/64, 1)
	idx, err := r.dev.Submit(cmd)
	if err != nil {
		return err
	}
	r.last = idx
	f.clock, f.index, f.active = tick, index, true
	if u.Dimensions[1] > 0 {
		f.lastImpact = tick
	}
	return nil
}
