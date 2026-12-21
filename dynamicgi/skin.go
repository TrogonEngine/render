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

// Skinning supplies a resident replacement for packet joints to Compute and
// ComputeFiltered. Keep the storage buffer alive through submission, matching
// the packet layout. Change Revision whenever a referenced pose changes.
// Encode, if set, writes the palette immediately before a skin dispatch.
type Skinning struct {
	Joints   gfx.BufferID
	Revision uint64
	Encode   func(cmd *gfx.CommandList, triangles uint32)
}

//go:embed skin.wgsl
var skinShader string

const skinStride = 3 * 48

type skinGeometry struct {
	skinned                  bool
	skinModels               int
	skinRecords, skinScratch []byte
}

// Check the static stream before allocating it. The fallback can fit a
// scene whose ordinary triangle storage fits but whose skin stream cannot.
func checkSkinSize(limits gfx.Limits, count, models uint64) error {
	size := max(count*skinStride, models*64)
	groups := (count + 63) / 64
	if size > min(limits.MaxStorageBufferBindingSize, limits.MaxBufferSize) || groups > limits.MaxComputeWorkgroupsPerDimension || count > math.MaxUint32 {
		return fmt.Errorf("%w: dynamicgi skin needs %d bytes and %d workgroups", gfx.ErrUnsupported, size, groups)
	}
	return nil
}

// The GPU tree stores triangles in packet order. Record static inputs only
// when rebuilding geometry. Animated ticks replace the three position fields
// in GPU memory and then refit bounds before tracing any probes.
func (s *Scene) appendSkin(item *part, first, model uint32, positions []mgl32.Vec3, indices []uint32) {
	b := s.skinScratch
	slots := [3]uint32{uint32(len(s.scratch)), model, 0}
	for corner, i := range indices {
		v := item.mesh.Skin[i]
		for _, x := range positions[i] {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
		}
		b = binary.LittleEndian.AppendUint32(b, slots[corner])
		for _, j := range v.Joints {
			b = binary.LittleEndian.AppendUint32(b, first+uint32(j))
		}
		for _, x := range v.Weights {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
		}
	}
	s.skinScratch = b
}

type skinPass struct {
	layout                 gfx.BindGroupLayoutID
	pipe                   gfx.PipelineID
	group                  gfx.BindGroupID
	input, models, palette gfx.BufferID
	modelCount             int
	modelsDirty            bool
	revision               uint64
	size                   uint64
	moved                  bool
}

func (k *skinPass) releaseBuffers(d gfx.Device) error {
	var err error
	if k.group != 0 {
		err = d.Release(k.group.Resource())
		k.group = 0
	}
	if k.models != 0 {
		err = errors.Join(err, d.Release(k.models.Resource()))
		k.models = 0
	}
	if k.input != 0 {
		err = errors.Join(err, d.Release(k.input.Resource()))
		k.input, k.size = 0, 0
	}
	return err
}

func (k *skinPass) close(d gfx.Device) error {
	err := k.releaseBuffers(d)
	if k.pipe != 0 {
		err = errors.Join(err, d.Release(k.pipe.Resource()))
	}
	if k.layout != 0 {
		err = errors.Join(err, d.Release(k.layout.Resource()))
	}
	return err
}

func (k *skinPass) init(d gfx.Device) error {
	shader, err := d.CreateShader(&gfx.ShaderDesc{Label: "dynamicgi.skin", WGSL: geometryShader + skinShader})
	if err != nil {
		return err
	}
	defer d.Release(shader.Resource())
	if k.layout == 0 {
		k.layout, err = d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "dynamicgi.skin", Entries: []gfx.BindingLayout{
			{Binding: 0, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
			{Binding: 1, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
			{Binding: 2, Visibility: gfx.StageCompute, Type: gfx.BindingStorageBuffer},
			{Binding: 3, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
		}})
		if err != nil {
			return err
		}
	}
	k.pipe, err = d.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "dynamicgi.skin", Shader: shader, Entry: "main", BindGroupLayouts: []gfx.BindGroupLayoutID{k.layout}})
	return err
}

func (k *skinPass) changed(src *Skinning) bool {
	return src != nil && (k.modelsDirty || k.size == 0 || src.Joints != k.palette || src.Revision != k.revision)
}

func (k *skinPass) encode(cmd *gfx.CommandList, c *compute, src *Skinning, scene *Scene) error {
	records := scene.skinRecords
	retry := k.moved
	k.moved = false
	if len(records) == 0 {
		if k.input != 0 {
			if err := c.wait(); err != nil {
				return err
			}
			return k.releaseBuffers(c.dev)
		}
		return nil
	}
	// A large fragmented CPU upload may span skinned records, restoring
	// their bind positions. Apply the palette again in that case.
	if !retry && !c.dirty && len(c.tris) < maxWrites && !k.changed(src) {
		return nil
	}
	d := c.dev
	size := uint64(len(records))
	count := size / skinStride
	groups := uint32((count + 63) / 64)
	modelBytes := 64 * uint64(scene.skinModels)
	if err := checkSkinSize(d.Caps().Limits, count, uint64(scene.skinModels)); err != nil {
		return err
	}
	if k.pipe == 0 {
		if err := k.init(d); err != nil {
			return err
		}
	}
	rebind := k.size != size || k.palette != src.Joints || k.modelCount != scene.skinModels || k.group == 0
	if rebind {
		if err := c.wait(); err != nil {
			return err
		}
		if err := k.releaseBuffers(d); err != nil {
			return err
		}
		var err error
		k.input, err = d.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.skin", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
		if err != nil {
			return err
		}
		k.models, err = d.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.models", Size: modelBytes, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		k.group, err = d.CreateBindGroup(&gfx.BindGroupDesc{Label: "dynamicgi.skin", Layout: k.layout, Entries: []gfx.BindGroupEntry{
			{Binding: 0, Buffer: k.input}, {Binding: 1, Buffer: src.Joints}, {Binding: 2, Buffer: c.input[2]}, {Binding: 3, Buffer: k.models},
		}})
		if err != nil {
			return err
		}
	}
	if c.dirty || rebind {
		if err := d.WriteBuffer(k.input, 0, records); err != nil {
			return err
		}
	}
	if c.dirty || rebind || k.modelsDirty {
		c.scratch = c.scratch[:0]
		for i := range scene.parts {
			item := &scene.parts[i]
			if len(item.mesh.Skin) > 0 {
				for _, x := range item.Transform {
					c.word(math.Float32bits(x))
				}
			}
		}
		if err := d.WriteBuffer(k.models, 0, c.scratch); err != nil {
			return err
		}
		c.scratch = c.scratch[:0]
	}
	if src.Encode != nil {
		src.Encode(cmd, uint32(count))
	}
	cmd.BeginCompute()
	cmd.SetPipeline(k.pipe)
	cmd.SetBindGroup(0, k.group)
	cmd.Dispatch(groups, 1, 1)
	cmd.EndPass()
	k.moved, c.builder.moved = true, true
	return nil
}
