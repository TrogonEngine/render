package render

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestVulkanMixedTransparency(t *testing.T) { checkMixedTransparency(t, gfx.BackendVulkan) }
func TestDX12MixedTransparency(t *testing.T)   { checkMixedTransparency(t, gfx.BackendDX12) }
func TestMetalMixedTransparency(t *testing.T)  { checkMixedTransparency(t, gfx.BackendMetal) }

// Run the portable schedule on a real adapter even if it also supports
// indirect firstInstance. Only narrow the capabilities seen by the renderer.
type zeroBaseDevice struct{ *parityDevice }

func (d zeroBaseDevice) Caps() gfx.Caps {
	c := d.parityDevice.Caps()
	c.Features &^= gfx.FeatureIndirectFirstInstance
	return c
}

func checkMixedTransparency(t *testing.T, backend gfx.Backend) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for mixed transparency readback", backend)
	}
	var nativeFirst bool
	run := func(gpu, forceZero bool) [][]byte {
		s, device := newParityStage(t, 64, 64, Config{GPUInstances: gpu, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		nativeFirst = device.Caps().Features.Has(gfx.FeatureIndirectFirstInstance)
		if forceZero {
			s.r.dev = zeroBaseDevice{device}
		}
		zeroBase := !s.r.dev.Caps().Features.Has(gfx.FeatureIndirectFirstInstance)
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
		var many [23]gfx.MaterialID
		for i := range many {
			many[i] = blend(mgl32.Vec4{float32(i) / 22, .2, float32(22-i) / 22, .5})
		}
		tex, err := s.r.UploadTexture(atlasTexture())
		if err != nil {
			t.Fatal(err)
		}
		p.Looks = []gfx.ParticleLook{{Texture: tex, Atlas: [2]uint16{2, 2}}}
		var frames [][]byte
		sizes := []int{257, 1025, 2051, 16384 - 3, 33017, 511, 2209}
		if zeroBase {
			// Each candidate reserves up to two draws. Keep partial tiles,
			// material partitions, sparse updates and multi-step merges.
			sizes = []int{257, 1025, 2051, 511, 2209}
		}
		for step, n := range sizes {
			p.Instances = p.Instances[:0]
			rejected := 0
			for i := range n {
				mat := a
				if i%97 == 0 {
					mat = b
				}
				if n == 2209 {
					mat = many[i%len(many)]
				}
				x := float32(1)
				if i%97 == 0 || i%61 == 0 {
					x = 0
				}
				if n == 33017 && i%7 == 0 {
					x = 200
					rejected++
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
			// Exercise both schedules with a single pipeline and two textures.
			if n == 511 || n == 2209 {
				p.Billboards[0].Look = 1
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
				if gpu {
					// Force a completely empty first eye, then restore it.
					// Camera-only changes must not rebuild staging or leave
					// stale commands from a previously visible view.
					buf := &s.r.views[0].mixed
					s.r.resident.mixed.staging = nil
					original := p.Views[0].View
					p.Views[0].View[12] += 1000
					checkViewSubmit(t, s.r, p, 2, true)
					empty := make([]byte, len(buf.commands)*casterDrawBytes)
					if err := s.r.dev.(gfx.BufferReader).ReadBuffer(buf.args, 0, empty); err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(empty, make([]byte, len(empty))) || s.r.GPUInstanceStats().Dispatches == 0 {
						t.Fatal("fully rejected view kept draws")
					}
					p.Views[0].View = original
					checkViewSubmit(t, s.r, p, 2, true)
					if !bytes.Equal(changed, s.read().Pix) || s.r.resident.mixed.staging != nil {
						t.Fatal("moving camera repacked or changed restored view")
					}
					if s.r.GPUInstanceStats().ReusedViews != 1 {
						t.Fatal("unmoved eye missed replay")
					}
					scene := NewScene(p)
					drawScene := func() {
						t.Helper()
						if drew, err := s.r.RenderScene(scene); err != nil || !drew {
							t.Fatal(drew, err)
						}
					}
					drawScene()
					s.r.resident.mixed.staging = nil
					in := scene.Instance(0)
					moved := in
					moved.Transform[12] += 200
					scene.SetInstance(0, moved)
					drawScene()
					if err := s.r.dev.(gfx.BufferReader).ReadBuffer(buf.args, 0, empty); err != nil {
						t.Fatal(err)
					}
					visible := 0
					for j := 4; j < len(empty); j += casterDrawBytes {
						visible += int(binary.LittleEndian.Uint32(empty[j:]))
					}
					if visible != n-1 {
						t.Fatal("after sparse update", visible)
					}
					scene.SetInstance(0, in)
					drawScene()
					if !bytes.Equal(changed, s.read().Pix) || s.r.resident.mixed.staging != nil {
						t.Fatal("sparse update repacked or changed restored view")
					}
				}
			}
			if !gpu {
				if s.r.GPUInstanceStats().Dispatches != 0 {
					t.Fatal("CPU reference dispatched GPU sorting")
				}
				continue
			}
			for eye := range p.Views {
				buf := s.r.views[eye].mixed
				if buf.group == 0 || s.r.GPUInstanceStats().Dispatches < 4 {
					t.Fatalf("step %d eye %d mixed ordering inactive, failed=%v stats=%+v", step, eye, s.r.resident.mixed.failed, s.r.GPUInstanceStats())
				}
				world := n != 2209 && (!zeroBase || step == 0)
				if buf.world != world || buf.zeroBase != zeroBase || buf.count != n+len(p.Billboards) || len(buf.commands) > 2*buf.count {
					t.Fatalf("step %d eye %d world=%v zeroBase=%v candidates=%d commands=%d", step, eye, buf.world, buf.zeroBase, buf.count, len(buf.commands))
				}
				if n == 2209 && (len(buf.commands) <= 2048 || binary.LittleEndian.Uint32(buf.blocksMirror[4:]) <= 16) {
					t.Fatalf("did not exceed old group and command limits: commands=%d groups=%d", len(buf.commands), binary.LittleEndian.Uint32(buf.blocksMirror[4:]))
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
					wantFirst := first
					if zeroBase {
						wantFirst = 0
						if count != 1 {
							t.Fatalf("step %d eye %d zero-base draw count=%d", step, eye, count)
						}
					}
					if binary.LittleEndian.Uint32(draw[at:]) != wantFirst {
						t.Fatalf("step %d eye %d expected first=%d, got %v", step, eye, wantFirst, draw)
					}
					first += count
				}
				if int(first) != n-rejected+len(p.Billboards) {
					t.Fatalf("step %d eye %d count=%d", step, eye, first)
				}
			}
		}
		if gpu {
			m := &s.r.resident.mixed
			sorts, merges, emits := device.dispatches[m.sort], device.dispatches[m.merge], device.dispatches[m.emit]
			if sorts == 0 || merges == 0 || emits != sorts {
				t.Fatalf("incomplete mixed submissions: sort=%d merge=%d emit=%d", sorts, merges, emits)
			}
			t.Logf("mixed zeroBase=%t sort=%d merge=%d emit=%d final stats=%+v", zeroBase, sorts, merges, emits, s.r.GPUInstanceStats())
		}
		return frames
	}
	for _, masked := range []bool{false, true} {
		got, want := run(true, masked), run(false, masked)
		if len(got) != len(want) {
			t.Fatal("GPU and CPU workloads differ")
		}
		for i := range got {
			if !bytes.Equal(got[i], want[i]) {
				t.Fatalf("mixed step %d eye %d masked=%t differs from CPU", i/2, i%2, masked)
			}
		}
		if !nativeFirst {
			break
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

// Check the submitted bindings as well as the dispatches. A device without
// indirect firstInstance must select the sorted slot through its vertex
// offset for both the mesh and the billboard in every material cycle.
func TestDesktopTransparencyCommands(t *testing.T) {
	for _, backend := range []gfx.Backend{gfx.BackendVulkan, gfx.BackendDX12, gfx.BackendMetal} {
		for _, first := range []bool{false, true} {
			name := "zero-base"
			var features gfx.Features
			if first {
				name = "first-instance"
				features = gfx.FeatureIndirectFirstInstance
			}
			t.Run(string(backend)+"/"+name, func(t *testing.T) {
				d := &computeRecorder{Device: null.New(null.Config{Features: features}), backend: backend, dispatches: make(map[string]int)}
				r, err := New(d, Config{GPUInstances: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true, ShadowSize: 64, ProbeSize: 16})
				if err != nil {
					t.Fatal(err)
				}
				defer closeAll(t, r, d.Device)
				if err := r.PrewarmBuiltins(); err != nil {
					t.Fatal(err)
				}
				mesh, err := r.CreateMesh(cube())
				if err != nil {
					t.Fatal(err)
				}
				mat, err := r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}, Roughness: 1}})
				if err != nil {
					t.Fatal(err)
				}
				p := packet([]gfx.MeshID{mesh}, 1025)
				for i := range p.Instances {
					p.Instances[i].Transform = mgl32.Translate3D(0, 0, -4)
					p.Instances[i].Material = mat
				}
				// While the material's pipeline still builds in the background,
				// the frame correctly falls back to the CPU order.
				waitPipelines(t, r)
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
				if !r.resident.sortActive || d.dispatches["trogon.camera.sort.cs_sorted"] != 1 || d.dispatches["trogon.camera.merge.cs_merge"] != 2 {
					t.Fatalf("camera sort inactive: %v", d.dispatches)
				}
				p.Frame++
				p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -4}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{1, 1, 1, .5}}}
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
				buf := &r.views[0].mixed
				if buf.group == 0 || !buf.world || buf.zeroBase == first || buf.count != 1026 || len(buf.commands) > 2*buf.count {
					t.Fatalf("mixed world=%v zeroBase=%v candidates=%d commands=%d", buf.world, buf.zeroBase, buf.count, len(buf.commands))
				}
				for _, pass := range []string{"cs_mixed", "cs_merge", "cs_mixed_draw"} {
					if d.dispatches["trogon.camera.mixed."+pass] != 1 {
						t.Fatalf("unexpected mixed dispatches: %v", d.dispatches)
					}
				}
				draws := 0
				var binding gfx.Command
				for _, op := range d.LastSubmit().Cmds {
					switch op.Op {
					case gfx.OpSetVertexBuffer:
						if gfx.BufferID(op.ID) == buf.output {
							binding = op
						}
					case gfx.OpDrawIndirect, gfx.OpDrawIndexedIndirect:
						if gfx.BufferID(op.ID) != buf.args {
							continue
						}
						slot, offset := uint32(1-draws%2), uint64(0)
						if !first {
							offset = uint64(draws/2) * instanceStride
						}
						if (op.Op == gfx.OpDrawIndexedIndirect) != (slot == 1) || op.Offset != uint64(draws)*casterDrawBytes ||
							binding.Op != gfx.OpSetVertexBuffer || binding.Slot != slot || binding.Offset != offset {
							t.Fatalf("draw %d: unexpected command %+v or binding %+v", draws, op, binding)
						}
						draws++
						binding = gfx.Command{}
					}
				}
				if draws != len(buf.commands) || !first && draws != 2*buf.count {
					t.Fatalf("missing draws: got %d commands=%d candidates=%d", draws, len(buf.commands), buf.count)
				}
			})
		}
	}
}

func TestDesktopTransparencyLimits(t *testing.T) {
	d := &computeRecorder{Device: null.New(null.Config{}), backend: gfx.BackendDX12}
	defer d.Close()
	r := &Renderer{dev: d, limits: gfx.BaselineLimits(), instCap: 2048}
	r.resident.stream.enabled = true
	ctx := &gfx.PassContext{Packet: &gfx.FramePacket{}}
	check := func(want bool) {
		t.Helper()
		if got := r.resident.mixed.eligible(r, ctx, 1026); got != want {
			t.Fatalf("backend=%s eligible=%v, want %v limits=%+v", d.backend, got, want, r.limits)
		}
	}
	check(true)
	for _, b := range []gfx.Backend{gfx.BackendNull, gfx.BackendSoftware, gfx.BackendGLES} {
		d.backend = b
		check(false)
	}
	d.backend = gfx.BackendMetal
	for _, limit := range []*uint64{
		&r.limits.MaxStorageBuffersPerShaderStage, &r.limits.MaxComputeWorkgroupStorageSize,
		&r.limits.MaxComputeWorkgroupSizeX, &r.limits.MaxComputeInvocationsPerWorkgroup,
		&r.limits.MaxComputeWorkgroupsPerDimension, &r.limits.MaxStorageBufferBindingSize, &r.limits.MaxBufferSize,
	} {
		saved := *limit
		*limit = 4
		check(false)
		*limit = saved
	}
	// 17 merge groups need two axes with room for at least a 5x4 grid.
	r.limits.MaxComputeWorkgroupsPerDimension = 5
	r.limits.MaxComputeWorkgroupStorageSize = sortTileSize * 16
	r.limits.MaxStorageBuffersPerShaderStage = 5
	r.limits.MaxStorageBufferBindingSize = uint64(r.instCap) * instanceStride
	check(true)
	r.limits.MaxStorageBufferBindingSize--
	check(false)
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
			if gpu := r.views[0].mixed.group != 0; gpu != (name != "allocation") || r.resident.mixed.failed != (name == "allocation") {
				t.Fatalf("GPU path=%v failed=%v stats=%+v", gpu, r.resident.mixed.failed, r.GPUInstanceStats())
			}
			if name == "missing-feature" && (!r.views[0].mixed.zeroBase || len(r.views[0].mixed.commands) != 2*len(p.Instances)) {
				t.Fatal("expected two zero-based commands per possible sorted slot")
			}
			if name == "commands" {
				if got := len(r.views[0].mixed.commands); got <= 128 || got > 2*len(p.Instances) {
					t.Fatalf("unexpected command budget %d", got)
				}
				scene := NewScene(p)
				if _, err := r.RenderScene(scene); err != nil {
					t.Fatal(err)
				}
				buf := &r.views[0].mixed
				if !buf.world || len(buf.indices) != 2 {
					t.Fatal("missing fixed mesh schedule")
				}
				capture := &residentCapture{Device: r.dev, images: map[gfx.BufferID]*residentImage{}}
				r.dev = capture
				move := func() error {
					in := scene.Instance(10)
					in.Transform[12]++
					scene.SetInstance(10, in)
					_, err := r.RenderScene(scene)
					return err
				}
				if err := move(); err != nil {
					t.Fatal(err)
				}
				keys := capture.images[buf.keys]
				if keys == nil {
					t.Fatal("missed world bounds edit")
				}
				keys.check(t, 1, 16)
				keys.failAt = 1
				if err := move(); !errors.Is(err, errSpanWrite) || len(buf.keysMirror) != 0 || len(buf.indices) != 0 {
					t.Fatal("failed bound write retained stale visibility", err)
				}
				keys.check(t, 1, 0)
				keys.failAt = 0
				if _, err := r.RenderScene(scene); err != nil {
					t.Fatal(err)
				}
				keys.check(t, 1, mixedKeyBytes(scene.Len()))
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

// Check the command schedule against the direct order without a GPU. Each
// sorted draw must land in the expected interval and select its own material.
func TestMixedPlan(t *testing.T) {
	for _, zeroBase := range []bool{false, true} {
		checkMixedPlan(t, zeroBase)
	}
}

func checkMixedPlan(t *testing.T, zeroBase bool) {
	const n = 100003
	plan := mixedPlan{zeroBase: zeroBase}
	draws := make([]transparentDraw, n)
	meta := make([]byte, 8*n)
	order := make([]int, n)
	for _, groups := range []int{2, 17, 257, n, 3} {
		plan.reset(n)
		for i := range draws {
			z := math.Float32frombits(uint32(i) * 2654435761)
			switch i % 11 {
			case 0:
				z = 0
			case 1:
				z = math.Float32frombits(1 << 31)
			case 2:
				z = float32(math.NaN())
			case 3:
				z = float32(math.Inf(1))
			case 4:
				z = float32(math.Inf(-1))
			}
			draws[i] = transparentDraw{layer: int32(i%5) - 2, depth: z, packet: n - 1 - i, group: (i * 71) % groups}
			order[i] = i
			plan.items[i] = mixedItem{original: uint32(i), group: uint32(draws[i].group)}
		}
		plan.build(draws, groups, meta)
		if len(plan.commands) > 2*n || len(plan.parts) < 2 {
			t.Fatal(groups, len(plan.commands), len(plan.parts))
		}
		slices.SortFunc(order, func(i, j int) int {
			a, b := draws[i], draws[j]
			return cmp.Or(cmp.Compare(a.layer, b.layer), cmp.Compare(a.depth, b.depth), cmp.Compare(a.packet, b.packet))
		})
		var next, base uint32
		for _, part := range plan.parts {
			if part.Span[0] != next || part.Span[2] != base {
				t.Fatal(part, next, base)
			}
			var cycle, last uint32
			if zeroBase && (part.Draw[0] > 2 || part.Span[3] != part.Span[1]*part.Draw[0]) {
				t.Fatalf("expected one bounded material cycle per slot: %+v", part)
			}
			for j, id := range order[next : next+part.Span[1]] {
				data := meta[id*8:]
				group, rank := binary.LittleEndian.Uint32(data), binary.LittleEndian.Uint32(data[4:])
				if zeroBase {
					cycle = uint32(j)
				} else if rank < last {
					cycle++
				}
				last = rank
				offset := cycle*part.Draw[0] + rank
				if int(group) != draws[id].group || offset >= part.Span[3] || plan.commands[base+offset] != group {
					t.Fatalf("groups=%d packet=%d command=%d part=%+v", groups, id, offset, part)
				}
			}
			next += part.Span[1]
			base += part.Span[3]
		}
		if next != n || int(base) != len(plan.commands) {
			t.Fatal(groups, next, base)
		}
	}
}

// Compare each fixed material cycle against an adversarial GPU order. The
// visibility prefix can cross a segment boundary or stop inside a cycle.
func TestMixedFixedPlan(t *testing.T) {
	for _, zeroBase := range []bool{false, true} {
		checkMixedFixedPlan(t, zeroBase)
	}
}

func checkMixedFixedPlan(t *testing.T, zeroBase bool) {
	p := mixedPlan{zeroBase: zeroBase}
	for _, tc := range []struct {
		n, groups, largest int
		ok                 bool
	}{
		{257, 2, 129, true}, {65539, 2, 32770, true}, {33017, 3, 32674, true},
		{2209, 24, 97, false}, {4097, 24, 4032, true}, {256, 1, 256, false},
	} {
		ok := tc.ok && (!zeroBase || tc.groups == 2)
		if got := p.fixed(tc.n, tc.groups, tc.largest); got != ok {
			t.Fatal(tc, zeroBase, got)
		}
		if !ok {
			continue
		}
		if len(p.commands) > 2*tc.n || zeroBase && len(p.commands) != 2*tc.n {
			t.Fatal(tc, len(p.commands))
		}
		remain := tc.n - tc.largest
		first := 0
		for _, part := range p.parts {
			if int(part.Span[0]) != first || part.Span[1] > casterLanes*256 {
				t.Fatal(tc, part)
			}
			first += int(part.Span[1])
			var last, cycle uint32
			for i := uint32(0); i < part.Span[1]; i++ {
				var rank uint32
				if remain > 0 {
					rank = part.Draw[0] - 1 - i%part.Draw[0]
					if rank > 0 {
						remain--
					}
				}
				if zeroBase {
					cycle = i
				} else if rank < last {
					cycle++
				}
				slot := cycle*part.Draw[0] + rank
				if slot >= part.Span[3] || p.commands[part.Span[2]+slot] != rank {
					t.Fatal(tc, part, slot)
				}
				last = rank
			}
		}
		if first != tc.n {
			t.Fatal(tc, first)
		}
	}
}

func BenchmarkMixedCameraSchedule(b *testing.B) {
	const n = 65536
	draws := make([]transparentDraw, n)
	for i := range draws {
		draws[i] = transparentDraw{depth: float32((i * 137) % 17), packet: i, group: i % 2}
	}
	b.Run("depth-partition", func(b *testing.B) {
		var p mixedPlan
		meta := make([]byte, 8*n)
		for b.Loop() {
			p.reset(n)
			for i, d := range draws {
				p.items[i] = mixedItem{original: uint32(i), group: uint32(d.group)}
			}
			p.build(draws, 2, meta)
		}
	})
	b.Run("fixed-bindings", func(b *testing.B) {
		var p mixedPlan
		for b.Loop() {
			if !p.fixed(n, 2, n/2) {
				b.Fatal("unexpected depth partition")
			}
		}
	})
}
