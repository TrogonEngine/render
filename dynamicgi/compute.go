package dynamicgi

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

//go:embed probes.wgsl
var probeShader string

type compute struct {
	dev       gfx.Device
	layout    gfx.BindGroupLayoutID
	pipe      gfx.PipelineID
	group     gfx.BindGroupID
	input     [5]gfx.BufferID
	sizes     [5]uint64
	out       gfx.BufferID
	submitted gfx.SubmissionIndex
	dirty     bool
	scratch   []byte
}

func newCompute(dev gfx.Device) (*compute, error) {
	c := &compute{dev: dev, dirty: true}
	shader, err := dev.CreateShader(&gfx.ShaderDesc{Label: "dynamicgi.paths", WGSL: probeShader})
	if err != nil {
		return nil, err
	}
	defer dev.Release(shader.Resource())
	entries := make([]gfx.BindingLayout, 6)
	for i := range entries {
		entries[i] = gfx.BindingLayout{Binding: uint32(i), Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer}
	}
	entries[5].Type = gfx.BindingStorageBuffer
	c.layout, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "dynamicgi.inputs", Entries: entries})
	if err != nil {
		return nil, err
	}
	c.pipe, err = dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "dynamicgi.probes", Shader: shader, Entry: "main", BindGroupLayouts: []gfx.BindGroupLayoutID{c.layout}})
	if err != nil {
		return nil, errors.Join(err, c.close())
	}
	return c, nil
}

func (c *compute) wait() error {
	if c.submitted == 0 {
		return nil
	}
	if err := c.dev.Wait(c.submitted); err != nil {
		return err
	}
	c.submitted = 0
	return nil
}

func (c *compute) close() error {
	if err := c.wait(); err != nil {
		return err
	}
	var err error
	for _, r := range []gfx.Resource{c.group.Resource(), c.pipe.Resource(), c.layout.Resource()} {
		if r.ID != 0 {
			err = errors.Join(err, c.dev.Release(r))
		}
	}
	for _, b := range c.input {
		if b != 0 {
			err = errors.Join(err, c.dev.Release(b.Resource()))
		}
	}
	return err
}

func (c *compute) configure(s *Scene, out gfx.BufferID) error {
	sizes := [5]uint64{80 + 64*uint64(max(1, len(s.world.lamps))), 48 * uint64(max(1, len(s.world.nodes))), 80 * uint64(max(1, len(s.world.tris))), 16 * uint64(len(s.grid.dirs)), 48 * uint64(len(s.grid.base))}
	if sizes == c.sizes && out == c.out && c.group != 0 {
		return nil
	}
	lim := c.dev.Caps().Limits
	for _, size := range sizes {
		if size > min(lim.MaxStorageBufferBindingSize, lim.MaxBufferSize) {
			return fmt.Errorf("%w: dynamicgi storage needs %d bytes", gfx.ErrUnsupported, size)
		}
	}
	if err := c.wait(); err != nil {
		return err
	}
	if c.group != 0 {
		if err := c.dev.Release(c.group.Resource()); err != nil {
			return err
		}
		c.group = 0
	}
	c.dirty = true
	var entries [6]gfx.BindGroupEntry
	for i, size := range sizes {
		if c.input[i] == 0 || size != c.sizes[i] {
			b, err := c.dev.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.input", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
			if err != nil {
				return err
			}
			old := c.input[i]
			c.input[i], c.sizes[i] = b, size
			if old != 0 {
				if err := c.dev.Release(old.Resource()); err != nil {
					return err
				}
			}
		}
		entries[i] = gfx.BindGroupEntry{Binding: uint32(i), Buffer: c.input[i]}
	}
	entries[5] = gfx.BindGroupEntry{Binding: 5, Buffer: out, Size: sizes[4]}
	group, err := c.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "dynamicgi.scene", Layout: c.layout, Entries: entries[:]})
	if err != nil {
		return err
	}
	c.group, c.out = group, out
	return nil
}

func (c *compute) word(x uint32) { c.scratch = binary.LittleEndian.AppendUint32(c.scratch, x) }
func (c *compute) row(v mgl32.Vec3, w uint32) {
	for _, f := range v {
		c.word(math.Float32bits(f))
	}
	c.word(w)
}

func (c *compute) write(i int) error {
	b := c.scratch
	c.scratch = c.scratch[:0]
	if len(b) == 0 {
		return nil
	}
	return c.dev.WriteBuffer(c.input[i], 0, b)
}

func (c *compute) upload(s *Scene, budget int) error {
	c.scratch = c.scratch[:0]
	w, g := &s.world, s.grid
	c.row(g.current.Min, uint32(g.next))
	c.row(g.current.Max, uint32(budget))
	for _, n := range g.current.Res {
		c.word(uint32(n))
	}
	c.word(uint32(len(g.dirs)))
	c.row(w.sun.Direction.Mul(-1), uint32(s.bounces))
	c.row(w.sun.Color, uint32(len(w.nodes)))
	for _, l := range w.lamps {
		c.row(l.Position, math.Float32bits(l.range2))
		c.row(l.Color, math.Float32bits(l.Intensity))
		c.row(l.dir, math.Float32bits(l.outerCos))
		c.row(mgl32.Vec3{l.invSpan}, 0)
	}
	if len(w.lamps) == 0 {
		c.scratch = append(c.scratch, make([]byte, 64)...)
	}
	if err := c.write(0); err != nil {
		return err
	}
	if !c.dirty {
		return nil
	}
	for _, n := range w.nodes {
		c.row(n.lo, uint32(n.escape))
		c.row(n.hi, uint32(n.first))
		c.word(uint32(n.count))
		c.word(0)
		c.word(0)
		c.word(0)
	}
	if err := c.write(1); err != nil {
		return err
	}
	for _, t := range w.tris {
		c.row(t.a, 0)
		c.row(t.e1, 0)
		c.row(t.e2, 0)
		c.row(t.albedo, 0)
		c.row(t.emission, 0)
	}
	if err := c.write(2); err != nil {
		return err
	}
	for _, d := range g.dirs {
		c.row(d, 0)
	}
	if err := c.write(3); err != nil {
		return err
	}
	for _, probe := range g.base {
		for channel := range 3 {
			for k := range 4 {
				c.word(math.Float32bits(probe[k][channel]))
			}
		}
	}
	return c.write(4)
}

// Compute enqueues budgeted updates directly into an initialized irradiance
// buffer (48 bytes per probe, three float4s in RGB order). Call on the render
// thread before drawing, setting reset after overwriting the target. The
// returned fence is zero on unchanged frames. Keep out alive until it passes.
func (s *Scene) Compute(dev gfx.Device, out gfx.BufferID, p *gfx.FramePacket, src Sources, budget int, reset bool) (int, gfx.SubmissionIndex, error) {
	g := s.grid
	if dev == nil || out == 0 {
		return g.pending, 0, fmt.Errorf("dynamicgi: expected device and output buffer")
	}
	if reset {
		g.pending = len(g.base)
	}
	if err := s.prepare(p, src, budget); err != nil {
		return g.pending, 0, err
	}
	if s.gpu == nil {
		c, err := newCompute(dev)
		if err != nil {
			return g.pending, 0, err
		}
		s.gpu = c
	} else if s.gpu.dev != dev {
		return g.pending, 0, fmt.Errorf("dynamicgi: close scene before changing device")
	}
	c := s.gpu
	if c.out != out {
		g.pending = len(g.base)
	}
	if g.pending == 0 {
		return 0, 0, nil
	}
	if err := c.configure(s, out); err != nil {
		return g.pending, 0, err
	}
	n := min(g.pending, budget)
	if err := c.upload(s, n); err != nil {
		return g.pending, 0, err
	}
	var cmd gfx.CommandList
	cmd.BeginCompute()
	cmd.SetPipeline(c.pipe)
	cmd.SetBindGroup(0, c.group)
	cmd.Dispatch(uint32(min(n, 256)), uint32((n+255)/256), 1)
	cmd.EndPass()
	idx, err := dev.Submit(&cmd)
	if err != nil {
		return g.pending, 0, err
	}
	c.submitted = idx
	c.dirty = false
	g.next = (g.next + n) % len(g.base)
	g.pending -= n
	return g.pending, idx, nil
}
