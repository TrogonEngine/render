package wgpu

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/internal/gpulimits"
	"github.com/trogonengine/render/internal/gpupolicy"
)

// testBackend is the backend device tests run on: GOD3_GFX_BACKEND, or the
// software backend, which needs no driver.
func testBackend() gfx.Backend {
	if b := os.Getenv("GOD3_GFX_BACKEND"); b != "" {
		return gfx.Backend(b)
	}
	return gfx.BackendSoftware
}

func openTest(t testing.TB) *Device {
	t.Helper()
	d, err := Open(Config{Backend: testBackend()})
	if errors.Is(err, gfx.ErrNoAdapter) {
		t.Skipf("no %s adapter: %v", testBackend(), err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLimitsRoundTrip(t *testing.T) {
	g := gputypes.DefaultLimits()
	back := toLimits(gpulimits.FromLimits(g))
	back.MaxPushConstantSize = g.MaxPushConstantSize // not carried: not a WebGPU limit
	if !reflect.DeepEqual(back, g) {
		t.Fatalf("round trip changed limits:\n got %+v\nwant %+v", back, g)
	}
	// gfx's baseline is gputypes' default set.
	if gpulimits.FromLimits(g) != gfx.BaselineLimits() {
		t.Fatalf("baseline differs from gputypes.DefaultLimits:\n%+v\n%+v", gpulimits.FromLimits(g), gfx.BaselineLimits())
	}
}

// The Metal adapter reports MaxNonSamplerBindings = 0; clamping must
// request 0 instead of the default, or RequestDevice fails (S0).
func TestClampForMetalAdapter(t *testing.T) {
	ad := gputypes.DefaultLimits()
	ad.MaxNonSamplerBindings = 0
	got, changed := requestedLimits(gfx.BackendMetal, gpulimits.FromLimits(ad), false)
	req := toLimits(got)
	if req.MaxNonSamplerBindings != 0 || len(changed) != 1 {
		t.Fatalf("request %+v, changed %v", req, changed)
	}
}

func TestStorageBindingsWidened(t *testing.T) {
	for _, tc := range []struct {
		b    gfx.BindingLayout
		want gputypes.ShaderStage
	}{
		{gfx.BindingLayout{Type: gfx.BindingStorageBuffer, Visibility: gfx.StageFragment},
			gputypes.ShaderStageVertex | gputypes.ShaderStageFragment},
		{gfx.BindingLayout{Type: gfx.BindingReadOnlyStorageBuffer, Visibility: gfx.StageFragment},
			gputypes.ShaderStageVertex | gputypes.ShaderStageFragment},
		{gfx.BindingLayout{Type: gfx.BindingUniformBuffer, Visibility: gfx.StageFragment},
			gputypes.ShaderStageFragment},
		{gfx.BindingLayout{Type: gfx.BindingStorageBuffer, Visibility: gfx.StageCompute},
			gputypes.ShaderStageCompute},
	} {
		if got := bindingVisibility(tc.b); got != tc.want {
			t.Errorf("%+v: visibility %v, want %v", tc.b, got, tc.want)
		}
	}
}

func TestCompareFunctionValues(t *testing.T) {
	pairs := map[gfx.CompareFunction]gputypes.CompareFunction{
		gfx.CompareNever: gputypes.CompareFunctionNever, gfx.CompareLess: gputypes.CompareFunctionLess,
		gfx.CompareEqual: gputypes.CompareFunctionEqual, gfx.CompareLessEqual: gputypes.CompareFunctionLessEqual,
		gfx.CompareGreater: gputypes.CompareFunctionGreater, gfx.CompareNotEqual: gputypes.CompareFunctionNotEqual,
		gfx.CompareGreaterEqual: gputypes.CompareFunctionGreaterEqual, gfx.CompareAlways: gputypes.CompareFunctionAlways,
	}
	for g, w := range pairs {
		if compareFunction(g) != w {
			t.Errorf("%d maps to %v, want %v", g, compareFunction(g), w)
		}
	}
}

func TestUnknownBackend(t *testing.T) {
	if _, err := Open(Config{Backend: "vga"}); !errors.Is(err, gfx.ErrUnknownBackend) {
		t.Fatalf("Open = %v", err)
	}
}

// drawTarget records a clear-only pass and a triangle draw with a state
// change repeated, so the state cache has something to skip.
func triangleSetup(t testing.TB, d *Device) (tex gfx.TextureID, l *gfx.CommandList, free func()) {
	t.Helper()
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "rt", Width: 16, Height: 16, Format: gfx.FormatRGBA8Unorm,
		Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := d.CreateShader(&gfx.ShaderDesc{Label: "tri", WGSL: `
@vertex fn vs(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    var p = array<vec2<f32>, 3>(vec2(-1.0, -1.0), vec2(3.0, -1.0), vec2(-1.0, 3.0));
    return vec4<f32>(p[i], 0.0, 1.0);
}
@fragment fn fs() -> @location(0) vec4<f32> { return vec4<f32>(1.0, 0.5, 0.0, 1.0); }
`})
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := d.CreatePipeline(&gfx.PipelineDesc{Label: "tri", Shader: sh, VertexEntry: "vs", FragmentEntry: "fs",
		ColorFormat: gfx.FormatRGBA8Unorm})
	if err != nil {
		t.Fatal(err)
	}
	l = &gfx.CommandList{}
	l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: tex, Clear: gfx.Color{A: 1}}})
	l.SetPipeline(pipe)
	l.SetPipeline(pipe) // redundant: skipped
	l.Draw(3, 1, 0, 0)
	l.EndPass()
	return tex, l, func() {
		for _, r := range []gfx.Resource{pipe.Resource(), sh.Resource(), tex.Resource()} {
			if err := d.Release(r); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestDeviceDrawsAndReadsBack(t *testing.T) {
	d := openTest(t)
	c := d.Caps()
	t.Logf("%s", c.String())
	tex, l, free := triangleSetup(t, d)
	idx, err := d.Submit(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Wait(idx); err != nil {
		t.Fatal(err)
	}
	if d.Completed() < idx {
		t.Fatalf("Completed %d < %d after Wait", d.Completed(), idx)
	}
	px := make([]byte, 16*16*4)
	if err := d.ReadTexture(tex, px); err != nil {
		t.Fatal(err)
	}
	if px[0] != 255 || px[1] < 127 || px[1] > 128 || px[2] != 0 || px[3] != 255 {
		t.Fatalf("pixel = %v, want orange", px[:4])
	}
	s := d.Stats()
	if s.Skipped != 1 || s.Draws != 1 || s.Live.Total() != 3 {
		t.Fatalf("stats %+v", s)
	}
	free()
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestCloseReportsLeaks(t *testing.T) {
	d := openTest(t)
	if _, err := d.CreateBuffer(&gfx.BufferDesc{Label: "leak", Size: 64, Usage: gfx.BufferUniform}); err != nil {
		t.Fatal(err)
	}
	err := d.Close()
	if !errors.Is(err, gfx.ErrLeakedHandles) {
		t.Fatalf("Close = %v, want ErrLeakedHandles", err)
	}
	t.Log(err)
}

// A released device can be replaced by a new one on the same backend and
// rendering continues (S0: rebuild is possible at the wgpu level).
func TestReopenAfterClose(t *testing.T) {
	for i := range 2 {
		d := openTest(t)
		tex, l, free := triangleSetup(t, d)
		if _, err := d.Submit(l); err != nil {
			t.Fatalf("device %d: %v", i, err)
		}
		px := make([]byte, 16*16*4)
		if err := d.ReadTexture(tex, px); err != nil || px[0] != 255 {
			t.Fatalf("device %d: readback %v %v", i, err, px[:4])
		}
		free()
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvalidHandles(t *testing.T) {
	d := openTest(t)
	defer d.Close()
	if err := d.Release(gfx.BufferID(12345).Resource()); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("Release = %v", err)
	}
	var l gfx.CommandList
	l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: 99}})
	l.EndPass()
	if _, err := d.Submit(&l); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("Submit = %v", err)
	}
	if err := d.WriteBuffer(7, 0, make([]byte, 4)); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Fatalf("WriteBuffer = %v", err)
	}
}

// BenchmarkSubmit measures recording and submitting a frame of 2,000 draws
// through the backend, with allocations (decision 0024). The library's
// own allocations dominate; this package's translation adds none per draw.
// Set GOD3_GFX_BACKEND to measure a GPU backend.
func BenchmarkSubmit(b *testing.B) {
	d := openTest(b)
	defer d.Close()
	_, l, free := triangleSetup(b, d)
	defer free()
	draw := l.Cmds[3]
	l.Cmds = l.Cmds[:3]
	for range 2000 {
		l.Cmds = append(l.Cmds, draw)
	}
	l.EndPass()
	b.ReportAllocs()
	for b.Loop() {
		idx, err := d.Submit(l)
		if err != nil {
			b.Fatal(err)
		}
		if err := d.Wait(idx); err != nil {
			b.Fatal(err)
		}
	}
}

// logCounter counts the library's log records at warning level and above.
type logCounter struct {
	mu   sync.Mutex
	errs []string
	warn int
}

func (h *logCounter) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }
func (h *logCounter) WithAttrs([]slog.Attr) slog.Handler           { return h }
func (h *logCounter) WithGroup(string) slog.Handler                { return h }
func (h *logCounter) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Level >= slog.LevelError {
		h.errs = append(h.errs, r.Message)
	} else {
		h.warn++
	}
	return nil
}

func (h *logCounter) errors() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.errs...)
}

// validationOn reports whether the Vulkan validation tests should run:
// GOD3_GFX_BACKEND=vulkan and GOD3_GFX_DEBUG=1 (CI installs the layers).
func validationOn(t *testing.T) {
	t.Helper()
	if testBackend() != gfx.BackendVulkan || os.Getenv("GOD3_GFX_DEBUG") != "1" {
		t.Skip("needs GOD3_GFX_BACKEND=vulkan and GOD3_GFX_DEBUG=1 with the Vulkan validation layers")
	}
}

// A positive control for the leak check: destroying the device while a
// buffer is alive (S0, bug 1) must reach our logger as a validation error.
// If this fails, the layers are not loaded and "no validation errors"
// proves nothing.
func TestValidationReportsLiveChildren(t *testing.T) {
	validationOn(t)
	log := &logCounter{}
	d, err := Open(Config{Backend: gfx.BackendVulkan, Debug: true, Logger: slog.New(log)})
	if err != nil {
		t.Fatal(err)
	}
	buf, err := d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "child", Size: 64, Usage: gw.BufferUsageCopyDst})
	if err != nil {
		t.Fatal(err)
	}
	d.dev.Release() // wrong order on purpose
	buf.Release()
	d.ad.Release()
	d.inst.Release()
	errs := log.errors()
	if len(errs) == 0 {
		t.Fatal("no validation error for a device destroyed with a live buffer: the validation layers are not active")
	}
	t.Logf("validation reported %d errors, first: %.200s", len(errs), errs[0])
}

// Every object is released before the device: no validation error from
// a full draw, readback and Close.
func TestCleanCloseUnderValidation(t *testing.T) {
	validationOn(t)
	log := &logCounter{}
	d, err := Open(Config{Backend: gfx.BackendVulkan, Debug: true, Logger: slog.New(log)})
	if err != nil {
		t.Fatal(err)
	}
	tex, l, free := triangleSetup(t, d)
	if _, err := d.Submit(l); err != nil {
		t.Fatal(err)
	}
	if err := d.ReadTexture(tex, make([]byte, 16*16*4)); err != nil {
		t.Fatal(err)
	}
	free()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if errs := log.errors(); len(errs) != 0 {
		t.Fatalf("%d validation errors, first: %s", len(errs), errs[0])
	}
}

func TestBelowBaselineMessage(t *testing.T) {
	l := gfx.BaselineLimits()
	l.MaxNonSamplerBindings = 0
	if err := gpulimits.CheckBaseline("optional", l); err != nil {
		t.Fatal(err)
	}
	l.MaxBindGroups = 3
	l.MinUniformBufferOffsetAlignment = 512
	err := gpulimits.CheckBaseline("limited adapter", l)
	if !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
	for _, want := range []string{"limited adapter", "MaxBindGroups: wanted 4, got 3", "MinUniformBufferOffsetAlignment: wanted 256, got 512"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
	t.Log(err)
}

func TestVulkanLimitsUseAdapterCapacity(t *testing.T) {
	base := gfx.BaselineLimits()
	high := base
	high.MaxBindGroups *= 2
	high.MaxStorageBuffersPerShaderStage *= 2
	high.MinUniformBufferOffsetAlignment /= 2
	got, changed := requestedLimits(gfx.BackendVulkan, high, false)
	if got != high || len(changed) != 0 {
		t.Fatalf("lost Vulkan capacity: %+v, changes %v", got, changed)
	}
	if portable, _ := requestedLimits(gfx.BackendSoftware, high, false); portable != base {
		t.Fatalf("software request changed: %+v", portable)
	}
	if portable, _ := requestedLimits(gfx.BackendVulkan, high, true); portable != base {
		t.Fatalf("a baseline device asked for more: %+v", portable)
	}
	low := base
	low.MaxBindGroups--
	got, _ = requestedLimits(gfx.BackendVulkan, low, false)
	if !errors.Is(gpulimits.CheckBaseline("limited Vulkan", got), gfx.ErrUnsupported) {
		t.Fatal("accepted a device below the built-in passes' requirements")
	}
}

func TestGrantedCapabilities(t *testing.T) {
	d := openTest(t)
	defer d.Close()
	caps := d.Caps()
	// The storage features come from Vulkan itself, not from WebGPU's list.
	const storage = gfx.FeatureNativeStorage | gfx.FeatureNativeStorageRead
	write, read := d.dev.VulkanStorageFeatures()
	if caps.Features&^storage != fromFeatures(d.dev.Features()) || caps.Limits != gpulimits.FromLimits(d.dev.Limits()) ||
		(caps.Features&gfx.FeatureNativeStorage != 0) != write || (caps.Features&gfx.FeatureNativeStorageRead != 0) != read {
		t.Fatal("caps differ from the logical device")
	}
	want := gw.DeviceDescriptor{RequiredFeatures: d.ad.Features() & gpupolicy.OptionalFeatures}
	requestRayQueries(&want, caps.Backend, d.ad)
	if d.devDesc.RequiredFeatures != want.RequiredFeatures {
		t.Fatalf("requested %#x, want supported features %#x", d.devDesc.RequiredFeatures, want.RequiredFeatures)
	}
	if caps.Backend == gfx.BackendVulkan && caps.Limits != gpulimits.FromLimits(d.ad.Limits()) {
		t.Fatal("Vulkan device did not receive adapter limits")
	}
	t.Logf("enabled=%#x, max bind groups=%d, storage buffers/stage=%d", caps.Features, caps.Limits.MaxBindGroups, caps.Limits.MaxStorageBuffersPerShaderStage)
}
