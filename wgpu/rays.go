//go:build trogon_rayquery && !rust && !(js && wasm)

package wgpu

import (
	"errors"
	"fmt"

	"github.com/gogpu/gputypes"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

var _ gfx.IncrementalRayQueryDevice = (*Device)(nil)

// A bind group retains the underlying GPU allocation. Keep the public
// scene handle too so a future build can borrow its object-space geometry.
type raySceneRef struct{ scene *gw.RayScene }

func (r raySceneRef) release() { r.scene.Release() }

func supportsRayQueries(backend gfx.Backend, features gputypes.Features, limits gputypes.Limits) bool {
	return backend == gfx.BackendVulkan && features.Contains(gputypes.FeatureRayQuery) &&
		limits.MaxBlasGeometryCount != 0 && limits.MaxBlasPrimitiveCount != 0 &&
		limits.MaxTlasInstanceCount != 0 && limits.MaxAccelerationStructuresPerShaderStage != 0
}

func requestRayQueries(desc *gw.DeviceDescriptor, backend gfx.Backend, ad *gw.Adapter) {
	if supportsRayQueries(backend, ad.Features(), ad.Limits()) {
		desc.RequiredFeatures |= gputypes.Features(gputypes.FeatureRayQuery)
		desc.RequiredLimits = desc.RequiredLimits.UsingAccelerationStructureValues(ad.Limits())
	}
}

func (d *Device) checkRayQueries() error {
	if d.closed {
		return gfx.ErrClosed
	}
	if !supportsRayQueries(d.caps.Backend, d.dev.Features(), d.dev.Limits()) {
		return fmt.Errorf("%w: Vulkan acceleration structures unavailable", gfx.ErrUnsupported)
	}
	return nil
}

// A layout created through the regular API cannot contain the zero binding
// type. Keep a compute-only entry for aggregate non-sampler limit checks.
var rayBinding = gfx.BindingLayout{Visibility: gfx.StageCompute}

// CreateRayLayout reserves one compute-visible acceleration structure at
// binding zero. The renderer places this layout after the frame and trace
// groups. Device.Release retires it like any other layout.
func (d *Device) CreateRayLayout() (gfx.BindGroupLayoutID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.checkRayQueries(); err != nil {
		return 0, err
	}
	l, err := d.dev.CreateBindGroupLayout(&gw.BindGroupLayoutDescriptor{
		Label: "rt.scene",
		Entries: []gputypes.BindGroupLayoutEntry{{
			Binding: 0, Visibility: gputypes.ShaderStageCompute,
			AccelerationStructure: &gputypes.AccelerationStructureBindingLayout{},
		}},
	})
	if err != nil {
		return 0, fmt.Errorf("wgpu: ray layout: %w", err)
	}
	return gfx.BindGroupLayoutID(d.layouts.Insert(layoutObj{l, []gfx.BindingLayout{rayBinding}})), nil
}

// CreateRayVertexBuffer allocates storage the compute pass can fill and
// subsequent BLAS builds can consume without a CPU round trip.
func (d *Device) CreateRayVertexBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	d.mu.Lock()
	err := d.checkRayQueries()
	d.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return d.createBuffer(desc, gputypes.BufferUsageBlasInput)
}

// CreateRayGroup enqueues a fresh scene on the render queue.
func (d *Device) CreateRayGroup(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance) (gfx.BindGroupID, error) {
	return d.CreateRayGroupCached(layout, geometry, instances, 0, nil)
}

// CreateRayGroupCached shares unchanged geometry and updates changed
// structures into separate storage so older groups remain usable.
func (d *Device) CreateRayGroupCached(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance, previous gfx.BindGroupID, reuse []uint32) (gfx.BindGroupID, error) {
	return d.createRayGroup(layout, geometry, instances, previous, reuse, nil)
}

// CreateRayGroupPatched keeps unchanged instance records on the device.
// Slots are a sorted subset of the previous scene's instance indices.
func (d *Device) CreateRayGroupPatched(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance, previous gfx.BindGroupID, slots []uint32) (gfx.BindGroupID, error) {
	if len(slots) == 0 {
		return 0, fmt.Errorf("%w: empty ray patch", gfx.ErrUnsupported)
	}
	return d.createRayGroup(layout, geometry, instances, previous, nil, slots)
}

func (d *Device) createRayGroup(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance, previous gfx.BindGroupID, reuse, slots []uint32) (gfx.BindGroupID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.checkRayQueries(); err != nil {
		return 0, err
	}
	l, ok := d.layouts.Get(core.Handle[layoutObj](layout))
	if !ok || len(l.entries) != 1 || l.entries[0] != rayBinding {
		return 0, fmt.Errorf("%w: expected a ray layout", gfx.ErrInvalidHandle)
	}
	var source *gw.RayScene
	if previous != 0 {
		old, ok := d.bindGroups.Get(core.Handle[bindGroupObj](previous))
		if !ok || old.rays.scene == nil {
			return 0, fmt.Errorf("%w: expected a live ray group", gfx.ErrInvalidHandle)
		}
		source = old.rays.scene
	}
	parts := make([]gw.RayGeometry, len(geometry))
	for i := range geometry {
		g := geometry[i]
		parts[i] = gw.RayGeometry{Vertices: g.Vertices, FirstVertex: g.FirstVertex, VertexCount: g.VertexCount}
		if g.VertexBuffer != 0 {
			buffer, ok := d.buffers.Get(core.Handle[bufferObj](g.VertexBuffer))
			if !ok {
				return 0, d.invalid(g.VertexBuffer.Resource())
			}
			parts[i].VertexBuffer = buffer.b
		}
	}
	placements := make([]gw.RayInstance, len(instances))
	for i := range instances {
		placements[i] = gw.RayInstance(instances[i])
	}
	var scene *gw.RayScene
	var err error
	if slots != nil {
		scene, err = d.dev.CreateRayScenePatched(parts, placements, source, slots)
	} else {
		scene, err = d.dev.CreateRaySceneCached(parts, placements, source, reuse)
	}
	if err != nil {
		if errors.Is(err, gw.ErrDeviceLost) {
			return 0, fmt.Errorf("%w: ray scene: %w", gfx.ErrDeviceLost, err)
		}
		return 0, fmt.Errorf("wgpu: ray scene: %w", err)
	}
	group, err := d.dev.CreateBindGroup(&gw.BindGroupDescriptor{
		Label: "rt.scene", Layout: l.l,
		Entries: []gw.BindGroupEntry{{Binding: 0, AccelerationStructure: scene}},
	})
	if err != nil {
		scene.Release()
		if errors.Is(err, gw.ErrDeviceLost) {
			return 0, fmt.Errorf("%w: ray group: %w", gfx.ErrDeviceLost, err)
		}
		return 0, fmt.Errorf("wgpu: ray group: %w", err)
	}
	return gfx.BindGroupID(d.bindGroups.Insert(bindGroupObj{g: group, rays: raySceneRef{scene}})), nil
}
