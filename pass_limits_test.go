package render

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestSharedPassLimitsBeforeAllocation(t *testing.T) {
	for _, tc := range []struct {
		cfg    Config
		reduce func(*gfx.Limits)
		want   string
	}{
		{Config{ShadowSize: 8193}, nil, "shadow atlas"},
		{Config{ProbeSize: math.MaxUint32}, nil, "environment"},
		{Config{TargetBucket: math.MaxUint32}, nil, "view bucket"},
		{Config{}, func(l *gfx.Limits) { l.MaxTextureArrayLayers = 6*(1+MaxProbes) - 1 }, "MaxTextureArrayLayers"},
		{Config{}, func(l *gfx.Limits) { l.MaxUniformBufferBindingSize = gpuFrameSize - 1 }, "MaxUniformBufferBindingSize"},
	} {
		l := gfx.BaselineLimits()
		if tc.reduce != nil {
			tc.reduce(&l)
		}
		dev := null.New(null.Config{Limits: l})
		before := dev.Counts().Creates
		r, err := New(dev, tc.cfg)
		if r != nil || !errors.Is(err, gfx.ErrUnsupported) || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q before allocation, got %v", tc.want, err)
		}
		if dev.Counts().Creates != before {
			t.Fatal("allocated before checking the pass limits")
		}
		if err := dev.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestViewLimitRetry(t *testing.T) {
	for _, target := range []gfx.ViewTarget{gfx.TargetOffscreen, gfx.TargetSurface} {
		l := gfx.BaselineLimits()
		l.MaxTextureDimension2D = 1025
		r, dev := newRenderer(t, null.Config{Limits: l, SurfaceWidth: 1025, SurfaceHeight: 32}, Config{})
		defer closeAll(t, r, dev)
		if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
			t.Fatal(err)
		}
		p := packet(nil, 0)
		v := &p.Views[0]
		v.Target = target
		draw := func(w uint32) error {
			v.Width = w
			dev.SetSurfaceSize(w, v.Height)
			return r.Render(p)
		}
		if err := draw(1025); err != nil {
			t.Fatal(err)
		}
		depth := r.views[0].depth
		if r.views[0].bw != 1025 || depth == 0 {
			t.Fatal("bucket must end at the device boundary")
		}
		for _, w := range []uint32{1026, math.MaxUint32} {
			if err := draw(w); !errors.Is(err, gfx.ErrUnsupported) || !strings.Contains(err.Error(), "MaxTextureDimension2D") {
				t.Fatalf("accepted width %d: %v", w, err)
			}
			if r.views[0].depth != depth {
				t.Fatal("bad resize discarded previous targets")
			}
		}
		if err := draw(1025); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRayTraceLimitsFollowPresetAndScale(t *testing.T) {
	l := gfx.BaselineLimits()
	l.MaxStorageBufferBindingSize = 512 * 512 * 3
	for _, scale := range []float32{1, .5} {
		r, dev := newRenderer(t, null.Config{Limits: l}, Config{ResolutionScale: scale})
		defer closeAll(t, r, dev)
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		p := packet(nil, 0)
		v := &p.Views[0]
		v.Width, v.Height = 1024, 1024
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if r.views[0].rtOut != 0 {
			t.Fatal("a raster view allocated ray tracing storage")
		}
		p.Environment.RayTracing = true
		err := r.Render(p)
		if scale == 1 {
			if !errors.Is(err, gfx.ErrUnsupported) || !strings.Contains(err.Error(), "ray tracing") {
				t.Fatalf("oversized trace: %v", err)
			}
			v.Width, v.Height = 512, 512
			err = r.Render(p)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := dev.Bytes(r.views[0].rtOut.Resource()); got != l.MaxStorageBufferBindingSize {
			t.Fatalf("trace holds %d bytes", got)
		}
		v.Width++
		before := dev.Counts().Creates
		if err := r.Render(p); !errors.Is(err, gfx.ErrUnsupported) {
			t.Fatalf("oversized trace: %v", err)
		}
		if dev.Counts().Creates != before {
			t.Fatal("allocated replacement targets for oversized trace")
		}
	}
}

type refuseBloom struct{ gfx.SurfaceDevice }

func (d refuseBloom) CreateBindGroup(desc *gfx.BindGroupDesc) (gfx.BindGroupID, error) {
	if strings.HasSuffix(desc.Label, ".bloom_down0") {
		return 0, gfx.ErrUnsupported
	}
	return d.SurfaceDevice.CreateBindGroup(desc)
}

func TestFailedTargetSetupRetry(t *testing.T) {
	for _, target := range []gfx.ViewTarget{gfx.TargetOffscreen, gfx.TargetSurface} {
		r, dev := newRenderer(t, null.Config{SurfaceWidth: 128, SurfaceHeight: 64}, Config{})
		defer closeAll(t, r, dev)
		if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
			t.Fatal(err)
		}
		p := packet(nil, 0)
		p.Views[0].Target = target
		r.dev = refuseBloom{dev}
		var live gfx.HandleCounts
		for k := range 4 {
			if err := r.Render(p); !errors.Is(err, gfx.ErrUnsupported) {
				t.Fatalf("attempt %d: %v", k, err)
			}
			if r.views[0].nativeBW != 0 || r.views[0].depth != 0 || len(r.deletion.open) != 0 {
				t.Fatal("failed view kept partial resources")
			}
			if k > 0 && dev.Stats().Live != live {
				t.Fatalf("repeated failures grew GPU use: %v -> %v", live, dev.Stats().Live)
			}
			live = dev.Stats().Live
		}
		r.dev = dev
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if r.views[0].depth == 0 || r.views[0].postGroup == 0 {
			t.Fatal("retry did not finish setup")
		}
	}
}

func TestComputePassLimits(t *testing.T) {
	l := gfx.BaselineLimits()
	l.MaxComputeWorkgroupSizeX = 32
	l.MaxComputeWorkgroupSizeY = 4
	r, dev := newRenderer(t, null.Config{Limits: l}, Config{})
	defer closeAll(t, r, dev)
	if err := r.buildCullPipelines(); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("cull: %v", err)
	}
	if err := r.buildRTPipeline(); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("trace: %v", err)
	}
	if err := r.Render(packet(nil, 0)); err != nil {
		t.Fatalf("raster: %v", err)
	}
}

// The source buffers fit. The output index buffer fits three instances
// but not four, so only the latter batch must switch to direct draws.
func TestCullOutputCapacity(t *testing.T) {
	l := gfx.BaselineLimits()
	l.MaxStorageBufferBindingSize = 256 << 10
	r, dev := newRenderer(t, null.Config{Limits: l}, Config{})
	defer closeAll(t, r, dev)
	m := cube()
	for range 5999 {
		m.Indices = append(m.Indices, 0, 1, 2)
	}
	for i := uint32(0); i < uint32(len(m.Indices)); i += 300 {
		m.Meshlets = append(m.Meshlets, gfx.Meshlet{FirstIndex: i, IndexCount: 300, Radius: 1, ConeCutoff: 1})
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{3, 4, 3} {
		if err := r.Render(packet([]gfx.MeshID{id}, n)); err != nil {
			t.Fatal(err)
		}
		if r.cull.overflow != (n == 4) || r.cull.active != (n == 3) {
			t.Fatalf("%d instances, active %v overflow %v", n, r.cull.active, r.cull.overflow)
		}
	}
}

func TestPyramidCapacityBeforeResize(t *testing.T) {
	l := gfx.BaselineLimits()
	l.MaxStorageBufferBindingSize = 256 << 10
	r, dev := newRenderer(t, null.Config{Limits: l}, Config{})
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(lodMesh(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 1)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	depth := r.views[0].depth
	p.Views[0].Width, p.Views[0].Height = 512, 512
	if err := r.Render(p); !errors.Is(err, gfx.ErrUnsupported) || !strings.Contains(err.Error(), "occlusion pyramid") {
		t.Fatalf("oversized pyramid: %v", err)
	}
	if r.views[0].depth != depth {
		t.Fatal("oversized pyramid discarded previous depth target")
	}
}
