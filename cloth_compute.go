package render

import (
	"fmt"
	"math/bits"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// clothPipelines serve all sheets. They are built with the first one.
type clothPipelines struct {
	layout                                                                gfx.BindGroupLayoutID
	air, predict, solve, finish, empty, sort, part, apart, showPipe, bend gfx.PipelineID
}

func (c *clothPipelines) free(r *Renderer) {
	for _, p := range [...]gfx.PipelineID{c.air, c.predict, c.solve, c.finish, c.empty, c.sort, c.part, c.apart, c.showPipe, c.bend} {
		r.Defer(p.Resource())
	}
	r.Defer(c.layout.Resource())
	*c = clothPipelines{}
}

func (c *clothPipelines) init(r *Renderer) error {
	if c.showPipe != 0 {
		return nil
	}
	desc := layoutClothCompute()
	var err error
	if c.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	err = r.computePipelines("cloth_compute.wgsl", "cloth", []gfx.BindGroupLayoutID{c.layout}, map[string]*gfx.PipelineID{
		"cs_cloth_air": &c.air, "cs_cloth_predict": &c.predict, "cs_cloth_solve": &c.solve, "cs_cloth_finish": &c.finish,
		"cs_cloth_empty": &c.empty, "cs_cloth_sort": &c.sort, "cs_cloth_part": &c.part, "cs_cloth_apart": &c.apart, "cs_cloth_shape": &c.showPipe, "cs_cloth_bend": &c.bend,
	})
	if err != nil {
		c.free(r)
	}
	return err
}

type clothCompute struct {
	params, steps, state, topology, cells gfx.BufferID
	// A group for each solver step of a frame, then one for each run of
	// constraints.
	groups []gfx.BindGroupID
	stride uint64
	data   []byte
	cmd    gfx.CommandList
}

func (c *Cloth) initCompute(mesh gfx.BufferID) error {
	r, t := c.r, c.topology
	l := &r.limits
	words, offsets := t.words(c.step())
	particles := uint64(len(t.particles))
	cells := uint64(1)
	if c.desc.SelfCollision {
		cells = 1 << bits.Len64(2*particles-1)
	}
	limit := uint64(l.MaxComputeWorkgroupsPerDimension) * 64
	if l.MaxStorageBuffersPerShaderStage < 4 || uint64(l.MaxUniformBufferBindingSize) < gpuClothParamsSize || r.checkWorkgroup("cloth", 64, 1) != nil ||
		max(particles*96, uint64(len(words))*4, uint64(len(t.vertices))*meshVertexStride, cells*28) > r.cullLimit() ||
		max(cells, uint64(len(t.vertices)), uint64(len(t.constraints))) > limit {
		return fmt.Errorf("render: a cloth of %d points on this device: %w", particles, gfx.ErrUnsupported)
	}
	if err := r.cloths.init(r); err != nil {
		return err
	}
	g := &clothCompute{stride: max(256, uint64(l.MinUniformBufferOffsetAlignment))}
	c.compute = g
	c.params.Offsets, c.params.Counts[3] = offsets, uint32(cells)
	colors := slices.Concat(t.colors, t.bendColors)
	slots := clothBacklog + len(colors)
	for _, b := range []struct {
		id    *gfx.BufferID
		label string
		size  uint64
		usage gfx.BufferUsage
	}{
		{&g.params, "cloth.params", gpuClothParamsSize, gfx.BufferUniform | gfx.BufferCopyDst},
		{&g.steps, "cloth.steps", uint64(slots) * g.stride, gfx.BufferUniform | gfx.BufferCopyDst},
		{&g.state, "cloth.state", particles * 96, gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc},
		{&g.topology, "cloth.topology", uint64(len(words)) * 4, gfx.BufferStorage | gfx.BufferCopyDst},
		{&g.cells, "cloth.cells", cells * 28, gfx.BufferStorage},
	} {
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: b.label, Size: b.size, Usage: b.usage, Tag: gfx.MemMesh})
		if err != nil {
			return err
		}
		*b.id = id
	}
	if err := r.dev.WriteBuffer(g.topology, 0, uint32Bytes(words)); err != nil {
		return err
	}
	runs := make([]byte, uint64(len(colors))*g.stride)
	for i, run := range colors {
		s := gpuClothStep{First: run.First, Count: run.Count}
		s.Encode(runs[uint64(i)*g.stride:])
	}
	if err := r.dev.WriteBuffer(g.steps, clothBacklog*g.stride, runs); err != nil {
		return err
	}
	for i := range slots {
		b := clothComputeBindings{Cloth: g.params, ClothStep: g.steps, ClothState: g.state, ClothTopology: g.topology, ClothMesh: mesh, ClothCells: g.cells}
		entries := b.entries()
		entries[1].Offset, entries[1].Size = uint64(i)*g.stride, gpuClothStepSize
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "cloth", Layout: r.cloths.layout, Entries: entries})
		if err != nil {
			return err
		}
		g.groups = append(g.groups, id)
	}
	g.data = make([]byte, max(gpuClothParamsSize, clothBacklog*g.stride))
	return nil
}

func (c *Cloth) freeCompute() {
	g := c.compute
	if g == nil {
		return
	}
	for _, id := range g.groups {
		c.r.Defer(id.Resource())
	}
	for _, b := range [...]gfx.BufferID{g.params, g.steps, g.state, g.topology, g.cells} {
		c.r.Defer(b.Resource())
	}
	c.compute = nil
}

func (c *Cloth) dispatch(fresh bool) error {
	r, g, t := c.r, c.compute, c.topology
	particles := len(t.particles)
	if fresh {
		data := make([]byte, particles*96)
		for i, p := range t.particles {
			x := c.start.Mul4x1(p.rest.Vec4(1)).Vec3().Vec4(p.inverseMass)
			for _, run := range [...]int{0, 1, 4} {
				putFloats(data[16*(run*particles+i):], x[:])
			}
		}
		if err := r.dev.WriteBuffer(g.state, 0, data); err != nil {
			return err
		}
	}
	c.params.Encode(g.data)
	if err := r.dev.WriteBuffer(g.params, 0, g.data[:gpuClothParamsSize]); err != nil {
		return err
	}
	if n := uint64(len(c.steps)); n > 0 {
		for i := range c.steps {
			c.steps[i].Encode(g.data[uint64(i)*g.stride:])
		}
		if err := r.dev.WriteBuffer(g.steps, 0, g.data[:n*g.stride]); err != nil {
			return err
		}
	}
	cmd := &g.cmd
	cmd.Reset()
	// One pass holds them all: the device layer puts a barrier between two
	// dispatches that share a buffer.
	cmd.BeginCompute()
	var bound gfx.PipelineID
	run := func(p gfx.PipelineID, slot, items int) {
		if p != bound {
			cmd.SetPipeline(p)
			bound = p
		}
		cmd.SetBindGroup(groupClothCompute, g.groups[slot])
		cmd.Dispatch(uint32(items+63)/64, 1, 1)
	}
	for i := range c.steps {
		if i%c.desc.Steps == 0 {
			run(r.cloths.air, i, particles)
		}
		run(r.cloths.predict, i, particles)
		for k, color := range t.colors {
			run(r.cloths.solve, clothBacklog+k, int(color.Count))
		}
		for k, color := range t.bendColors {
			run(r.cloths.bend, clothBacklog+len(t.colors)+k, int(color.Count))
		}
		if c.desc.SelfCollision {
			run(r.cloths.empty, i, int(c.params.Counts[3]))
			run(r.cloths.sort, i, particles)
			run(r.cloths.part, i, particles)
			run(r.cloths.apart, i, particles)
		}
		run(r.cloths.finish, i, particles)
	}
	run(r.cloths.showPipe, 0, len(t.vertices))
	cmd.EndPass()
	index, err := r.dev.Submit(cmd)
	if err == nil {
		r.last = index
	}
	return err
}
