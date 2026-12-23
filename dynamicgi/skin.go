package dynamicgi

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/windfield"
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

const skinStride = 3*48 + 16

type skinGeometry struct {
	skinned, packetPose      bool
	runs, runScratch         []skinRun
	table                    morphTable
	skinModels               int
	skinRecords, skinScratch []byte
}

// Check the static stream before allocating it. The fallback can fit a
// scene whose ordinary triangle storage fits but whose skin stream cannot.
func checkSkinSize(limits gfx.Limits, count, models uint64) error {
	// Probe tracing uses seven storage bindings. Deforming its triangles
	// also needs a wind uniform. Fail before staging a replacement tree so
	// automatic GI can retry with host vertices on a smaller device.
	if min(limits.MaxBindGroups, limits.MaxBindGroupsPlusVertexBuffers, limits.MaxUniformBuffersPerShaderStage) == 0 ||
		limits.MaxBindingsPerBindGroup < 8 || limits.MaxStorageBuffersPerShaderStage < 7 ||
		limits.MaxUniformBufferBindingSize < 160 || limits.MaxNonSamplerBindings != 0 && limits.MaxNonSamplerBindings < 8 {
		return fmt.Errorf("%w: dynamicgi skin bindings", gfx.ErrUnsupported)
	}
	if min(limits.MaxComputeWorkgroupSizeX, limits.MaxComputeInvocationsPerWorkgroup) < 64 ||
		min(limits.MaxComputeWorkgroupSizeY, limits.MaxComputeWorkgroupSizeZ) == 0 {
		return fmt.Errorf("%w: dynamicgi skin workgroup", gfx.ErrUnsupported)
	}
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
	var skinned uint32
	bend := [3]float32{item.bend.Sway, item.bend.Bend, item.bend.Flutter}
	for corner, i := range indices {
		var v gfx.Influence
		if len(item.mesh.Skin) > 0 {
			v = item.mesh.Skin[i]
			skinned = 1
		}
		for _, x := range positions[i] {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
		}
		b = binary.LittleEndian.AppendUint32(b, i)
		// Absolute joint indices fit in 16 bits (MaxFrameJoints). The two
		// free words carry the UV tip weight and one wind component per corner.
		for j := 0; j < 4; j += 2 {
			lo := uint32(uint16(first + uint32(v.Joints[j])))
			hi := first + uint32(v.Joints[j+1])
			b = binary.LittleEndian.AppendUint32(b, lo|hi<<16)
		}
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(windTip(item.mesh, int(i))))
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(bend[corner]))
		for _, x := range v.Weights {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
		}
	}
	b = binary.LittleEndian.AppendUint32(b, uint32(len(s.scratch)))
	b = binary.LittleEndian.AppendUint32(b, model)
	b = binary.LittleEndian.AppendUint32(b, skinned)
	s.skinScratch = binary.LittleEndian.AppendUint32(b, item.stream.Stride/4)
}

type skinPass struct {
	wind                             gfx.BufferID
	windDirty                        bool
	layout                           gfx.BindGroupLayoutID
	pipe                             gfx.PipelineID
	groups                           []gfx.BindGroupID
	active, deltas, joints           gfx.BufferID
	jointSize                        uint64
	modelData, weightData, jointData []byte
	input, models, palette           gfx.BufferID
	modelCount                       int
	modelsDirty, weightsDirty        bool
	jointsDirty, streamDirty         bool
	revision                         uint64
	size                             uint64
	moved                            bool
}

func (k *skinPass) releaseBuffers(d gfx.Device) error {
	var err error
	for _, g := range k.groups {
		err = errors.Join(err, d.Release(g.Resource()))
	}
	k.groups = k.groups[:0]
	for _, b := range []*gfx.BufferID{&k.wind, &k.active, &k.deltas, &k.joints} {
		if *b != 0 {
			err = errors.Join(err, d.Release((*b).Resource()))
			*b = 0
		}
	}
	k.modelData, k.weightData, k.jointData = k.modelData[:0], k.weightData[:0], k.jointData[:0]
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
	shader, err := d.CreateShader(&gfx.ShaderDesc{Label: "dynamicgi.skin", WGSL: geometryShader + skinShader + windfield.WGSL})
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
			{Binding: 4, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
			{Binding: 5, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
			{Binding: 6, Visibility: gfx.StageCompute, Type: gfx.BindingReadOnlyStorageBuffer},
			{Binding: 7, Visibility: gfx.StageCompute, Type: gfx.BindingUniformBuffer, MinBindingSize: 160},
		}})
		if err != nil {
			return err
		}
	}
	k.pipe, err = d.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "dynamicgi.skin", Shader: shader, Entry: "main", BindGroupLayouts: []gfx.BindGroupLayoutID{k.layout}})
	return err
}

func (k *skinPass) changed(src *Skinning) bool {
	return src != nil && (k.windDirty || k.modelsDirty || k.weightsDirty || k.jointsDirty || k.streamDirty || k.size == 0 || src.Joints != k.palette || src.Revision != k.revision)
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
	var count uint64
	for _, run := range scene.runs {
		count += run.count
	}
	lim := d.Caps().Limits
	if err := checkSkinSize(lim, count, uint64(scene.skinModels)); err != nil {
		return err
	}
	modelBytes := 64 * uint64(scene.skinModels)
	activeBytes := uint64(16)
	if len(scene.table.data) > 0 {
		activeBytes = uint64(scene.skinModels) * activeStride
	}
	jointBytes := uint64(min(len(scene.joints), gfx.MaxFrameJoints)) * 64
	if max(activeBytes, jointBytes) > min(lim.MaxStorageBufferBindingSize, lim.MaxBufferSize, uint64(math.MaxInt)) {
		return fmt.Errorf("%w: dynamicgi deformation buffers exceed device limits", gfx.ErrUnsupported)
	}
	if k.pipe == 0 {
		if err := k.init(d); err != nil {
			return err
		}
	}
	rebind := c.dirty || k.size != size || k.palette != src.Joints || k.modelCount != scene.skinModels || k.jointSize != jointBytes || len(k.groups) != len(scene.runs)
	if rebind {
		if err := c.wait(); err != nil {
			return err
		}
		if err := k.releaseBuffers(d); err != nil {
			return err
		}
		for _, b := range []struct {
			id    *gfx.BufferID
			label string
			bytes uint64
		}{
			{&k.input, "skin", size},
			{&k.models, "models", modelBytes},
			{&k.active, "weights", activeBytes},
			{&k.deltas, "morphs", uint64(max(len(scene.table.data), 16))},
			{&k.joints, "joints", jointBytes},
		} {
			if b.bytes == 0 {
				continue
			}
			id, err := d.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi." + b.label, Size: b.bytes, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
			if err != nil {
				return err
			}
			*b.id = id
		}
		var err error
		k.wind, err = d.CreateBuffer(&gfx.BufferDesc{Label: "dynamicgi.wind", Size: 160, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		palette := src.Joints
		if palette == 0 {
			palette = k.joints
		}
		if palette == 0 {
			// No skinned mesh reads this binding.
			palette = k.models
		}
		for _, run := range scene.runs {
			positions := run.stream
			if positions == 0 {
				positions = k.models
			}
			g, err := d.CreateBindGroup(&gfx.BindGroupDesc{Label: "dynamicgi.skin", Layout: k.layout, Entries: []gfx.BindGroupEntry{
				{Binding: 0, Buffer: k.input, Offset: run.offset, Size: run.count * skinStride},
				{Binding: 1, Buffer: palette}, {Binding: 2, Buffer: c.input[2]}, {Binding: 3, Buffer: k.models},
				{Binding: 4, Buffer: k.active}, {Binding: 5, Buffer: k.deltas}, {Binding: 6, Buffer: positions},
				{Binding: 7, Buffer: k.wind},
			}})
			if err != nil {
				return err
			}
			k.groups = append(k.groups, g)
		}
		if err := d.WriteBuffer(k.input, 0, records); err != nil {
			return err
		}
		if len(scene.table.data) > 0 {
			if err := d.WriteBuffer(k.deltas, 0, scene.table.data); err != nil {
				return err
			}
		}
		k.jointSize = jointBytes
	}
	if rebind || k.windDirty {
		c.scratch = c.scratch[:0]
		for _, v := range windfield.Pack(scene.wind) {
			for _, x := range v {
				c.word(math.Float32bits(x))
			}
		}
		if err := d.WriteBuffer(k.wind, 0, c.scratch); err != nil {
			return err
		}
		c.scratch = c.scratch[:0]
	}
	if rebind || k.modelsDirty {
		c.scratch = c.scratch[:0]
		for i := range scene.parts {
			item := &scene.parts[i]
			if item.deforms() {
				for _, x := range item.Transform {
					c.word(math.Float32bits(x))
				}
			}
		}
		if err := c.writeSkin(k.models, &k.modelData, 64); err != nil {
			return err
		}
	}
	if (rebind || k.weightsDirty) && len(scene.table.data) > 0 {
		c.scratch = c.scratch[:0]
		for i := range scene.parts {
			item := &scene.parts[i]
			if item.deforms() {
				if scene.offsets[i] == scene.offsets[i+1] {
					// A hidden part can omit its palette or active weights.
					c.scratch = append(c.scratch, make([]byte, activeStride)...)
					continue
				}
				c.scratch = scene.table.active(c.scratch, item, scene.morphs)
			}
		}
		if err := c.writeSkin(k.active, &k.weightData, activeStride); err != nil {
			return err
		}
	}
	if (rebind || k.jointsDirty) && jointBytes > 0 {
		c.scratch = c.scratch[:0]
		for _, joint := range scene.joints[:jointBytes/64] {
			for _, x := range joint {
				c.word(math.Float32bits(x))
			}
		}
		if err := c.writeSkin(k.joints, &k.jointData, 64); err != nil {
			return err
		}
	}
	if src.Encode != nil {
		src.Encode(cmd, uint32(count))
	}
	cmd.BeginCompute()
	cmd.SetPipeline(k.pipe)
	for i, run := range scene.runs {
		cmd.SetBindGroup(0, k.groups[i])
		cmd.Dispatch(uint32((run.count+63)/64), 1, 1)
	}
	cmd.EndPass()
	k.moved, c.builder.moved = true, true
	return nil
}

// Keep the last successful upload of each independent resource. A partial
// failure invalidates its mirror, forcing a complete repair before tracing.
func (c *compute) writeSkin(id gfx.BufferID, mirror *[]byte, stride int) error {
	data := c.scratch
	c.scratch = data[:0]
	old := *mirror
	writes := 0
	for start := 0; start < len(data); {
		if len(old) == len(data) && bytes.Equal(data[start:start+stride], old[start:start+stride]) {
			start += stride
			continue
		}
		end := start + stride
		if len(old) != len(data) || writes == maxWrites-1 {
			end = len(data)
		} else {
			for end < len(data) && !bytes.Equal(data[end:end+stride], old[end:end+stride]) {
				end += stride
			}
		}
		if err := c.dev.WriteBuffer(id, uint64(start), data[start:end]); err != nil {
			*mirror = old[:0]
			return err
		}
		writes++
		start = end
	}
	if writes > 0 {
		*mirror = append(old[:0], data...)
	}
	return nil
}
