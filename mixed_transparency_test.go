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

func TestVulkanMixedTransparency(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(gpu bool) [][]byte {
		s := newStage(t, 64, 64, Config{GPUInstances: gpu, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		p := s.p
		p.Views = append(p.Views, p.Views[0])
		p.Views[1].View = mgl32.LookAtV(mgl32.Vec3{0, 0, -8}, mgl32.Vec3{0, 0, -4}, mgl32.Vec3{0, 1, 0})
		blend := func(color mgl32.Vec4) gfx.MaterialID {
			m, err := s.r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: color, Roughness: 1}})
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		id := s.mesh(testscene.CubeMesh())
		a, b := blend(mgl32.Vec4{1, 0, 0, .5}), blend(mgl32.Vec4{0, 0, 1, .5})
		var frames [][]byte
		for step, n := range []int{257, 1025, 2051, mixedMaxRecords - 3, 511} {
			p.Instances = p.Instances[:0]
			for i := range n {
				mat := a
				if i%97 == 0 {
					mat = b
				}
				x := float32(1)
				if i%97 == 0 || i%61 == 0 {
					x = 0
				}
				z := float32(-3) - float32((i*137)%21)/10
				p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.Scale3D(.2, .2, .03))})
			}
			if step > 0 {
				p.Billboards = []gfx.Billboard{
					{Position: mgl32.Vec3{0, 0, -3.1}, HalfSize: mgl32.Vec2{.4, .4}, Color: mgl32.Vec4{0, 1, 0, .5}},
					{Position: mgl32.Vec3{0, 0, -4}, HalfSize: mgl32.Vec2{.3, .3}, Layer: -1, Color: mgl32.Vec4{1, 1, 0, .5}},
					{Position: mgl32.Vec3{0, 0, -5}, HalfSize: mgl32.Vec2{.2, .2}, Layer: 1, Color: mgl32.Vec4{1, 0, 1, .5}},
				}
			}
			img := s.draw()
			second := make([]byte, len(img.Pix))
			if err := s.r.ReadView(1, second); err != nil {
				t.Fatal(err)
			}
			frames = append(frames, img.Pix, second)
			if step == 0 {
				checkViewSubmit(t, s.r, p, 1, true)
				p.Sun.Ambient = .1
				checkViewSubmit(t, s.r, p, 1, true)
				if got := s.r.GPUInstanceStats(); gpu && (got.Dispatches != 0 || got.ReusedViews != 2) {
					t.Fatalf("expected two retained streams after lighting change: %+v", got)
				}
				if !bytes.Equal(img.Pix, s.read().Pix) {
					t.Fatal("replaying an unlit stream changed its pixels")
				}
				for i := range p.Instances {
					p.Instances[i].Color[3] = .4
				}
				checkViewSubmit(t, s.r, p, 2, true)
				changed := s.read().Pix
				if bytes.Equal(img.Pix, changed) {
					t.Fatal("alpha change with unchanged keys was not applied")
				}
				changedSecond := make([]byte, len(second))
				if err := s.r.ReadView(1, changedSecond); err != nil {
					t.Fatal(err)
				}
				frames = append(frames, changed, changedSecond)
			}
			if !gpu {
				continue
			}
			for eye := range p.Views {
				buf := s.r.views[eye].mixed
				if buf.group == 0 || s.r.GPUInstanceStats().Dispatches < 4 {
					t.Fatalf("step %d eye %d mixed ordering inactive, failed=%v stats=%+v", step, eye, s.r.resident.mixed.failed, s.r.GPUInstanceStats())
				}
				args := make([]byte, int(binary.LittleEndian.Uint32(buf.blocksMirror))*casterDrawBytes)
				if err := s.r.dev.(gfx.BufferReader).ReadBuffer(buf.args, 0, args); err != nil {
					t.Fatal(err)
				}
				var first uint32
				for len(args) > 0 {
					draw := args[:casterDrawBytes]
					args = args[casterDrawBytes:]
					count := binary.LittleEndian.Uint32(draw[4:])
					if count == 0 {
						continue
					}
					at := 16
					if binary.LittleEndian.Uint32(draw) == 6 {
						at = 12
					}
					if binary.LittleEndian.Uint32(draw[at:]) != first {
						t.Fatalf("step %d eye %d expected first=%d, got %v", step, eye, first, draw)
					}
					first += count
				}
				if int(first) != n+len(p.Billboards) {
					t.Fatalf("step %d eye %d count=%d", step, eye, first)
				}
			}
		}
		return frames
	}
	got, want := run(true), run(false)
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("mixed step %d eye %d differs from CPU", i/2, i%2)
		}
	}
}

type refuseMixedBuffers struct{ gfx.Device }

func (d refuseMixedBuffers) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Label == "camera.mixed.args" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}

func TestMixedTransparencyFallback(t *testing.T) {
	for _, name := range []string{"missing-feature", "allocation", "commands", "idle"} {
		t.Run(name, func(t *testing.T) {
			cfg := null.Config{Features: gfx.FeatureIndirectFirstInstance}
			if name == "missing-feature" {
				cfg.Features = 0
			}
			r, d := newRenderer(t, cfg, Config{AdaptiveInstances: true, AntiAliasing: AAOff})
			defer closeAll(t, r, d)
			r.dev = pageTestDevice{Device: d}
			if name == "allocation" {
				r.dev = refuseMixedBuffers{r.dev}
			}
			id, err := r.CreateMesh(cube())
			if err != nil {
				t.Fatal(err)
			}
			makeBlend := func() gfx.MaterialID {
				m, err := r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}, Roughness: 1}})
				if err != nil {
					t.Fatal(err)
				}
				return m
			}
			first, second := makeBlend(), makeBlend()
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{id}, 1025)
			for i := range p.Instances {
				p.Instances[i].Transform = mgl32.Translate3D(0, 0, -4)
				p.Instances[i].Material = first
				if i == 0 || name == "commands" && i%2 == 1 {
					p.Instances[i].Material = second
				}
			}
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if gpu := r.views[0].mixed.group != 0; gpu != (name == "idle") || r.resident.mixed.failed != (name == "allocation") {
				t.Fatalf("GPU path=%v failed=%v stats=%+v", gpu, r.resident.mixed.failed, r.GPUInstanceStats())
			}
			if name == "idle" {
				p.Instances = p.Instances[:1]
				for range instanceTrimFrames {
					if err := r.Render(p); err != nil {
						t.Fatal(err)
					}
				}
				if r.views[0].mixed.group != 0 {
					t.Fatal("unused mixed buffers retained")
				}
			}
		})
	}
}
