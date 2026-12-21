package render

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// A patched scene keeps the same topology. The device receives just the
// changed instances and their sorted slots in the prior scene.
type rayPlacementDevice interface {
	gfx.IncrementalRayQueryDevice
	CreateRayGroupPatched(gfx.BindGroupLayoutID, []gfx.RayGeometry, []gfx.RayInstance, gfx.BindGroupID, []uint32) (gfx.BindGroupID, error)
}

// A replacement BLAS has a new device address, so even stationary instances
// of it must be repacked. Index all users at the last full build.
type rayPlacementEdits struct {
	first, next []uint32
	dirty       []uint32
	values      []gfx.RayInstance
}

func (e *rayPlacementEdits) index(h *hardwareRays) {
	e.first = slices.Grow(e.first[:0], len(h.geometry))[:len(h.geometry)]
	clear(e.first)
	e.next = slices.Grow(e.next[:0], len(h.instances))[:len(h.instances)]
	for i, v := range h.instances {
		e.next[i] = e.first[v.Geometry]
		e.first[v.Geometry] = uint32(i + 1)
	}
}

func (e *rayPlacementEdits) create(h *hardwareRays, dev gfx.IncrementalRayQueryDevice, refits []uint32) (gfx.BindGroupID, error) {
	if sparse, ok := dev.(rayPlacementDevice); ok && len(e.next) == len(h.instances) {
		for _, g := range refits {
			for v := e.first[g]; v != 0; v = e.next[v-1] {
				e.dirty = append(e.dirty, v-1)
			}
		}
		// A full upload is cheaper when almost every placement has changed.
		if len(e.dirty) < len(h.instances)-len(h.instances)/4 {
			slices.Sort(e.dirty)
			e.dirty = slices.Compact(e.dirty)
			e.values = slices.Grow(e.values[:0], len(e.dirty))
			for _, i := range e.dirty {
				e.values = append(e.values, h.instances[i])
			}
			return sparse.CreateRayGroupPatched(h.layout, h.geometry, e.values, h.group, e.dirty)
		}
	}
	return dev.CreateRayGroupCached(h.layout, h.geometry, h.instances, h.group, h.reuse)
}
