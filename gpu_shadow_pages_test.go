package render

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

// Verify the actual indirect commands. The renderer never reads these back.
func checkPageCommands(t *testing.T, r *Renderer, pages, want int) {
	t.Helper()
	if got := r.GPUShadowStats(); got.ConditionalPages != uint32(pages) {
		t.Fatalf("expected %d conditional pages, got %+v, cache %+v", pages, got, r.ShadowCacheStats())
	}
	args := make([]byte, pages*pageArgumentBytes)
	if err := r.dev.(gfx.BufferReader).ReadBuffer(r.gpuCasters.pages.args, 0, args); err != nil {
		t.Fatal(err)
	}
	dirty := 0
	for i := range pages {
		record := args[i*pageArgumentBytes:]
		clear := binary.LittleEndian.Uint32(record[4:])
		groups := binary.LittleEndian.Uint32(record[16:])
		if clear > 1 || groups != clear*r.gpuCasters.active {
			t.Fatalf("page %d: clear=%d dispatch=%d", i, clear, groups)
		}
		dirty += int(clear)
	}
	if dirty != want {
		t.Fatalf("GPU dirtied %d pages, expected %d", dirty, want)
	}
}

func TestVulkanGPUShadowPages(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 128, 128, Config{
		VirtualShadows: true, GPUShadowCulling: true, GPUShadowInvalidation: true,
		GPUInstances: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true,
	})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	mesh := s.mesh(testscene.CubeMesh())
	white := mgl32.Vec4{1, 1, 1, 1}
	add := func(x, y, z, w, h float32) {
		at := mgl32.Translate3D(x, y, z).Mul4(mgl32.Scale3D(w, h, w))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Color: white, Transform: at})
	}
	add(0, -.1, 0, 3, .1)
	const left, right = -1.45, 1.45
	add(left, 6, 0, .13, .13)
	for _, x := range []float32{left, right} {
		add(x, 6, .22, .05, .05)
		p.Lights = append(p.Lights, gfx.Light{
			Type: gfx.LightSpot, Position: mgl32.Vec3{x, 8, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .19,
			Color: white.Vec3(), Intensity: 80, Range: 16, Shadows: true, Radius: -1,
		})
	}
	for len(p.Instances) < gpuCasterMinBatch {
		add(50, 6, 0, .1, .1)
	}
	draw := func(x float32) []byte {
		p.Frame++
		p.Instances[1].Transform[12] = x
		return s.draw().Pix
	}
	first := draw(left)
	if again := draw(left); !bytes.Equal(first, again) || s.r.ShadowCacheStats().Reused != 8 {
		t.Fatal("stationary atlas was not reused")
	}
	steps := []struct {
		x     float32
		dirty int
	}{{0, 4}, {.1, 0}, {right, 4}, {left, 8}}
	var cached [][]byte
	for _, step := range steps {
		cached = append(cached, draw(step.x))
		checkPageCommands(t, s.r, 8, step.dirty)
	}
	if bytes.Equal(cached[0], first) {
		t.Fatal("moving the caster did not change the floor")
	}
	// A camera-only revision keeps all caster jobs, including the slots
	// needed by the next changed frame. It should emit no shadow work.
	revised := func(revision uint64) {
		t.Helper()
		if drawn, err := s.r.RenderIfChanged(p, revision); err != nil || !drawn {
			t.Fatalf("drawn=%t, err=%v", drawn, err)
		}
	}
	revised(1)
	oldView := p.Views[0].View
	p.Views[0].View[12] += .01
	revised(1)
	if s.r.GPUInstanceStats().Reused != uint32(len(p.Instances)) || s.r.GPUShadowStats().Layers != 0 || s.r.ShadowCacheStats().Reused != 8 || s.r.gpuCasters.active == 0 {
		t.Fatalf("camera-only change: instances %+v, casters %+v, cache %+v", s.r.GPUInstanceStats(), s.r.GPUShadowStats(), s.r.ShadowCacheStats())
	}
	p.Instances[1].Transform[12] = 0
	revised(2)
	checkPageCommands(t, s.r, 8, 4)
	p.Views[0].View = oldView
	s.r.cfg.NoShadowCache = true
	s.r.cfg.GPUInstances = false
	for i, step := range steps {
		if !bytes.Equal(draw(step.x), cached[i]) {
			t.Fatalf("x=%g: GPU page invalidation differs from full redraw", step.x)
		}
	}
}

func TestVulkanGPUShadowPoses(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 128, 128, Config{VirtualShadows: true, GPUShadowCulling: true, GPUShadowInvalidation: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := poseCones(t, s.r, 768)
	p.Views = s.p.Views
	s.p = p
	s.draw()
	p.Joints[1][12] = .125
	s.draw()
	checkPageCommands(t, s.r, 12, 4)
	// Grow the change buffer and exercise the workgroup's strided loop.
	for i := 0; i < len(p.Instances); i += 3 {
		p.Morphs[i].Weight = .4
	}
	s.draw()
	checkPageCommands(t, s.r, 12, 4)
	p.Instances[767].Transform[12] = 0
	s.draw()
	checkPageCommands(t, s.r, 12, 8)
}

type pageTestDevice struct {
	gfx.Device
	refuse bool
}

func (d pageTestDevice) Caps() gfx.Caps {
	caps := d.Device.Caps()
	caps.Backend = gfx.BackendVulkan
	return caps
}

func (d pageTestDevice) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if d.refuse && desc.Label == "page.args" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}

func TestGPUShadowPageFallback(t *testing.T) {
	for _, name := range []string{"unsupported", "allocation", "mixed", "projection", "eligible"} {
		t.Run(name, func(t *testing.T) {
			r, d := newRenderer(t, null.Config{Lag: 2}, Config{VirtualShadows: true, ShadowSize: 128, GPUShadowCulling: true, GPUShadowInvalidation: true})
			defer closeAll(t, r, d)
			if name != "unsupported" {
				r.dev = pageTestDevice{d, name == "allocation"}
			}
			p := poseCones(t, r, 768)
			if name == "mixed" {
				mesh, err := r.CreateMesh(cube())
				if err != nil {
					t.Fatal(err)
				}
				p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Transform: mgl32.Translate3D(0, 0, -16)})
			}
			draw := func() {
				t.Helper()
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
			}
			draw()
			p.Joints[1][12] = .125
			if name == "projection" {
				p.Lights[1].Position[0] += .25
			}
			draw()
			gpu, cache := r.GPUShadowStats(), r.ShadowCacheStats()
			switch name {
			case "unsupported", "allocation":
				if cache.Rendered != 4 || cache.Reused != 8 || gpu.ConditionalPages != 0 {
					t.Fatalf("expected 4 CPU redraws, got %+v, GPU %+v", cache, gpu)
				}
			case "projection":
				if gpu.ConditionalPages != 8 || cache.Rendered != 4 {
					t.Fatalf("moving one light should preserve eight GPU tests, got %+v, GPU %+v", cache, gpu)
				}
			default:
				if gpu.ConditionalPages != 12 || int(gpu.Candidates) != len(p.Instances) {
					t.Fatalf("expected every caster covered, got %+v", gpu)
				}
			}
			if (name == "allocation") != r.gpuCasters.pages.failed {
				t.Fatalf("unexpected page allocation state")
			}
			draw()
			if got := r.ShadowCacheStats().Reused; got != 12 {
				t.Fatalf("stationary pages reused = %d", got)
			}
		})
	}
}

// Exhausting the GPU upload budget must check the buffered changes and
// continue to test subsequent boxes using the ordinary CPU path.
func TestGPUShadowPageOverflow(t *testing.T) {
	s := shadowCache{deferPages: true}
	s.layers[0] = shadowLayer{valid: true, vp: mgl32.Ident4()}
	s.layers[1] = shadowLayer{valid: true, vp: mgl32.Translate3D(-10, 0, 0)}
	for range maxPageBoxes {
		s.addChange(shadowBox{})
	}
	if !s.deferPages || !s.layers[0].valid {
		t.Fatal("early flush")
	}
	s.addChange(shadowBox{center: mgl32.Vec3{10, 0, 0}})
	if s.deferPages || s.layers[0].valid || !s.layers[1].valid {
		t.Fatal("buffered changes were not flushed selectively")
	}
	s.invalidateMoved()
	if s.layers[1].valid || !s.exhausted {
		t.Fatal("overflow change ignored")
	}
}

// The moving caster is outside the camera, so changes in the floor
// image can only come from the shadows. A single-instance floor batch
// must not accidentally write into retained depth layers.
func TestVulkanGPUShadowCascades(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	for _, mode := range []string{"sun", "fixed", "virtual"} {
		t.Run(mode, func(t *testing.T) {
			s := newStage(t, 128, 128, Config{Cascades: 2, VirtualShadows: mode == "virtual", GPUShadowCulling: true, GPUShadowInvalidation: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true, DisableRayTracing: true})
			p := s.p
			p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
			white := mgl32.Vec4{1, 1, 1, 1}
			p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: white.Vec3(), Shadows: true, ShadowDistance: 10}
			floor := s.mesh(testscene.CubeMesh())
			mesh := s.mesh(testscene.CubeMesh())
			p.Instances = append(p.Instances, gfx.Instance{Mesh: floor, Color: white, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(3, .1, 3))})
			for i := range gpuCasterMinBatch {
				x := float32(100 + i)
				if i == 0 {
					x = 0
				}
				p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Color: white, Transform: mgl32.Translate3D(x, 6, 0).Mul4(mgl32.Scale3D(.2, .2, .2))})
			}
			if mode != "sun" {
				p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 8, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .25, Color: white.Vec3(), Intensity: 80, Range: 16, Shadows: true, Radius: -1}}
			}
			draw := func(x float32) []byte { p.Frame++; p.Instances[1].Transform[12] = x; return s.draw().Pix }
			first := draw(0)
			n := 2 + s.r.views[0].slots
			if s.r.GPUShadowStats().Batches != 2 || s.r.GPUShadowStats().Candidates != 257 {
				t.Fatal(s.r.GPUShadowStats())
			}
			gone := draw(80)
			checkPageCommands(t, s.r, n, n)
			if bytes.Equal(gone, first) {
				t.Fatal("moving caster did not change shadow")
			}
			if !bytes.Equal(gone, draw(81)) {
				t.Fatal("retained surface changed")
			}
			checkPageCommands(t, s.r, n, 0)
			if !bytes.Equal(first, draw(0)) {
				t.Fatal("returning caster did not restore shadow")
			}
			checkPageCommands(t, s.r, n, n)
			// Replace the sun projections. Local maps must continue to
			// issue indirect commands even while the cascades redraw.
			p.Sun.Direction[0] = .04
			changed := draw(.2)
			if got := s.r.ShadowCacheStats().Rendered; got != 2 {
				t.Fatal("new sun projections", got)
			}
			if n > 2 {
				checkPageCommands(t, s.r, n-2, n-2)
			}
			s.r.cfg.NoShadowCache = true
			if !bytes.Equal(changed, draw(.2)) {
				t.Fatal("mixed projection update differs from full redraw")
			}
			p.Sun.Direction[0] = 0
			if !bytes.Equal(first, draw(0)) || !bytes.Equal(gone, draw(80)) {
				t.Fatal("cached sun differs from full redraw")
			}
		})
	}
}

// The instance buffer stays the same size while a growing number of
// distinct draw ranges needs more indirect slots. Losing an old group
// must not leave a stale binding or stale draw in the next submission.
func TestGPUShadowSmallBatches(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{Cascades: 2, ShadowSize: 128, GPUShadowCulling: true, GPUShadowInvalidation: true})
	defer closeAll(t, r, d)
	r.dev = pageTestDevice{Device: d}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Sun.Shadows = true
	draw := func() {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	var instance gfx.BufferID
	var oldCapacity uint64
	for i := range 9 {
		mesh, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Transform: mgl32.Translate3D(float32(i), 0, -3)})
		draw()
		if instance != 0 && instance != r.instBuf {
			t.Fatal("expected only draw capacity to change")
		}
		instance = r.instBuf
		if got := r.gpuCasters.slots; got < uint64(i+1) || got < oldCapacity {
			t.Fatal("slot capacity", got)
		} else {
			oldCapacity = got
		}
		p.Instances[i].Transform[12] += .5
		draw()
		if got := r.GPUShadowStats(); got.ConditionalPages != 2 || got.Batches != uint32(i+1) || got.Candidates != uint32(i+1) {
			t.Fatal(i, got)
		}
	}
	// Force one CPU-only caster by lowering the workgroup budget. Every
	// layer must be resolved on the CPU before any direct draw is issued.
	r.limits.MaxComputeWorkgroupsPerDimension = 8
	p.Instances[0].Transform[12] += .5
	draw()
	if got := r.GPUShadowStats(); got.ConditionalPages != 0 || got.Batches != 8 || r.ShadowCacheStats().Rendered == 0 {
		t.Fatal(got, r.ShadowCacheStats())
	}
}

func TestVulkanShadowPagesAcrossViews(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 128, 128, Config{VirtualShadows: true, GPUShadowCulling: true, GPUShadowInvalidation: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := poseCones(t, s.r, 768)
	p.Views = append(p.Views[:0], s.p.Views[0], s.p.Views[0])
	p.Views[1].View[12] += .25
	s.p = p
	s.draw()
	p.Joints[1][12] = .125
	read := func() []byte {
		first := s.draw().Pix
		both := make([]byte, 2*len(first))
		copy(both, first)
		if err := s.r.ReadView(1, both[len(first):]); err != nil {
			t.Fatal(err)
		}
		return both
	}
	cached := read()
	checkPageCommands(t, s.r, 12, 4)
	if s.r.ShadowCacheStats().Reused != 12 {
		t.Fatalf("second camera did not reuse the shared atlas: %+v", s.r.ShadowCacheStats())
	}
	s.r.cfg.NoShadowCache = true
	if !bytes.Equal(cached, read()) {
		t.Fatal("multi-camera atlas differs from full redraw")
	}
}
