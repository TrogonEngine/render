package render

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// Run exactly this test on a machine with the selected backend. A software
// adapter or silently substituted backend cannot produce a qualification.
func TestPlatformDelivery(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if testing.Short() || backend == "" || backend == gfx.BackendSoftware {
		t.Skip("choose an explicit physical backend")
	}
	s := newStage(t, 128, 96, Config{AntiAliasing: AATemporal, ResolutionScale: .5, DisableRayTracing: true, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	caps := r.Caps()
	t.Logf("%s vendor %#x device %#x features %#x", caps.String(), caps.VendorID, caps.DeviceID, caps.Features)
	if caps.Backend != backend || !physicalAdapter(caps) {
		t.Fatal("expected physical target")
	}
	t.Logf("timestamp queries %t, indirect first instance %t, multi-draw %t, BC %t, ETC2 %t, ASTC %t",
		caps.Features.Has(gfx.FeatureTimestampQuery), caps.Features.Has(gfx.FeatureIndirectFirstInstance),
		caps.Features.Has(gfx.FeatureMultiDrawIndirect), caps.Features.Has(gfx.FeatureTextureCompressionBC),
		caps.Features.Has(gfx.FeatureTextureCompressionETC2), caps.Features.Has(gfx.FeatureTextureCompressionASTC))
	p.Instances = []gfx.Instance{{MotionID: 1, Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, .04, .01, 1}), Transform: mgl32.Translate3D(0, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}
	bad := TemporalAdapter{Name: "unsupported", Backend: gfx.BackendSoftware, Generate: func(*gfx.CommandList, TemporalDispatch) error { return nil }}
	if !errors.Is(r.SetTemporalAdapter(&bad), gfx.ErrUnsupported) {
		t.Fatal("backend filter")
	}
	bad.Backend = backend
	bad.VendorID = caps.VendorID + 1
	if !errors.Is(r.SetTemporalAdapter(&bad), gfx.ErrUnsupported) {
		t.Fatal("vendor filter")
	}
	bad.VendorID = 0
	bad.Features = 1 << 31
	if !errors.Is(r.SetTemporalAdapter(&bad), gfx.ErrUnsupported) {
		t.Fatal("feature filter")
	}
	temporal, err := r.cache.Get(temporalKey())
	if err != nil {
		t.Fatal(err)
	}
	interp, err := r.cache.Get(fullscreenKey(interpolateShader, 0, gfx.FormatRGBA8Unorm))
	if err != nil {
		t.Fatal(err)
	}
	var up, generated, reset, moving int
	// Exercise the adapter contract with real GPU pipelines. No external SDK
	// or proprietary feature is inferred from these calls.
	encode := func(c *gfx.CommandList, d TemporalDispatch, pipe gfx.PipelineID) error {
		if d.Output == 0 || d.Scene == 0 || d.HDR == 0 || d.Depth == 0 || d.Previous == d.Output || d.InputWidth != 64 || d.Width != 128 || d.InputHeight != 48 || d.Height != 96 {
			t.Fatal(d)
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "provider", Color: gfx.ColorAttachment{Target: d.Output, Load: gfx.LoadClear}, Width: d.Width, Height: d.Height})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, d.FrameGroup)
		c.SetBindGroup(groupTemporalPass, d.InputGroup)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
		return nil
	}
	a := TemporalAdapter{Name: "conformance", Backend: backend, VendorID: caps.VendorID,
		Upscale: func(c *gfx.CommandList, d TemporalDispatch) error {
			up++
			if d.Reset {
				reset++
			} else if d.Motion != 0 && d.Jitter != (mgl32.Vec4{}) {
				moving++
			}
			return encode(c, d, temporal)
		},
		Generate: func(c *gfx.CommandList, d TemporalDispatch) error {
			generated++
			if d.Reset || d.OutputFormat != gfx.FormatRGBA8Unorm {
				t.Fatal("invalid history")
			}
			return encode(c, d, interp)
		}}
	if err = r.SetTemporalAdapter(&a); err != nil {
		t.Fatal(err)
	}
	base := s.draw()
	px := base.NRGBAAt(64, 48)
	if px.R < 210 || px.G > 95 || px.B >= px.G {
		t.Fatal("wrong color", px)
	}
	var times []time.Duration
	for i := range 32 {
		p.Frame++
		p.Instances[0].Transform[12] = float32(i+1) * .026
		start := time.Now()
		pic := s.draw()
		id, ok, err := r.InterpolateView(0)
		if err != nil || !ok {
			t.Fatal("pair", i, ok, err)
		}
		if i == 31 {
			raw := make([]byte, 128*96*4)
			if err = r.dev.ReadTextureRegion(id, 128, 96, raw); err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(base.Pix, pic.Pix) || raw[4*(48*128+76)] < 150 {
				t.Fatal("frozen image or empty midpoint")
			}
		}
		if err = r.dev.Wait(r.last); err != nil {
			t.Fatal(err)
		}
		times = append(times, time.Since(start))
	}
	p.Views[0].Lens.Cut = true
	s.draw()
	if _, ok, err := r.InterpolateView(0); err != nil || ok || reset < 2 || moving < 30 || generated != 32 {
		t.Fatal("history", ok, err, up, reset, moving, generated)
	}
	if err = r.SetTemporalAdapter(nil); err != nil {
		t.Fatal(err)
	}
	slices.Sort(times)
	t.Log("32 frames with capture and midpoint, wall p50/p95/p99", times[15], times[30], times[31], "center", px, "tracked bytes", r.Stats().Memory.Total)
}

func TestTemporalAdapterOutput(t *testing.T) {
	var cmd gfx.CommandList
	cmd.BeginCompute()
	cmd.EndPass()
	d := TemporalDispatch{Width: 100, Height: 80, Output: 3}
	for _, p := range []gfx.RenderPassDesc{
		{Color: gfx.ColorAttachment{Target: 2}, Width: 100, Height: 80},
		{Color: gfx.ColorAttachment{Target: 3}, Width: 50, Height: 40},
		{Color: gfx.ColorAttachment{Target: 3}, Width: 100, Height: 80},
	} {
		err := encodeAdapter(&cmd, func(c *gfx.CommandList, d TemporalDispatch) error {
			c.BeginPass(p)
			if p.Color.Target != 3 || p.Width != 100 {
				c.EndPass()
			}
			return nil
		}, d)
		if err == nil || cmd.Len() != 2 || len(cmd.Passes) != 0 {
			t.Fatalf("invalid dispatch changed command list %#v", p)
		}
	}
}

// A paravirtual Metal device can be advertised as an integrated GPU.
func physicalAdapter(c gfx.Caps) bool {
	if c.DeviceType != gfx.DeviceIntegratedGPU && c.DeviceType != gfx.DeviceDiscreteGPU {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(c.Adapter))
	for _, marker := range []string{"paravirtual", "virtual gpu", "virtualbox", "vmware", "warp", "basic render", "llvmpipe", "lavapipe", "swiftshader"} {
		if strings.Contains(name, marker) {
			return false
		}
	}
	return name != ""
}

func TestPhysicalAdapter(t *testing.T) {
	for _, name := range []string{"", "Apple Paravirtual device", "Microsoft Basic Render Driver", "WARP", "llvmpipe", "VMware SVGA"} {
		if physicalAdapter(gfx.Caps{Adapter: name, DeviceType: gfx.DeviceIntegratedGPU}) {
			t.Errorf("accepted %q as a physical GPU", name)
		}
	}
	if !physicalAdapter(gfx.Caps{Adapter: "Apple M3", DeviceType: gfx.DeviceIntegratedGPU}) ||
		physicalAdapter(gfx.Caps{Adapter: "unknown", DeviceType: gfx.DeviceVirtualGPU}) {
		t.Fatal("unexpected adapter classification")
	}
}
