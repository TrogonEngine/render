package render

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"math"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Hair that shades itself ([gfx.HairVolume]). Compute passes count how much
// hair lies in each cell of a cube around the head, and then for each cell
// with hair how much of it the light passes on the way there. The lit pass
// reads that from the end of its table. A shadow map can not do this: behind
// the first strand it is dark at once. Yuksel and Keyser, "Deep Opacity
// Maps", 2008, slice the light's view instead; a cube serves all lights.

// DefaultHairGrid is [Config.HairGrid] when that is zero.
const DefaultHairGrid = 64

const (
	hairHeader = 256     // bytes before the volumes in the table, four vec4 each
	hairInput  = 1 << 21 // triangles that one mesh may have if it is not hair
	hairSample = 1 << 17 // triangles of hair that are counted, each for some more
	hairSolid  = 8       // how much hair a skin counts as
	// Light meets a round strand with a quarter of its surface.
	hairFace = .25
)

type hairMesh struct {
	corners  gfx.BufferID // triangles of the range, copied, as index buffers are no storage
	vertices gfx.BufferID // copied likewise, 0 if the mesh's own buffer serves
}

type hairPart struct {
	mesh  gfx.MeshID
	first uint32
}

type hairBody struct {
	mesh      *mesh
	buffers   hairMesh
	triangles uint32
	params    gpuHairPose
}

type hairVolumes struct {
	failed       bool
	side         int
	offset       uint32 // in ltc_table, in vec4s
	count        int
	splatLayout  gfx.BindGroupLayoutID
	solveLayout  gfx.BindGroupLayoutID
	splat        gfx.PipelineID
	clear, solve gfx.PipelineID
	grid         gfx.BufferID
	params       gfx.BufferID
	meshes       map[hairPart]hairMesh
	seed         maphash.Seed
	done         [gfx.MaxHairVolumes]uint64 // what the volumes were made from
	frames       uint64                     // the frame that made them last
	volumes      []gfx.HairVolume
	data         []byte
	solved       int // volumes made in the last frame, for tests
}

func (h *hairVolumes) free(r *Renderer) {
	for k := range h.meshes {
		h.drop(r, k)
	}
	for _, id := range [...]gfx.PipelineID{h.splat, h.clear, h.solve} {
		r.Defer(id.Resource())
	}
	r.Defer(h.splatLayout.Resource())
	r.Defer(h.solveLayout.Resource())
	r.Defer(h.grid.Resource())
	r.Defer(h.params.Resource())
	*h = hairVolumes{}
}

func (h *hairVolumes) drop(r *Renderer, k hairPart) {
	m := h.meshes[k]
	r.Defer(m.corners.Resource())
	r.Defer(m.vertices.Resource())
	delete(h.meshes, k)
}

func (h *hairVolumes) removeMesh(r *Renderer, id gfx.MeshID) {
	for k := range h.meshes {
		if k.mesh == id {
			h.drop(r, k)
		}
	}
}

func (h *hairVolumes) init(r *Renderer) error {
	side := r.cfg.HairGrid
	if side == 0 {
		side = DefaultHairGrid
	}
	if side != 32 && side != 64 && side != 128 {
		return fmt.Errorf("HairGrid %d is not 32, 64 or 128", side)
	}
	if !r.dev.Caps().Backend.DesktopCompute() || r.limits.MaxStorageBuffersPerShaderStage < 6 {
		return gfx.ErrUnsupported
	}
	if err := r.checkWorkgroup("hair volumes", 64, 1); err != nil {
		return err
	}
	desc := layoutHairCompute()
	var err error
	if h.solveLayout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	if err = r.computePipelines("hair_compute.wgsl", "hair", []gfx.BindGroupLayoutID{h.solveLayout}, map[string]*gfx.PipelineID{
		"cs_hair_clear": &h.clear, "cs_hair_solve": &h.solve}); err != nil {
		return err
	}
	if err = h.splatPipeline(r); err != nil {
		return err
	}
	cells := uint64(side * side * side * 8)
	if h.grid, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "hair.cells", Size: cells, Usage: gfx.BufferStorage, Tag: gfx.MemProbe}); err != nil {
		return err
	}
	first, err := r.extendTable(hairHeader + gfx.MaxHairVolumes*cells)
	if err != nil {
		return err
	}
	h.side, h.offset, h.seed, h.meshes = side, uint32(first/16), maphash.MakeSeed(), make(map[hairPart]hairMesh)
	return nil
}

func (h *hairVolumes) splatPipeline(r *Renderer) error {
	text, _ := builtinFile("hair_splat.wgsl")
	src, err := expand("hair_splat.wgsl", text, nil)
	if err != nil {
		return err
	}
	code, err := preprocess(src.text, func(k string) bool { return k == "SKINNED" || k == "MORPHED" })
	if err != nil {
		return err
	}
	// The objects' bindings of the raster passes, in a pass of one group.
	code = strings.ReplaceAll(code, "@group(3)", "@group(0)")
	sh, err := createBuiltinShader(r.dev, &gfx.ShaderDesc{Label: "hair.splat", WGSL: code})
	if err != nil {
		return err
	}
	defer r.Defer(sh.Resource())
	layout := layoutHairSplat()
	layout.Entries = slices.Concat(layoutSkin().Entries, layoutMorph().Entries, layout.Entries)
	for i := range layout.Entries {
		layout.Entries[i].Visibility = gfx.StageCompute
	}
	if h.splatLayout, err = r.dev.CreateBindGroupLayout(&layout); err != nil {
		return err
	}
	h.splat, err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "hair.splat", Shader: sh, Entry: "cs_hair_splat", BindGroupLayouts: []gfx.BindGroupLayoutID{h.splatLayout}})
	return err
}

// prepare picks the volumes of the frame, before anything reads the table.
func (h *hairVolumes) prepare(r *Renderer, p *gfx.FramePacket) error {
	h.count, h.solved = 0, 0
	if len(p.HairVolumes) == 0 {
		return nil
	}
	h.volumes = append(h.volumes[:0], p.HairVolumes...)
	for i := range h.volumes {
		v := &h.volumes[i]
		if v.Rotation == (mgl32.Quat{}) {
			v.Rotation = mgl32.QuatIdent()
		}
		if !finite(v.Center[:]...) || !finite(v.Rotation.W, v.Rotation.V[0], v.Rotation.V[1], v.Rotation.V[2]) || v.Rotation.Len() < 1e-3 || !(v.Radius > 0 && v.Radius <= 20) {
			return fmt.Errorf("render: invalid hair volume %d", i)
		}
		v.Rotation = v.Rotation.Normalize()
	}
	if h.side == 0 && !h.failed && r.builtins {
		if err := h.init(r); err != nil {
			h.free(r)
			h.failed = true
			if errors.Is(err, gfx.ErrDeviceLost) {
				return err
			}
			r.log.Warn("render: hair does not shade itself", "err", err)
		}
	}
	if h.side == 0 {
		return nil
	}
	if len(h.volumes) > gfx.MaxHairVolumes && len(p.Views) > 0 {
		eye := p.Views[0].View.Inv().Col(3).Vec3()
		slices.SortStableFunc(h.volumes, func(a, b gfx.HairVolume) int {
			return cmp.Compare(a.Center.Sub(eye).LenSqr(), b.Center.Sub(eye).LenSqr())
		})
	}
	h.volumes = h.volumes[:min(len(h.volumes), gfx.MaxHairVolumes)]
	h.count = len(h.volumes)
	return nil
}

func (h *hairVolumes) place() [4]uint32 {
	if h.count == 0 {
		return [4]uint32{}
	}
	return [4]uint32{h.offset, uint32(h.count), uint32(h.side)}
}

// shaded is the pipeline of strands that shade each other. Until it is built
// they are drawn as without a volume.
func (h *hairVolumes) shaded(r *Renderer, key gfx.PipelineKey, m *material, mirrored bool) gfx.PipelineKey {
	if h.count == 0 || m.strandShadow == 0 {
		return key
	}
	deep := key
	deep.Features |= litDeepHair
	want := deep
	if mirrored {
		want = mirrorKey(want)
	}
	if _, ok, _ := r.optional(want); ok {
		return deep
	}
	return key
}

// cells are the rows of the matrix from the packet's space to the cells.
func (h *hairVolumes) cells(v *gfx.HairVolume) mgl32.Mat4 {
	half := float32(h.side) / 2
	s := half / v.Radius
	return mgl32.Translate3D(half, half, half).Mul4(mgl32.Scale3D(s, s, s)).Mul4(v.Rotation.Conjugate().Mat4()).Mul4(mgl32.Translate3D(-v.Center[0], -v.Center[1], -v.Center[2]))
}

// encode counts the hair again in the volumes where something changed.
func (h *hairVolumes) encode(r *Renderer, p *gfx.FramePacket) error {
	if h.count == 0 {
		return nil
	}
	if h.frames == r.stats.Frames {
		h.done = [gfx.MaxHairVolumes]uint64{} // the last frame was not submitted
	}
	head := make([]float32, 0, hairHeader/4)
	align := max(16, r.dev.Caps().Limits.MinUniformBufferOffsetAlignment)
	h.data = h.data[:0]
	put := func(size uint64, encode func([]byte)) uint64 {
		at := uint64(len(h.data))
		n := (size + align - 1) / align * align
		h.data = append(h.data, make([]byte, n)...)
		encode(h.data[at:])
		return at
	}
	type job struct {
		pass   uint64
		bodies []hairBody
		at     []uint64
	}
	var jobs []job
	for i := range h.volumes {
		v := &h.volumes[i]
		cells := h.cells(v)
		for k := range 3 {
			row := cells.Row(k)
			head = append(head, row[:]...)
		}
		head = append(head, 0, 0, 0, 0)
		pass := gpuHairPass{Info: [4]uint32{h.offset*4 + hairHeader/4 + uint32(2*i*h.side*h.side*h.side), uint32(h.side)}}
		pass.Sun = lightWay(&cells, p.Sun.Direction, p.Sun.Color)
		if p.Moon.Color != (mgl32.Vec3{}) {
			pass.Moon = lightWay(&cells, p.Moon.Direction, p.Moon.Color)
		}
		bodies, sum, still, err := h.bodies(r, p, v, &cells)
		if err != nil {
			return err
		}
		var raw [gpuHairPassSize]byte
		pass.Encode(raw[:])
		sum = maphash.Bytes(h.seed, binary.LittleEndian.AppendUint64(raw[:], sum)) | 1
		if still && h.done[i] == sum {
			continue
		}
		h.done[i] = sum
		j := job{pass: put(gpuHairPassSize, pass.Encode), bodies: bodies}
		for b := range bodies {
			j.at = append(j.at, put(gpuHairPoseSize, bodies[b].params.Encode))
		}
		jobs = append(jobs, j)
	}
	for i := h.count; i < gfx.MaxHairVolumes; i++ {
		h.done[i] = 0
	}
	if err := r.dev.WriteBuffer(r.shared.ltc, uint64(h.offset)*16, floatBytes(head)); err != nil {
		return err
	}
	h.solved = len(jobs)
	if len(jobs) == 0 {
		return nil
	}
	h.frames = r.stats.Frames
	if size := uint64(len(h.data)); h.params == 0 || r.dev.Bytes(h.params.Resource()) < size {
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "hair.params", Size: max(4096, 2*size), Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return err
		}
		r.Defer(h.params.Resource())
		h.params = id
	}
	if err := r.dev.WriteBuffer(h.params, 0, h.data); err != nil {
		return err
	}
	c, tiles := &r.cmds, uint32(h.side/8)
	for _, j := range jobs {
		bind := hairComputeBindings{Hair: h.params, Cells: h.grid, HairWords: r.shared.ltc}
		entries := bind.entries()
		entries[0].Offset = j.pass
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "hair", Layout: h.solveLayout, Entries: entries})
		if err != nil {
			return err
		}
		r.Defer(group.Resource())
		c.BeginCompute()
		c.SetPipeline(h.clear)
		c.SetBindGroup(0, group)
		c.Dispatch(tiles, tiles, uint32(h.side))
		c.EndPass()
		for k := range j.bodies {
			if err := h.splatMesh(r, c, &j.bodies[k], j.at[k]); err != nil {
				return err
			}
		}
		c.BeginCompute()
		c.SetPipeline(h.solve)
		c.SetBindGroup(0, group)
		c.Dispatch(2*tiles, 2*tiles, 2*tiles)
		c.EndPass()
	}
	return nil
}

// lightWay is the way to a distant light in cells, with a fourth 1 if it
// shines.
func lightWay(cells *mgl32.Mat4, dir, color mgl32.Vec3) mgl32.Vec4 {
	d := cells.Mat3().Mul3x1(dir.Mul(-1))
	if l := d.Len(); finite(l) && l > 1e-6 && color != (mgl32.Vec3{}) {
		return d.Mul(1 / l).Vec4(1)
	}
	return mgl32.Vec4{}
}

// bodies finds the hair in a volume and what stops light there. still says
// that sum covers all of it, and nothing moves on the GPU alone.
func (h *hairVolumes) bodies(r *Renderer, p *gfx.FramePacket, v *gfx.HairVolume, cells *mgl32.Mat4) (bodies []hairBody, sum uint64, still bool, err error) {
	still = true
	var hash maphash.Hash
	hash.SetSeed(h.seed)
	reach := v.Radius * float32(math.Sqrt(3))
	for i := range p.Instances {
		in := &p.Instances[i]
		m, ok := r.meshes.Get(meshHandle(in.Mesh))
		mat, valid := r.material(in.Material)
		if !ok || !valid || m.cut || mat.blend || mat.noCast || in.Color[3] <= 0 || uint64(in.Submesh) >= uint64(len(m.submeshes)) {
			continue
		}
		grown := m.radius * maxScale(in.Transform)
		if mat.strandShadow == 0 && grown > 16*v.Radius {
			continue // a wall or the ground: too coarse to count
		}
		near := func(model *mgl32.Mat4) bool {
			return model.Mul4x1(m.center.Vec4(1)).Vec3().Sub(v.Center).Len() <= grown+reach
		}
		var joints []mgl32.Mat4
		if m.joints != 0 {
			if joints, err = jointsOf(p, in, m); err != nil {
				return nil, 0, false, err
			}
			if joints == nil {
				continue
			}
			// A vertex lies between the places where its joints put it.
			if !r.animation.gpu && !slices.ContainsFunc(joints, func(j mgl32.Mat4) bool {
				j = in.Transform.Mul4(j)
				return near(&j)
			}) {
				continue
			}
		} else if !near(&in.Transform) {
			continue
		}
		part := h.level(m, in.Submesh, mat.strandShadow > 0)
		if part.Count == 0 {
			continue
		}
		buffers, err := h.load(r, in.Mesh, m, part)
		if err != nil {
			return nil, 0, false, err
		}
		if buffers.corners == 0 {
			continue
		}
		b := hairBody{mesh: m, buffers: buffers, triangles: part.Count / 3}
		model := cells.Mul4(in.Transform)
		b.params = gpuHairPose{X: model.Row(0), Y: model.Row(1), Z: model.Row(2),
			Pose: [4]uint32{b.triangles, 0, r.morphs.state(int32(i)), meshVertexStride / 4}, Amount: mgl32.Vec4{hairSolid, 1, float32(h.side), 1}}
		if mat.strandShadow > 0 {
			b.params.Amount[0], b.params.Amount[1] = hairFace*mat.strandShadow, 0
			stride := (b.triangles + hairSample - 1) / hairSample
			b.triangles /= stride
			b.params.Pose[0], b.params.Amount[3] = b.triangles, float32(stride)
		}
		if m.extra {
			b.params.Pose[3] = extraStride / 4
		}
		if m.joints != 0 {
			b.params.Pose[1] = p.Palettes[in.Palette-1].First + 1
			for j := range joints {
				_, _ = hash.Write(floatBytes(joints[j][:]))
			}
		}
		still = still && b.params.Pose[2] == 0 && !m.dynamic && !(m.joints != 0 && r.animation.gpu)
		var raw [gpuHairPoseSize]byte
		b.params.Encode(raw[:])
		_, _ = hash.Write(raw[:])
		_, _ = hash.Write(binary.LittleEndian.AppendUint64(nil, uint64(in.Mesh)))
		bodies = append(bodies, b)
	}
	return bodies, hash.Sum64(), still, nil
}

// level is the finest level that is not too much work.
func (h *hairVolumes) level(m *mesh, submesh uint32, hair bool) gfx.IndexRange {
	part := m.submeshes[submesh]
	if hair {
		return part
	}
	if len(m.submeshes) == 1 {
		for _, l := range m.levels {
			if part.Count <= 3*hairInput {
				break
			}
			part = gfx.IndexRange{First: l.first, Count: l.count}
		}
	}
	if part.Count > 3*hairInput {
		return gfx.IndexRange{}
	}
	return part
}

// load gives compute passes the triangles of a mesh. Most meshes can not be
// bound as storage, and are copied once.
func (h *hairVolumes) load(r *Renderer, id gfx.MeshID, m *mesh, part gfx.IndexRange) (hairMesh, error) {
	key := hairPart{id, part.First}
	if b, ok := h.meshes[key]; ok {
		return b, nil
	}
	reader := r.dev.(gfx.BufferReader)
	var out hairMesh
	copied := func(src gfx.BufferID, at, size uint64) (gfx.BufferID, error) {
		data := make([]byte, size)
		if err := reader.ReadBuffer(src, at, data); err != nil {
			return 0, err
		}
		dst, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "hair.mesh", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
		if err != nil {
			return 0, err
		}
		if err := r.dev.WriteBuffer(dst, 0, data); err != nil {
			r.Defer(dst.Resource())
			return 0, err
		}
		return dst, nil
	}
	var err error
	if out.corners, err = copied(m.ibuf, uint64(part.First)*4, uint64(part.Count)*4); err == nil && !m.storage {
		if out.vertices, err = copied(m.vbuf, 0, r.dev.Bytes(m.vbuf.Resource())&^3); err != nil {
			r.Defer(out.corners.Resource())
			out = hairMesh{}
		}
	}
	if err != nil {
		if errors.Is(err, gfx.ErrDeviceLost) {
			return hairMesh{}, err
		}
		r.log.Warn("render: a mesh does not shade hair", "err", err)
	}
	h.meshes[key] = out
	return out, nil
}

// splatMesh adds one mesh to the cells.
func (h *hairVolumes) splatMesh(r *Renderer, c *gfx.CommandList, b *hairBody, at uint64) error {
	m := b.mesh
	vertices := m.vbuf
	if b.buffers.vertices != 0 {
		vertices = b.buffers.vertices
	}
	// Bindings that are not used hold a buffer that is only read as well.
	joints, deltas, active := vertices, vertices, vertices
	if b.params.Pose[1] != 0 {
		joints = r.shared.joints
	}
	if b.params.Pose[2] != 0 {
		deltas, active = m.morphs.deltas, r.morphs.buf
	}
	skin := skinBindings{Joints: joints}
	morph := morphBindings{MorphDeltas: deltas, MorphActive: active}
	own := hairSplatBindings{Vertices: vertices, Corners: b.buffers.corners, Grid: h.grid, Body: h.params}
	entries := slices.Concat(skin.entries(), morph.entries(), own.entries())
	entries[len(entries)-1].Offset = at
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "hair.splat", Layout: h.splatLayout, Entries: entries})
	if err != nil {
		return err
	}
	r.Defer(group.Resource())
	c.BeginCompute()
	c.SetPipeline(h.splat)
	c.SetBindGroup(0, group)
	c.Dispatch((b.triangles+63)/64, 1, 1)
	c.EndPass()
	return nil
}
