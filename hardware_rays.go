package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// The pose builder already emitted the exact triangle order used to fetch
// interpolated normals. Reusing it also keeps submesh and alpha exclusions
// identical across the two tracing paths.
type hardwareRays struct {
	layout                      gfx.BindGroupLayoutID
	pipe                        gfx.PipelineID
	group                       gfx.BindGroupID
	active, unavailable, warned bool
	raySceneCache
	stats RayBuildStats
}

// RayBuildStats describes what the renderer requested for the last native
// scene. Each bottom-level structure counts once, even for many instances.
// A device can replace a requested refit with a full build.
type RayBuildStats struct {
	Built, Reused, Refit int
	SceneReused          bool // no top-level build either, all geometries counted in Reused
}

// RayBuildStats returns zeroes when native traversal is inactive.
func (r *Renderer) RayBuildStats() RayBuildStats {
	if !r.HardwareRayQueriesActive() {
		return RayBuildStats{}
	}
	return r.rt.native.stats
}

// HardwareRayQueriesActive reports whether the most recent frame selected
// hardware traversal. It is false for portable compute or raster fallback.
func (r *Renderer) HardwareRayQueriesActive() bool { return r.rt.native.active && r.rt.on }

// Unloaded levels and disabled tracing must not retain the previous
// acceleration structures or the copy of the last animated pose.
func (h *hardwareRays) releaseScene(r *Renderer) {
	r.Defer(h.group.Resource())
	h.group, h.active = 0, false
	h.raySceneCache = raySceneCache{}
	h.stats = RayBuildStats{}
}

func (h *hardwareRays) removeMesh(r *Renderer, id gfx.MeshID) {
	r.rt.gpu.removeMesh(r, id)
	for _, p := range h.previous {
		if p.mesh == id {
			h.releaseScene(r)
			return
		}
	}
}

func (h *hardwareRays) free(r *Renderer) {
	h.releaseScene(r)
	r.Defer(h.pipe.Resource())
	r.Defer(h.layout.Resource())
	*h = hardwareRays{}
}

func (h *hardwareRays) device(r *Renderer) (gfx.RayQueryDevice, error) {
	if h.unavailable {
		return nil, nil
	}
	dev, ok := r.dev.(gfx.RayQueryDevice)
	if !ok {
		h.unavailable = true
		return nil, nil
	}
	if h.pipe == 0 {
		if err := h.pipeline(r, dev); err != nil {
			if errors.Is(err, gfx.ErrDeviceLost) {
				return nil, err
			}
			h.unavailable = true
			r.log.Warn("render: using compute traversal, hardware ray queries unavailable", "err", err)
			return nil, nil
		}
	}
	return dev, nil
}

func (h *hardwareRays) prepare(r *Renderer, p *gfx.FramePacket, dev gfx.RayQueryDevice) error {
	s := &r.rt
	h.placements(s, p)
	// Camera, material and normal changes only affect the shading buffers.
	if h.group != 0 && h.unchanged(s) {
		h.active = true
		h.stats = RayBuildStats{SceneReused: true, Reused: len(h.slots)}
		return nil
	}
	cached, incremental := dev.(gfx.IncrementalRayQueryDevice)
	h.stats = h.inputs(s, incremental)
	var group gfx.BindGroupID
	var err error
	if incremental {
		group, err = cached.CreateRayGroupCached(h.layout, h.geometry, h.instances, h.group, h.reuse)
	} else {
		group, err = dev.CreateRayGroup(h.layout, h.geometry, h.instances)
	}
	if err != nil {
		h.releaseScene(r)
		if errors.Is(err, gfx.ErrDeviceLost) {
			return err
		}
		if !h.warned {
			r.log.Warn("render: hardware ray scene build failed, using compute traversal", "err", err)
			h.warned = true
		}
		return nil
	}
	r.Defer(h.group.Resource())
	h.commit()
	h.group, h.active = group, true
	h.warned = false
	return nil
}

// nativeRayPrefix declares what NATIVE_RAYS needs ahead of a shader.
const nativeRayPrefix = "enable wgpu_ray_query;\n@group(2) @binding(0) var ray_scene: acceleration_structure;\n"

// The native group uses the same scene and frame layouts as compute
// traversal, plus a separate acceleration structure at group two.
func (h *hardwareRays) pipeline(r *Renderer, d gfx.RayQueryDevice) error {
	layout, err := d.CreateRayLayout()
	if err != nil {
		return err
	}
	h.layout = layout
	text, _ := builtinFile("rt.wgsl")
	src, err := expand("rt.wgsl", text, nil)
	if err != nil {
		return err
	}
	code, err := preprocess(src.text, func(name string) bool { return name == "NATIVE_RAYS" })
	if err != nil {
		return err
	}
	const label = "trogon.native_rays"
	sh, err := r.dev.CreateShader(&gfx.ShaderDesc{Label: label, WGSL: nativeRayPrefix + code})
	if err != nil {
		return fmt.Errorf("ray query shader: %w", err)
	}
	defer r.Defer(sh.Resource())
	h.pipe, err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: label, Shader: sh, Entry: "cs_trace", BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute, h.layout}})
	return err
}

// Triangle offsets depend on upload order and the size of the static
// prefix. Track logical geometries instead, preserving the shader's
// instance order even when the portable BVH sorts the leaves differently.
type rayPlacement struct {
	rtPoseKey
	transform [12]float32
}

type raySlot struct {
	index     uint32       // one-based position in the previous group's geometry list
	positions [][3]float32 // CPU deformation only
	input     rayPoseInput // GPU deformation only
	triOff    uint32
}

type raySceneCache struct {
	previous, current []rayPlacement
	slots, next       map[rtPoseKey]raySlot
	keys              map[uint32]rtPoseKey
	geometry          []gfx.RayGeometry
	instances         []gfx.RayInstance
	reuse             []uint32
}

func (c *raySceneCache) placements(s *rtScene, p *gfx.FramePacket) {
	clear(c.keys)
	if c.keys == nil && len(s.poses.cache) != 0 {
		c.keys = make(map[uint32]rtPoseKey, len(s.poses.cache))
	}
	for key, g := range s.poses.cache {
		c.keys[g.triOff] = key
	}
	c.current = c.current[:0]
	for _, k := range s.tlas.order {
		in := &p.Instances[s.instOrder[k]]
		key, posed := c.keys[s.geometry[k].triOff]
		if !posed {
			key = rtPoseKey{mesh: in.Mesh, part: in.Submesh}
		}
		place := rayPlacement{rtPoseKey: key}
		for j := range 3 {
			row := in.Transform.Row(j)
			copy(place.transform[4*j:], row[:])
		}
		c.current = append(c.current, place)
	}
}

func (c *raySceneCache) unchanged(s *rtScene) bool {
	if !slices.Equal(c.previous, c.current) {
		return false
	}
	// Palette and morph indices can be recycled with different contents.
	for key, g := range s.poses.cache {
		if s.gpu.enabled {
			slot := c.slots[key]
			if !slot.input.equal(s.gpu.tasks[key].input) {
				return false
			}
			if slot.triOff != g.triOff {
				slot.triOff = g.triOff
				c.slots[key] = slot
			}
		} else if !c.slots[key].matches(s.poseTriangles(key, g)) {
			return false
		}
	}
	return true
}

func (s *rtScene) poseTriangles(key rtPoseKey, g rtGeometry) []byte {
	start := uint64(g.triOff)*rayTriangleSize - s.staticTris
	return s.poses.tris[start:][:len(s.meshes[key.mesh].parts[key.part].corners)*16]
}

func (s *rtScene) rigidTriangles(key rtPoseKey) []byte {
	m := s.meshes[key.mesh]
	end := m.nTris
	if next := int(key.part) + 1; next < len(m.parts) {
		end = m.parts[next].triOff
	}
	return m.tris[m.parts[key.part].triOff*rayTriangleSize : end*rayTriangleSize]
}

// The fourth lane carries a packed normal which is irrelevant to traversal.
func (slot raySlot) matches(data []byte) bool {
	if len(slot.positions)*16 != len(data) {
		return false
	}
	for i, v := range slot.positions {
		for j, f := range v {
			if math.Float32bits(f) != binary.LittleEndian.Uint32(data[i*16+j*4:]) {
				return false
			}
		}
	}
	return true
}

func rayVertices(dst [][3]float32, data []byte) [][3]float32 {
	n := len(data) / 16
	dst = slices.Grow(dst[:0], n)[:n]
	for i := range dst {
		for j := range 3 {
			dst[i][j] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*16+j*4:]))
		}
	}
	return dst
}

// Reuse the existing animated position arrays in place. The previous
// GPU group is immutable and no longer refers to those CPU inputs.
// A failed build discards the entire cache before the next frame.
func (c *raySceneCache) inputs(s *rtScene, incremental bool) (stats RayBuildStats) {
	if c.next == nil {
		c.next = make(map[rtPoseKey]raySlot)
	}
	c.geometry, c.instances, c.reuse = c.geometry[:0], c.instances[:0], c.reuse[:0]
	for i, place := range c.current {
		key := place.rtPoseKey
		slot, known := c.next[key]
		if !known {
			slot = c.slots[key]
			source := slot.index
			if !incremental {
				source = 0
			}
			var data []byte
			g, posed := s.poses.cache[key]
			same := !posed
			if posed && s.gpu.enabled {
				same = slot.input.equal(s.gpu.tasks[key].input)
				slot.triOff = g.triOff
			} else if posed {
				data = s.poseTriangles(key, g)
				same = slot.matches(data)
			}
			var geom gfx.RayGeometry
			if source != 0 && same {
				stats.Reused++
			} else {
				if source == 0 {
					stats.Built++
				} else {
					stats.Refit++
				}
				if posed && s.gpu.enabled {
					task := s.gpu.tasks[key]
					slot.positions = nil
					slot.input.update(task.input)
					geom.VertexBuffer = s.blasTris
					geom.FirstVertex = g.triOff * 3
					geom.VertexCount = uint32(len(task.part.corners))
				} else if posed {
					slot.input = rayPoseInput{}
					slot.positions = rayVertices(slot.positions, data)
					geom.Vertices = slot.positions
				} else {
					geom.Vertices = rayVertices(nil, s.rigidTriangles(key))
				}
			}
			c.geometry = append(c.geometry, geom)
			c.reuse = append(c.reuse, source)
			slot.index = uint32(len(c.geometry))
			c.next[key] = slot
		}
		c.instances = append(c.instances, gfx.RayInstance{Geometry: slot.index - 1, Transform: place.transform, CustomData: uint32(i)})
	}
	return stats
}

func (c *raySceneCache) commit() {
	c.previous, c.current = c.current, c.previous
	c.slots, c.next = c.next, c.slots
	clear(c.next)
	// Retain only the per-slot comparison data for the next frame.
	clear(c.geometry)
}
