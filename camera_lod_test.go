package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"testing"
	"uuid"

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

func TestVulkanCameraTransparency(t *testing.T) { checkCameraTransparency(t, gfx.BackendVulkan) }
func TestDX12CameraTransparency(t *testing.T)   { checkCameraTransparency(t, gfx.BackendDX12) }
func TestMetalCameraTransparency(t *testing.T)  { checkCameraTransparency(t, gfx.BackendMetal) }

func checkCameraTransparency(t *testing.T, backend gfx.Backend) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for transparency readback", backend)
	}
	run := func(enabled bool) [][]byte {
		s, device := newParityStage(t, 80, 80, Config{GPUInstances: enabled, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		id := s.mesh(testscene.CubeMesh())
		opaque := s.unlit(mgl32.Vec4{1, 1, 1, 1})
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
		frames := [][]byte{first, second, third}
		// A camera draw ahead of the sort exercises the job offset. Cross
		// tile boundaries with both tied and distinct depths. The last
		// tile is short and nearly all entries are outside the frustum.
		for range 256 {
			obj := p.Instances[1]
			obj.Material = opaque
			p.Instances = append(p.Instances, obj)
		}
		n := 513
		for _, total := range []int{1025, 2048, 4101} {
			for ; n < total; n++ {
				obj := p.Instances[1]
				if n%512 == 0 || n == total-1 {
					obj.Transform[12] = 0
					obj.Transform[14] = -float32(n%3 + 2)
					obj.Color = mgl32.Vec4{float32(n%7) / 7, .7, .35, .7}
				}
				p.Instances = append(p.Instances, obj)
			}
			frames = append(frames, s.draw().Pix)
			if enabled && (!s.r.resident.sortActive || int(s.r.resident.sortCount) != n) {
				t.Fatalf("%d instances: GPU sort inactive, stats=%+v", n, s.r.GPUInstanceStats())
			}
		}
		if enabled && s.r.resident.sortBlock == 0 {
			t.Fatal("opaque draw should precede the sort")
		}
		p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2.5}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{1, 0, 1, .7}}}
		for _, layer := range []int32{-1, 1, 0} {
			p.Billboards[0].Layer = layer
			frames = append(frames, s.draw().Pix)
			if s.r.resident.sortActive != (enabled && layer != 0) {
				t.Fatalf("incorrect ordering path for layer %d", layer)
			}
		}
		p.Billboards = nil
		// Fully populated runs exercise merge destinations near the end
		// of the output buffer. Repeated depths must retain packet order.
		for i := range p.Instances {
			obj := &p.Instances[i]
			if obj.Material == opaque {
				continue
			}
			x := float32(i%11-5) * .24
			y := float32(i/11%11-5) * .24
			z := -float32(1+i*13%25) * .1
			obj.Transform = mgl32.Translate3D(x, y, z).Mul4(mgl32.Scale3D(.29, .29, .04))
			obj.Color = mgl32.Vec4{float32(i%13) / 13, float32(i%17) / 17, float32(i%3) / 3, .5}
		}
		frames = append(frames, s.draw().Pix)
		p.Views[0].View[12] = 100
		frames = append(frames, s.draw().Pix)
		if enabled {
			stream := &s.r.resident
			sorts, merges := device.dispatches[stream.sortPipe], device.dispatches[stream.mergePipe]
			if sorts == 0 || merges == 0 {
				t.Fatalf("missing transparency submissions: sort=%d merge=%d", sorts, merges)
			}
			t.Logf("camera sort=%d merge=%d final stats=%+v", sorts, merges, s.r.GPUInstanceStats())
		} else if s.r.GPUInstanceStats().Dispatches != 0 {
			t.Fatal("CPU reference dispatched GPU sorting")
		}
		return frames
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

// Include an undeformed mesh in the same packet: a missing default stretch
// would otherwise make it draw at the coarsest level at every distance.
func TestVulkanCameraLODDeformation(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(enabled bool) ([]uint8, []byte) {
		s := newStage(t, 160, 120, Config{GPUInstances: enabled, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		rest := s.mesh(cameraLodMesh())
		m := cameraLodMesh()
		m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0}, Position: [][3]float32{{.4, 0, 0}}}}
		morphed := s.mesh(m)
		m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
		for i := range m.Skin {
			m.Skin[i].Weights[0] = 1
		}
		skin := s.mesh(m)
		mat := s.unlit(mgl32.Vec4{1, 0, 0, 1})
		p := s.p
		at, joints := p.AddPalette(1)
		joints[0] = mgl32.Scale3D(3, 3, 3)
		for _, id := range []gfx.MeshID{rest, morphed, skin, skin} {
			for _, distance := range []float32{3, 9, 28, 100} {
				in := gfx.Instance{Mesh: id, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -distance)}
				if id == skin {
					in.Palette = at
				}
				if id == morphed || len(p.Instances) >= 12 {
					in.Morphs = p.AddMorphs([]float32{1})
				}
				p.Instances = append(p.Instances, in)
			}
		}
		image := s.draw().Pix
		levels := make([]uint8, len(p.Instances))
		for i := range levels {
			levels[i], _ = s.r.InstanceLevel(i)
		}
		if enabled {
			g := &s.r.resident.levels
			if int(g.active) != len(levels) {
				t.Fatalf("GPU LOD inactive: %d of %d", g.active, len(levels))
			}
			data := make([]byte, g.active*casterDrawBytes)
			if err := s.r.dev.(gfx.BufferReader).ReadBuffer(g.args, 0, data); err != nil {
				t.Fatal(err)
			}
			for i, j := range s.r.order {
				want := []uint32{36, 18, 6}[levels[j]]
				if got := binary.LittleEndian.Uint32(data[i*casterDrawBytes:]); got != want {
					t.Fatalf("draw %d: %d indices, want %d (levels %v)", i, got, want, levels)
				}
			}
		}
		return levels, image
	}
	want, reference := run(false)
	got, image := run(true)
	if !bytes.Equal(got, want) || !bytes.Equal(image, reference) {
		t.Fatalf("GPU levels %v vs CPU %v; equal pixels=%v", got, want, bytes.Equal(image, reference))
	}
	if bytes.Equal(got[:4], got[4:8]) || bytes.Equal(got[:4], got[8:12]) {
		t.Fatalf("test did not exercise both deformations: %v", got)
	}
}

func TestVulkanCameraLODFilteredRuns(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(enabled bool) ([]byte, []byte) {
		s := newStage(t, 64, 64, Config{GPUInstances: enabled, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		m := solid()
		m.LODs = []gfx.MeshLOD{{Indices: m.Indices, Error: .001}}
		id := s.mesh(m)
		white := mgl32.Vec4{1, 1, 1, 1}
		mat := s.unlit(white)
		p := s.p
		p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 10, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
		p.Views[0].Proj = gfx.PerspectiveReverseZ(.45, 1, .1)
		for i := range 3 {
			p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Material: mat, Color: white, Entity: uuid.UUID{byte(i + 1)}, Transform: mgl32.Translate3D(float32(i)-1.5, -1, -.5)})
		}
		p.Decals = []gfx.Decal{{Transform: mgl32.HomogRotate3DX(-math.Pi / 2).Mul4(mgl32.Scale3D(4, 4, 4)), Material: s.unlit(mgl32.Vec4{1, 0, 0, 1}), Color: white}}
		if err := s.r.SetDecalFilter(DecalFilter{Receiver: func(_ int, in gfx.Instance) bool { return in.Entity[0] != 2 }}); err != nil {
			t.Fatal(err)
		}
		frame := s.draw()
		if enabled && s.r.resident.levels.active != 3 {
			t.Fatal("GPU LOD disabled by decals")
		}
		wantPixel(t, "left receiver", frame, 18, 32, mgl32.Vec3{1, 0, 0})
		wantPixel(t, "centre excluded", frame, 32, 32, white.Vec3())
		wantPixel(t, "right receiver", frame, 46, 32, mgl32.Vec3{1, 0, 0})
		ids, err := s.r.ReadIDsExcept(p, map[uuid.UUID]bool{{2}: true})
		if err != nil {
			t.Fatal(err)
		}
		if ids.Pixels[4*(32*64+46)] == 0 || ids.Pixels[4*(32*64+32)] != 0 {
			t.Fatal("wrong filtered ID")
		}
		return frame.Pix, ids.Pixels
	}
	want, wantIDs := run(false)
	got, ids := run(true)
	if !bytes.Equal(got, want) || !bytes.Equal(ids, wantIDs) {
		t.Fatal("filtered output diverged")
	}
}

// The packed stream cannot merge arbitrary materials or layer-zero
// particles without changing draw order. Exercise both transitions away
// from an adaptive GPU draw and recovery when a batch becomes eligible.
func TestResidentCameraSortFallback(t *testing.T) {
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
	blend := func() gfx.MaterialID {
		m, err := r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}, Roughness: 1}})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first, second := blend(), blend()
	p := packet([]gfx.MeshID{id}, 1025)
	for i := range p.Instances {
		p.Instances[i].Material = first
		p.Instances[i].Transform = mgl32.Translate3D(0, 0, -4)
	}
	check := func(active bool) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if r.resident.sortActive != active || (active && r.resident.direct) {
			t.Fatalf("GPU sort active=%v direct=%v want active=%v stats=%+v", r.resident.sortActive, r.resident.direct, active, r.GPUInstanceStats())
		}
	}
	check(true)
	p.Instances[0].Material = second
	check(false)
	p.Instances[0].Material = first
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -5}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{1, 1, 1, 1}}}
	check(false)
	p.Billboards[0].Layer = -1
	check(true)
	p.Billboards = nil
	r.limits.MaxComputeWorkgroupsPerDimension = 16 // one group short
	check(false)
	r.limits.MaxComputeWorkgroupsPerDimension = 17
	check(true)
}

func TestVulkanCameraLODSecondaryPasses(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(gpu bool) [][]byte {
		s := newStage(t, 80, 80, Config{GPUInstances: gpu, GPUShadowCulling: gpu, GPUShadowInvalidation: gpu, AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
		p := s.p
		id := s.mesh(cameraLodMesh())
		probe, err := s.r.CreateProbe("lod")
		if err != nil {
			t.Fatal(err)
		}
		p.Probes = []gfx.ProbePlacement{{Probe: probe, Position: mgl32.Vec3{0, 0, -4}, BoxMin: mgl32.Vec3{-6, -6, -8}, BoxMax: mgl32.Vec3{6, 6, 0}}}
		p.Sun = gfx.DirectionalLight{Color: mgl32.Vec3{1, 1, 1}, Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true, ShadowDistance: 30}
		white := mgl32.Vec4{1, 1, 1, 1}
		p.Instances = []gfx.Instance{
			{Mesh: id, Transform: mgl32.Translate3D(0, 0, -3), MotionID: 1, Color: white},
			{Mesh: id, Transform: mgl32.Translate3D(-5, 0, -3), MotionID: 2, Color: white},
			{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, .1)), Color: white},
		}
		if err := s.r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		_ = s.draw()
		var frames [][]byte
		for step, z := range []float32{0, -1, -13, 0} {
			p.Views[0].View[14] = z
			if step == 2 {
				if err := s.r.CaptureProbe(probe); err != nil {
					t.Fatal(err)
				}
			}
			checkViewSubmit(t, s.r, p, 1, true)
			frames = append(frames, s.read().Pix)
			if !gpu {
				continue
			}
			g := &s.r.resident.levels
			if g.active != 2 || step > 0 && s.r.GPUInstanceStats().Reused != 3 {
				t.Fatalf("step %d active=%d stats=%+v", step, g.active, s.r.GPUInstanceStats())
			}
			args := make([]byte, 2*g.active*casterDrawBytes)
			if err := s.r.dev.(gfx.BufferReader).ReadBuffer(g.args, 0, args); err != nil {
				t.Fatal(err)
			}
			for i := range int(g.active) {
				camera := args[i*casterDrawBytes:]
				full := args[(int(g.active)+i)*casterDrawBytes:]
				pose, ok := s.r.motion.last[uint64(i+1)]
				level, _ := s.r.InstanceLevel(i)
				if !ok || pose.lod != level || binary.LittleEndian.Uint32(full) != []uint32{36, 18, 6}[level] ||
					binary.LittleEndian.Uint32(full[4:]) != 1 || !bytes.Equal(full[8:20], camera[8:20]) {
					t.Fatalf("step %d slot %d level %d pose %+v full command %v", step, i, level, pose, full[:20])
				}
				if i == 1 && step == 0 && binary.LittleEndian.Uint32(camera[4:]) != 0 {
					t.Fatal("expected the caster outside the camera to be rejected in the camera stream")
				}
			}
		}
		return frames
	}
	got, want := run(true), run(false)
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("secondary pass step %d differs from CPU", i)
		}
	}
}

func TestResidentCameraLODProbePatch(t *testing.T) {
	r, d := newRenderer(t, null.Config{Features: gfx.FeatureIndirectFirstInstance | gfx.FeatureMultiDrawIndirect}, Config{GPUInstances: true, AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	id, err := r.CreateMesh(cameraLodMesh())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 256)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(0, 0, -4)
	}
	p.Probes = []gfx.ProbePlacement{{BoxMin: mgl32.Vec3{-1, -1, -6}, BoxMax: mgl32.Vec3{1, 1, -1}}}
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	if r.resident.levels.active != 256 || binary.LittleEndian.Uint32(r.instData[80:]) != 1 {
		t.Fatal("expected resident LOD records inside the probe")
	}
	box := p.Probes[0]
	box.BoxMin[0], box.BoxMax[0] = 1, 3
	s.SetProbe(0, box)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	// LOD draws still bind the original instance buffer. Only probe IDs
	// changed, so no level selection or camera rejection needs to run.
	if got := r.GPUInstanceStats(); got.Reused != 256 || got.Dispatches != 0 || binary.LittleEndian.Uint32(r.instData[80:]) != 0 {
		t.Fatal(got)
	}
	matchSceneRepack(t, r, s)
}
