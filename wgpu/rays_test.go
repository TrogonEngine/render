//go:build trogon_rayquery && !rust && !(js && wasm)

package wgpu

import (
	"errors"
	"testing"

	"github.com/gogpu/gputypes"
	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

func TestRayQueryRequirements(t *testing.T) {
	available := gputypes.Features(gputypes.FeatureRayQuery)
	limits := gputypes.Limits{MaxBlasGeometryCount: 1, MaxBlasPrimitiveCount: 1,
		MaxTlasInstanceCount: 1, MaxAccelerationStructuresPerShaderStage: 1}
	if !supportsRayQueries(gfx.BackendVulkan, available, limits) ||
		supportsRayQueries(gfx.BackendSoftware, available, limits) ||
		supportsRayQueries(gfx.BackendVulkan, 0, limits) ||
		supportsRayQueries(gfx.BackendVulkan, available, gputypes.DefaultLimits()) {
		t.Fatal("expected the Vulkan ray-query feature and usable acceleration structure limits")
	}
}

func TestRayGroupLifetime(t *testing.T) {
	d := openTest(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	layout, err := d.CreateRayLayout()
	if d.caps.Backend != gfx.BackendVulkan || !d.ad.Features().Contains(gputypes.FeatureRayQuery) {
		if !errors.Is(err, gfx.ErrUnsupported) || layout != 0 {
			t.Fatalf("unsupported layout %v, %v", layout, err)
		}
		if _, err := d.CreateRayGroup(0, nil, nil); !errors.Is(err, gfx.ErrUnsupported) {
			t.Fatalf("unsupported group: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("building native ray groups on %s", d.caps.Adapter)
	defer func() {
		if err := d.Release(layout.Resource()); err != nil {
			t.Error(err)
		}
	}()
	if _, err := d.CreateRayGroup(0, nil, nil); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("invalid layout: %v", err)
	}
	if _, err := d.CreateRayGroup(layout, nil, nil); err == nil {
		t.Fatal("accepted empty scene")
	}
	parts := []gfx.RayGeometry{{Vertices: [][3]float32{{-1, -1, 0}, {1, -1, 0}, {0, 1, 0}}}}
	placements := []gfx.RayInstance{{Transform: [12]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0}, CustomData: 7}}
	for range 2 {
		id, err := d.CreateRayGroup(layout, parts, placements)
		if err != nil {
			t.Fatal(err)
		}
		if live := d.Stats().Live; live[gfx.KindBindGroupLayout] != 1 || live[gfx.KindBindGroup] != 1 {
			t.Errorf("missing live handles: %v", live)
		}
		empty := []gfx.RayGeometry{{}}
		changed, err := d.CreateRayGroupCached(layout, empty, placements, id, []uint32{1})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Release(id.Resource()); err != nil {
			t.Fatal(err)
		}
		if _, err := d.CreateRayGroupCached(layout, empty, placements, id, []uint32{1}); !errors.Is(err, gfx.ErrInvalidHandle) {
			t.Fatalf("released source accepted: %v", err)
		}
		if err := d.Release(changed.Resource()); err != nil {
			t.Fatal(err)
		}
		if err := d.Release(id.Resource()); !errors.Is(err, gfx.ErrInvalidHandle) {
			t.Fatalf("retired group: %v", err)
		}
	}
}

func TestRayFeatureRetry(t *testing.T) {
	base := gw.DeviceDescriptor{RequiredFeatures: gputypes.Features(gputypes.FeatureTimestampQuery)}
	enhanced := base
	enhanced.RequiredFeatures |= gputypes.Features(gputypes.FeatureRayQuery)
	enhanced.RequiredLimits.MaxTlasInstanceCount = 100
	var calls int
	request := func(desc *gw.DeviceDescriptor) (*gw.Device, error) {
		calls++
		if desc.RequiredFeatures.Contains(gputypes.FeatureRayQuery) {
			return nil, errors.New("unsupported option")
		}
		if desc.RequiredFeatures != base.RequiredFeatures || desc.RequiredLimits.MaxTlasInstanceCount != 0 {
			t.Fatal("did not restore baseline request")
		}
		return new(gw.Device), nil
	}
	if _, err := requestWithFallback(request, &enhanced, base); err != nil || calls != 2 || enhanced.RequiredFeatures != base.RequiredFeatures {
		t.Fatal(calls, enhanced.RequiredFeatures, err)
	}
}
