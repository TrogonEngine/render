package dynamicgi

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
)

//go:embed probes.wgsl
var probeShader string

// ComputeFiltered averages one ray set per sweep. Each set fills the gaps
// left by those before it.
const (
	DefaultSweeps = 32
	MaxSweeps     = 32
)

// Byte strides of Node and Triangle in probes.wgsl.
const (
	nodeStride     = 48
	triangleStride = 80
)

type compute struct {
	queue                probeQueue
	builder              *treeBuilder
	skin                 skinPass
	dev                  gfx.Device
	layout               gfx.BindGroupLayoutID
	pipe                 gfx.PipelineID
	group                gfx.BindGroupID
	input                [6]gfx.BufferID
	sizes                [6]uint64
	out                  gfx.BufferID
	outSize              uint64
	filtered             bool
	sweeps               int
	submitted            gfx.SubmissionIndex
	dirty                bool  // Entire tree, including all triangles.
	nodes, tris          []int // Refit indices pending a successful submit.
	dirsDirty, baseDirty bool
	texturesDirty        bool
	scratch              []byte
}

func newCompute(dev gfx.Device) (*compute, error) {
	lim := dev.Caps().Limits
	// One 64-lane workgroup per probe. Round the six distances and
	// 50 planes to 16-byte alignment before the partial SH sums.
	const shared = 32 + 50*16 + 64*48
	if lim.MaxStorageBuffersPerShaderStage < 7 || lim.MaxComputeWorkgroupStorageSize < shared ||
		lim.MaxComputeInvocationsPerWorkgroup < 64 || lim.MaxComputeWorkgroupSizeX < 64 ||
		min(lim.MaxComputeWorkgroupSizeY, lim.MaxComputeWorkgroupSizeZ, lim.MaxComputeWorkgroupsPerDimension) == 0 {
		return nil, fmt.Errorf("%w: dynamicgi probe compute limits", gfx.ErrUnsupported)
	}
	c := &compute{dev: dev, dirty: true}
	shader, err := dev.CreateShader(&gfx.ShaderDesc{Label: "dynamicgi.paths", WGSL: geometryShader + photometry.WGSL + probeShader})
	if err != nil {
		return nil, err
	}
	defer dev.Release(shader.Resource())
	entries := make([]gfx.BindingLayout, 7)
	for i := range entries {
		entries[i] = gfx.BindingLayout{Binding: uint32(i), Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer}
	}
	entries[6].Type = gfx.BindingStorageBuffer
	c.layout, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "dynamicgi.inputs", Entries: entries})
	if err != nil {
		return nil, err
	}
	c.pipe, err = dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "dynamicgi.probes", Shader: shader, Entry: "main", BindGroupLayouts: []gfx.BindGroupLayoutID{c.layout}})
	if err != nil {
		return nil, errors.Join(err, c.close())
	}
	// Probe shading uses 64 lanes. Devices without 128-lane workgroups
	// can still trace the tree built by the CPU.
	if lim.MaxComputeInvocationsPerWorkgroup >= 128 && lim.MaxComputeWorkgroupSizeX >= 128 && lim.MaxComputeWorkgroupStorageSize >= 5120 {
		c.builder = &treeBuilder{}
		if err := c.builder.init(dev); err != nil {
			return nil, errors.Join(err, c.close())
		}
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
	if c.builder != nil {
		err = errors.Join(c.skin.close(c.dev), c.builder.close(c.dev))
	}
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
	size := uint64(s.world.sky.size())
	sizes := [6]uint64{
		144 + 64*uint64(max(1, len(s.world.lamps))),
		nodeStride * uint64(max(1, c.nodeCount(&s.world))),
		triangleStride * uint64(max(1, len(s.world.tris))),
		16 * uint64(len(s.grid.dirs)),
		48 * uint64(len(s.grid.base)),
		4*uint64(max(1, len(s.world.textures))) + 6*8*size*size,
	}
	// An empty scene and a single triangle share minimum buffer sizes,
	// but only the latter needs build passes and sort storage.
	replan := c.builder != nil && (c.builder.count != len(s.world.tris) || sizes[1] != c.sizes[1] || sizes[2] != c.sizes[2])
	outSize := sizes[4]
	if c.filtered {
		outSize *= 2
		// Pack four exact float indices in each vector after the ray directions.
		c.queue.init(len(s.grid.base))
		sizes[3] += 16 * uint64((len(s.grid.base)+3)/4)
	}
	if sizes == c.sizes && outSize == c.outSize && out == c.out && c.group != 0 && !replan {
		return nil
	}
	lim := c.dev.Caps().Limits
	bindingSizes := sizes
	bindingSizes[4] = outSize // Output is at least as large as the baseline.
	for _, size := range bindingSizes {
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
	if replan {
		if err := c.skin.releaseBuffers(c.dev); err != nil {
			return err
		}
		if err := c.builder.freeBuffers(c.dev); err != nil {
			return err
		}
		c.dirty = true
	}
	var entries [7]gfx.BindGroupEntry
	for i, size := range sizes {
		if c.input[i] == 0 || size != c.sizes[i] {
			b, err := c.dev.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.input", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
			if err != nil {
				return err
			}
			old := c.input[i]
			c.input[i], c.sizes[i] = b, size
			switch i {
			case 1, 2:
				c.dirty = true
			case 3:
				c.dirsDirty = true
			case 4:
				c.baseDirty = true
			case 5:
				c.texturesDirty = true
			}
			if old != 0 {
				if err := c.dev.Release(old.Resource()); err != nil {
					return err
				}
			}
		}
		entries[i] = gfx.BindGroupEntry{Binding: uint32(i), Buffer: c.input[i]}
	}
	if b := c.builder; b != nil {
		if err := b.configure(c.dev, len(s.world.tris), c.input[1], c.input[2]); err != nil {
			return err
		}
	}
	entries[6] = gfx.BindGroupEntry{Binding: 6, Buffer: out, Size: outSize}
	group, err := c.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "dynamicgi.scene", Layout: c.layout, Entries: entries[:]})
	if err != nil {
		return err
	}
	c.group, c.out, c.outSize = group, out, outSize
	return nil
}

func (c *compute) word(x uint32) { c.scratch = binary.LittleEndian.AppendUint32(c.scratch, x) }
func (c *compute) row(v mgl32.Vec3, w uint32) {
	for _, f := range v {
		c.word(math.Float32bits(f))
	}
	c.word(w)
}

// The scene reuses its sorted indices on the next prepare. Keep a copy
// until submission succeeds, merging any earlier unsubmitted refit.
func (c *compute) refit(nodes, tris []int) {
	if c.dirty {
		return
	}
	merge := func(pending, changed []int) []int {
		ordered := len(pending) == 0 || len(changed) == 0 || pending[len(pending)-1] < changed[0]
		pending = append(pending, changed...)
		if !ordered {
			slices.Sort(pending)
			pending = slices.Compact(pending)
		}
		return pending
	}
	c.nodes = merge(c.nodes, nodes)
	c.tris = merge(c.tris, tris)
}

func (c *compute) write(i int, offset uint64) error {
	b := c.scratch
	c.scratch = c.scratch[:0]
	if len(b) == 0 {
		return nil
	}
	return c.dev.WriteBuffer(c.input[i], offset, b)
}

const maxWrites = 64

// Batch adjacent records. Bound the number of queue calls for fragmented
// edits by falling back to one contiguous write over the remaining span.
func (c *compute) records(binding int, stride uint64, count int, changed []int, pack func(first, end int)) error {
	if c.dirty {
		pack(0, count)
		return c.write(binding, 0)
	}
	for writes := 1; len(changed) > 0; writes++ {
		first := changed[0]
		n := 1
		if writes == maxWrites {
			n = len(changed)
		} else {
			for n < len(changed) && changed[n] == first+n {
				n++
			}
		}
		pack(first, changed[n-1]+1)
		if err := c.write(binding, uint64(first)*stride); err != nil {
			return err
		}
		changed = changed[n:]
	}
	return nil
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
	c.row(w.sun.Color, uint32(c.nodeCount(w)))
	c.row(w.sky.Zenith, 0)
	c.row(w.sky.Horizon, 0)
	c.row(w.sky.Ground, 0)
	c.word(math.Float32bits(w.sky.gain))
	c.word(w.sky.size())
	c.word(uint32(c.sweeps*len(g.base) - g.pending))
	c.word(uint32(c.sweeps))
	for _, l := range w.lamps {
		c.row(l.Position, math.Float32bits(l.range2))
		c.row(l.Color, math.Float32bits(l.Intensity))
		c.row(l.dir, math.Float32bits(l.outerCos))
		c.row(mgl32.Vec3{l.invSpan, l.spread, l.sides}, photometry.Pack(&l.Light))
	}
	if len(w.lamps) == 0 {
		c.scratch = append(c.scratch, make([]byte, 64)...)
	}
	if err := c.write(0, 0); err != nil {
		return err
	}
	if err := c.records(1, nodeStride, len(w.nodes), c.nodes, func(first, end int) {
		for _, n := range w.nodes[first:end] {
			c.row(n.lo, uint32(n.escape))
			c.row(n.hi, uint32(n.count))
			for j := range 4 {
				c.word(uint32(n.first + j))
			}
		}
	}); err != nil {
		return err
	}
	if err := c.records(2, triangleStride, len(w.tris), c.tris, func(first, end int) {
		for _, t := range w.tris[first:end] {
			c.row(t.a, uint32(t.source))
			c.row(t.e1, t.material)
			c.row(t.e2, t.uv)
			c.row(t.albedo, math.Float32bits(t.opacity))
			c.row(t.emission, math.Float32bits(t.cutoff))
		}
	}); err != nil {
		return err
	}
	if c.dirsDirty {
		for _, d := range g.dirs {
			c.row(d, 0)
		}
		if err := c.write(3, 0); err != nil {
			return err
		}
	}
	if c.filtered && (c.dirsDirty || c.queue.dirty) {
		for _, k := range c.queue.order {
			c.word(math.Float32bits(float32(k)))
		}
		if err := c.write(3, uint64(len(g.dirs))*16); err != nil {
			return err
		}
	}
	if c.baseDirty {
		for _, probe := range g.base {
			for channel := range 3 {
				for k := range 4 {
					c.word(math.Float32bits(probe[k][channel]))
				}
			}
		}
		if err := c.write(4, 0); err != nil {
			return err
		}
	}
	if c.texturesDirty {
		c.scratch = slices.Grow(c.scratch, 4*len(w.textures))
		if len(w.textures) == 0 {
			c.word(0)
		}
		for _, x := range w.textures {
			c.word(x)
		}
		if w.sky.cube != nil {
			for _, face := range w.sky.cube.Specular[0] {
				c.scratch = append(c.scratch, face...)
			}
		}
		return c.write(5, 0)
	}
	return nil
}

// Compute enqueues budgeted updates directly into an initialized irradiance
// buffer (48 bytes per probe, three float4s in RGB order). Call on the render
// thread before drawing, setting reset after overwriting the target. The
// returned fence is zero on unchanged frames. Keep out alive until it passes.
func (s *Scene) Compute(dev gfx.Device, out gfx.BufferID, p *gfx.FramePacket, src Sources, budget int, reset bool) (int, gfx.SubmissionIndex, error) {
	return s.computeProbes(dev, out, p, src, budget, reset, false)
}

// ComputeFiltered spreads samples over Sources.Sweeps visits (default 32),
// averages the samples belonging to the current scene only
// and records six axis distances and up to four angled blocker planes.
// The buffer contains 48 bytes of SH per probe followed by 48 bytes of
// history per probe. Zero the history when initializing or resetting out.
// The remaining work counts all sweeps.
func (s *Scene) ComputeFiltered(dev gfx.Device, out gfx.BufferID, p *gfx.FramePacket, src Sources, budget int, reset bool) (int, gfx.SubmissionIndex, error) {
	return s.computeProbes(dev, out, p, src, budget, reset, true)
}

func (s *Scene) computeProbes(dev gfx.Device, out gfx.BufferID, p *gfx.FramePacket, src Sources, budget int, reset, filtered bool) (int, gfx.SubmissionIndex, error) {
	g := s.grid
	if dev == nil || out == 0 || p == nil || budget < 1 {
		return g.pending, 0, fmt.Errorf("dynamicgi: expected device, output buffer, packet and positive probe budget")
	}
	sweeps := 1
	if filtered {
		sweeps = src.Sweeps
		if sweeps == 0 {
			sweeps = DefaultSweeps
		}
		if sweeps < 1 || sweeps > MaxSweeps {
			return g.pending, 0, fmt.Errorf("dynamicgi: expected 1 to %d sweeps", MaxSweeps)
		}
	}
	if s.gpu == nil {
		c, err := newCompute(dev)
		if err != nil {
			return g.pending, 0, err
		}
		s.gpu = c
		if c.builder != nil {
			s.discardGeometry()
		}
	} else if s.gpu.dev != dev {
		return g.pending, 0, fmt.Errorf("dynamicgi: close scene before changing device")
	}
	c := s.gpu
	if reset || c.out != out || c.filtered != filtered || c.sweeps != sweeps {
		c.filtered, c.sweeps = filtered, sweeps
		s.restartProbes()
	}
	if err := s.prepare(p, src, budget); err != nil {
		return g.pending, 0, err
	}
	if s.packetPose {
		src.Skin = &Skinning{}
	}
	if len(s.skinRecords) > 0 && c.skin.changed(src.Skin) {
		s.restartProbes()
	}
	if g.pending == 0 {
		return 0, 0, nil
	}
	if err := c.configure(s, out); err != nil {
		return g.pending, 0, err
	}
	n := min(g.pending, budget, len(g.base))
	// The shader uses a row pitch of 256. A shorter row must stand alone.
	if groups := dev.Caps().Limits.MaxComputeWorkgroupsPerDimension; groups < 256 {
		n = min(n, int(groups))
	}
	if err := c.upload(s, n); err != nil {
		return g.pending, 0, err
	}
	var cmd gfx.CommandList
	sorted := false
	if c.builder != nil {
		if err := c.skin.encode(&cmd, c, src.Skin, s); err != nil {
			return g.pending, 0, err
		}
		var err error
		sorted, err = c.builder.encode(&cmd, c)
		if err != nil {
			return g.pending, 0, err
		}
	}
	cmd.BeginCompute()
	cmd.SetPipeline(c.pipe)
	cmd.SetBindGroup(0, c.group)
	cmd.Dispatch(uint32(min(n, 256)), uint32((n+255)/256), 1)
	cmd.EndPass()
	submit := src.Submit
	if submit == nil {
		submit = dev.Submit
	}
	idx, err := submit(&cmd)
	if err != nil {
		return g.pending, 0, err
	}
	c.submitted = idx
	c.queue.dirty = false
	if c.builder != nil {
		c.builder.submitted(sorted)
		if c.skin.moved {
			c.skin.revision, c.skin.palette, c.skin.size = src.Skin.Revision, src.Skin.Joints, uint64(len(s.skinRecords))
			c.skin.windDirty = false
			c.skin.jointsDirty, c.skin.streamDirty, c.skin.weightsDirty = false, false, false
			c.skin.modelCount, c.skin.modelsDirty, c.skin.moved = s.skinModels, false, false
		}
	}
	c.dirty, c.dirsDirty, c.baseDirty, c.texturesDirty = false, false, false, false
	c.nodes, c.tris = c.nodes[:0], c.tris[:0]
	g.next = (g.next + n) % len(g.base)
	g.pending -= n
	return g.pending, idx, nil
}
