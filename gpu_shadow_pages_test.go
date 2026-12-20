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
			want := 4
			if name == "projection" {
				p.Lights[1].Position[0] += .25
				want += 4
			}
			draw()
			if name == "eligible" {
				if got := r.GPUShadowStats().ConditionalPages; got != 12 {
					t.Fatalf("conditional pages = %d", got)
				}
			} else if got := r.ShadowCacheStats(); got.Rendered != want || got.Reused != 12-want || r.GPUShadowStats().ConditionalPages != 0 {
				t.Fatalf("expected %d CPU redraws, got %+v, GPU %+v", want, got, r.GPUShadowStats())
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
