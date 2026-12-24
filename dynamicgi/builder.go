package dynamicgi

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"

	"github.com/trogonengine/core/contracts/gfx"
)

//go:embed geometry.wgsl
var geometryShader string

//go:embed build.wgsl
var buildShader string

const (
	tileBounds = iota
	sceneBounds
	sortTiles
	mergeRuns
	buildLevel
	refitBranches
	pipelineCount
)

type buildPass struct {
	stage         int
	width, source uint32
	x, y          uint32
	group         gfx.BindGroupID
}

// A tree is kept on the device between probe sweeps. The final sorted run
// remains resident so a refit needs only the bottom-up bounds passes.
type treeBuilder struct {
	layout      gfx.BindGroupLayoutID
	pipes       [pipelineCount]gfx.PipelineID
	keys, steps gfx.BufferID
	passes      []buildPass
	count       int
	moved       bool
	refits      int
	commands    []gfx.Command
}

func (b *treeBuilder) init(dev gfx.Device) error {
	shader, err := dev.CreateShader(&gfx.ShaderDesc{Label: "dynamicgi.build", WGSL: geometryShader + buildShader})
	if err != nil {
		return err
	}
	defer dev.Release(shader.Resource())
	b.layout, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "dynamicgi.build", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageCompute, Type: gfx.BindingUniformBuffer, MinBindingSize: 16},
		{Binding: 1, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer},
		{Binding: 2, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
		{Binding: 3, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer},
	}})
	if err != nil {
		return err
	}
	for i, name := range [pipelineCount]string{"tileBounds", "sceneBounds", "sortTiles", "mergeRuns", "buildLevel", "refitBranches"} {
		b.pipes[i], err = dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "dynamicgi." + name, Shader: shader, Entry: name, BindGroupLayouts: []gfx.BindGroupLayoutID{b.layout}})
		if err != nil {
			return err
		}
	}
	return nil
}

func (b *treeBuilder) freeBuffers(dev gfx.Device) error {
	var err error
	for _, p := range b.passes {
		if p.group != 0 {
			err = errors.Join(err, dev.Release(p.group.Resource()))
		}
	}
	for _, buf := range []gfx.BufferID{b.keys, b.steps} {
		if buf != 0 {
			err = errors.Join(err, dev.Release(buf.Resource()))
		}
	}
	b.count, b.steps, b.keys, b.passes, b.commands = 0, 0, 0, nil, nil
	return err
}

func (b *treeBuilder) close(dev gfx.Device) error {
	err := b.freeBuffers(dev)
	for _, pipe := range b.pipes {
		if pipe != 0 {
			err = errors.Join(err, dev.Release(pipe.Resource()))
		}
	}
	if b.layout != 0 {
		err = errors.Join(err, dev.Release(b.layout.Resource()))
	}
	return err
}

func leafCount(n int) int {
	if n == 0 {
		return 0
	}
	return 1 << bits.Len(uint((n-1)/4))
}

func (c *compute) nodeCount(w *world) int {
	if c.builder == nil {
		return len(w.nodes)
	}
	return max(0, 2*leafCount(len(w.tris))-1)
}

// No storage barriers are required within a pass. Dependent levels are
// dispatched as distinct passes in a single submission, with one aligned
// uniform range each so all steps can be recorded before submitting.
func planTree(n, limit uint32) ([]buildPass, error) {
	if n == 0 {
		return nil, nil
	}
	leaves := uint32(leafCount(int(n)))
	var passes []buildPass
	add := func(stage int, items, width, source uint32) {
		groups := (items + 127) / 128
		x := min(groups, limit)
		passes = append(passes, buildPass{stage: stage, width: width, source: source, x: x, y: (groups + x - 1) / x})
	}
	if limit == 0 || uint64((n+127)/128) > uint64(limit)*uint64(limit) {
		return nil, fmt.Errorf("%w: dynamicgi tree exceeds workgroup limit", gfx.ErrUnsupported)
	}
	add(tileBounds, n, 0, 0)
	add(sceneBounds, 1, 0, 0)
	add(sortTiles, n, 0, 0)
	source := uint32(0)
	for run := uint32(128); run < n; run *= 2 {
		add(mergeRuns, n, run, source)
		source = n - source
	}
	for level := leaves; level > 0; level /= 2 {
		add(buildLevel, level, level, source)
	}
	return passes, nil
}

func (b *treeBuilder) configure(dev gfx.Device, n int, nodes, tris gfx.BufferID) (err error) {
	if n == 0 || n == b.count {
		return nil
	}
	lim := dev.Caps().Limits
	passes, err := planTree(uint32(n), uint32(lim.MaxComputeWorkgroupsPerDimension))
	if err != nil {
		return err
	}
	stride := max(uint64(256), lim.MinUniformBufferOffsetAlignment)
	// The two merge runs share a tail for the centroid range during a
	// sort or the changed triangle list during a sparse refit.
	size := 16*uint64(n) + 8*(1+maxSparseTris)
	if size > min(lim.MaxBufferSize, lim.MaxStorageBufferBindingSize) || uint64(len(passes))*stride > lim.MaxBufferSize {
		return fmt.Errorf("%w: dynamicgi build storage", gfx.ErrUnsupported)
	}
	// Do not leave a partial plan active if allocation or upload fails.
	defer func() {
		if err != nil {
			err = errors.Join(err, b.freeBuffers(dev))
		}
	}()
	b.passes = passes
	// Reserve the five commands for each build pass plus probe update.
	// Command lists may reuse their backing storage after Submit returns.
	b.commands = make([]gfx.Command, 0, 5*(len(passes)+1))
	b.keys, err = dev.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.keys", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		return err
	}
	data := make([]byte, uint64(len(passes))*stride)
	b.steps, err = dev.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.steps", Size: uint64(len(data)), Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		return err
	}
	for i, p := range passes {
		offset := uint64(i) * stride
		for j, v := range [4]uint32{uint32(n), uint32(leafCount(n)), p.width, p.source} {
			binary.LittleEndian.PutUint32(data[offset+uint64(4*j):], v)
		}
		passes[i].group, err = dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "dynamicgi.build", Layout: b.layout, Entries: []gfx.BindGroupEntry{
			{Binding: 0, Buffer: b.steps, Offset: offset, Size: 16},
			{Binding: 1, Buffer: nodes},
			{Binding: 2, Buffer: tris},
			{Binding: 3, Buffer: b.keys},
		}})
		if err != nil {
			return err
		}
	}
	if err := dev.WriteBuffer(b.steps, 0, data); err != nil {
		return err
	}
	b.count = n
	return nil
}

// Refresh spatial ordering periodically during sustained animation. Lighting
// and material-only changes never require a build or count toward the limit.
const maxRefits = 32
const maxSparseTris = 64

func (b *treeBuilder) encode(cmd *gfx.CommandList, c *compute) (bool, error) {
	if cmd.Cmds == nil {
		cmd.Cmds = b.commands
	}
	sort := c.dirty || (b.moved && b.refits >= maxRefits)
	if !sort && b.moved && !c.skin.moved && len(c.tris) <= maxSparseTris {
		c.scratch = c.scratch[:0]
		// Sorted, unique edits of one mesh usually form one range.
		n := len(c.tris)
		c.word(uint32(n))
		if n > 0 && c.tris[n-1]-c.tris[0] == n-1 {
			c.word(uint32(c.tris[0]))
		} else {
			c.word(uint32(b.count)) // sentinel for an explicit list
			for _, id := range c.tris {
				c.word(uint32(id))
				c.word(0)
			}
		}
		if err := c.dev.WriteBuffer(b.keys, 16*uint64(b.count), c.scratch); err != nil {
			return false, err
		}
		// The final level carries the active sorted run and leaf count.
		cmd.BeginCompute()
		cmd.SetPipeline(b.pipes[refitBranches])
		cmd.SetBindGroup(0, b.passes[len(b.passes)-1].group)
		cmd.Dispatch(1, 1, 1)
		cmd.EndPass()
		return false, nil
	}
	if sort || b.moved {
		for _, p := range b.passes {
			if !sort && p.stage != buildLevel {
				continue
			}
			cmd.BeginCompute()
			cmd.SetPipeline(b.pipes[p.stage])
			cmd.SetBindGroup(0, p.group)
			cmd.Dispatch(p.x, p.y, 1)
			cmd.EndPass()
		}
	}
	return sort, nil
}

func (b *treeBuilder) submitted(sorted bool) {
	if sorted {
		b.refits = 0
	} else if b.moved {
		b.refits++
	}
	b.moved = false
}
