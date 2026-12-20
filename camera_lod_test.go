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

func cameraLodMesh() *gfx.MeshData {
	m := testscene.CubeMesh()
	m.LODs = []gfx.MeshLOD{{Indices: m.Indices[:18], Error: .04}, {Indices: m.Indices[:6], Error: .1}}
	return m
}

func TestVulkanCameraLOD(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(enabled bool) [][]byte {
		s := newStage(t, 160, 120, Config{GPUInstances: enabled, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		id := s.mesh(cameraLodMesh())
		p := s.p
		mat := s.unlit(mgl32.Vec4{1, 0, 0, 1})
		for i := range 261 {
			x := float32(i * 40)
			z := float32(-3)
			if i%3 == 1 {
				z = -9
			} else if i%3 == 2 {
				z = -28
			}
			p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(x, 0, z)})
		}
		_ = s.draw()
		var frames [][]byte
		for step := range 4 {
			if step == 3 {
				p.Views = append(p.Views, p.Views[0])
				p.Views[1].View[14] = float32(25)
			} else {
				p.Views[0].View[12] = float32(-40 * step)
			}
			checkViewSubmit(t, s.r, p, 1, true)
			if enabled {
				g := &s.r.resident.levels
				if g.active != 261 || step != 0 && s.r.GPUInstanceStats().Reused != 261 {
					t.Fatalf("step %d active=%d failed=%v caps=%+v stats=%+v", step, g.active, g.failed, s.r.dev.Caps().Features, s.r.GPUInstanceStats())
				}
				data := make([]byte, g.active*casterDrawBytes)
				if err := s.r.dev.(gfx.BufferReader).ReadBuffer(g.args, 0, data); err != nil {
					t.Fatal(err)
				}
				for i, j := range s.r.order {
					record := data[i*casterDrawBytes:]
					level, _ := s.r.InstanceLevel(int(j))
					count := []uint32{36, 18, 6}[level]
					if binary.LittleEndian.Uint32(record) != count || binary.LittleEndian.Uint32(record[16:]) != uint32(i) {
						t.Fatalf("step %d instance %d command %v want level %d", step, i, record[:20], level)
					}
				}
			}
			frames = append(frames, s.read().Pix)
		}
		return frames
	}
	got, want := run(true), run(false)
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("step %d pixels differ", i)
		}
	}
}

func TestResidentAdaptiveCulling(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AdaptiveInstances: true, AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	r.dev = pageTestDevice{Device: d}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1024)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(0, 0, -4)
	}
	checkViewSubmit(t, r, p, 1, true)
	if !r.resident.direct || r.GPUInstanceStats().Dispatches != 0 {
		t.Fatal("dense batch should draw directly", r.GPUInstanceStats())
	}
	p.Views[0].View[12] = 100
	checkViewSubmit(t, r, p, 1, true)
	if r.resident.direct || r.GPUInstanceStats().Dispatches != 2 {
		t.Fatal("sparse view should compact", r.GPUInstanceStats())
	}
}

func TestVulkanCameraTransparency(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(enabled bool) [][]byte {
		s := newStage(t, 80, 80, Config{GPUInstances: enabled, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		id := s.mesh(testscene.CubeMesh())
		mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}, Roughness: 1}})
		if err != nil {
			t.Fatal(err)
		}
		p := s.p
		for i := range 513 {
			x := float32(i * 100)
			z := float32(-3)
			color := mgl32.Vec4{0, 1, 0, 1}
			switch i {
			case 0:
				color = mgl32.Vec4{1, 0, 0, 1}
				z = -2
			case 101:
				x = 0
			case 512:
				x = 0
				color = mgl32.Vec4{0, 0, 1, 1}
			}
			p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Material: mat, Color: color, Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.Scale3D(1, 1, .1))})
		}
		first := s.draw().Pix
		if enabled && !s.r.resident.sortActive {
			t.Fatalf("GPU ordering inactive: failed=%v stats=%+v", s.r.resident.sortFailed, s.r.GPUInstanceStats())
		}
		p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 0, -7}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
		second := s.draw().Pix
		p.Instances[101].Color = mgl32.Vec4{1, 1, 0, 1}
		third := s.draw().Pix
		return [][]byte{first, second, third}
	}
	got, want := run(true), run(false)
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("step %d transparency mismatch", i)
		}
	}
	if bytes.Equal(got[0], got[1]) || bytes.Equal(got[1], got[2]) {
		t.Fatal("ordering test did not change the image")
	}
}

type rejectCameraLOD struct{ gfx.Device }

func (d rejectCameraLOD) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Label == "camera.lod.args" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}

func TestResidentCameraLODFallback(t *testing.T) {
	for _, name := range []string{"missing-feature", "allocation", "too-many-views", "toggle"} {
		t.Run(name, func(t *testing.T) {
			cfg := null.Config{Lag: 2, Features: gfx.FeatureIndirectFirstInstance | gfx.FeatureMultiDrawIndirect}
			if name == "missing-feature" {
				cfg.Features = 0
			}
			r, d := newRenderer(t, cfg, Config{GPUInstances: true, AntiAliasing: AAOff})
			defer closeAll(t, r, d)
			if name == "allocation" {
				r.dev = rejectCameraLOD{Device: d}
			}
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}
			id, err := r.CreateMesh(lodMesh(false))
			if err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{id}, 256)
			for i := range p.Instances {
				p.Instances[i].Transform = mgl32.Translate3D(0, 0, -500)
			}
			checkViewSubmit(t, r, p, 1, true)
			if name == "too-many-views" || name == "toggle" {
				if r.resident.levels.active != 256 {
					t.Fatal("expected GPU levels")
				}
				if name == "toggle" {
					if err := r.SetSceneOptions(SceneOptions{}); err != nil {
						t.Fatal(err)
					}
					if r.resident.levels.input != 0 {
						t.Fatal("LOD input retained after disabling culling")
					}
				} else {
					for len(p.Views) <= cameraLODViews {
						p.Views = append(p.Views, p.Views[0])
					}
				}
				checkViewSubmit(t, r, p, 1, true)
			}
			if r.resident.levels.active != 0 || r.instLOD[0] != 2 || r.batches[0].lod != 2 {
				t.Fatal("missing CPU level fallback", r.resident.levels.active, r.instLOD[0], r.batches)
			}
		})
	}
}

func TestResidentCameraTemporalWindDecals(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true, AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	id, err := r.createMesh(cube(), false)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Wind: gfx.WindBend{Sway: 1}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .5}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 400)
	for i := range p.Instances {
		p.Instances[i].Material = mat
		p.Instances[i].Transform[14] = -4
	}
	p.Decals = []gfx.Decal{{Transform: mgl32.Translate3D(0, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}
	for i := range 2 {
		p.Views[0].View[12] = float32(i)
		checkViewSubmit(t, r, p, 1, true)
		if got := r.GPUInstanceStats(); got.Candidates != 400 || got.Dispatches != 2 || got.Reused != 0 {
			t.Fatal(got)
		}
	}
}
