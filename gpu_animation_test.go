package render

import (
	"bytes"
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

func playbackClip(t testing.TB) *PoseClip {
	t.Helper()
	samples := []mgl32.Mat4{
		mgl32.Ident4(), mgl32.Ident4(),
		mgl32.Ident4(), mgl32.Translate3D(1, 0, 0),
		mgl32.Ident4(), mgl32.Translate3D(0, 1, 0),
		mgl32.Ident4(), mgl32.Translate3D(-1, 0, 0),
	}
	clip, err := NewPoseClip(2, samples)
	if err != nil {
		t.Fatal(err)
	}
	clear(samples)
	return clip
}

func TestPosePlaybackCPU(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	p := posedShadowScene(t, r, 3)
	original := slices.Clone(p.Joints)
	clip := playbackClip(t)
	tracks := []PoseTrack{{FramesPerTick: 1}, {Frame: 1, FramesPerTick: -1}, {Frame: 1, FramesPerTick: 4}}
	if err := r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	clear(tracks)
	p.Tick = 256 * 1024
	p.Alpha = .5
	checkViewSubmit(t, r, p, 1, true)
	if r.GPUAnimationStats().GPU {
		t.Fatal("expected software sampling")
	}
	if !slices.Equal(p.Joints, original) {
		t.Fatal("packet changed")
	}
	for i, want := range []mgl32.Mat4{mgl32.Translate3D(.5, 0, 0), mgl32.Translate3D(.5, 0, 0), mgl32.Translate3D(-1, 0, 0)} {
		if got := r.animation.scratch[2*i+1]; got != want {
			t.Fatalf("palette %d: %v want %v", i, got, want)
		}
	}
	checkViewSubmit(t, r, p, 1, false)
	p.Tick++
	checkViewSubmit(t, r, p, 1, true)
	if got := r.animation.scratch[1]; got != mgl32.Translate3D(.5, .5, 0) {
		t.Fatal(got)
	}
	p.Alpha = 0
	checkViewSubmit(t, r, p, 1, true)
	if err := r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, p, 1, true)
	p.Tick++
	checkViewSubmit(t, r, p, 1, false)
	p.Palettes[1].First++
	if _, err := r.RenderIfChanged(p, 2); err == nil {
		t.Fatal("invalid palette accepted")
	}
	p.Palettes[1].First--
	if err := r.SetPosePlayback(nil, nil); err != nil {
		t.Fatal(err)
	}
	checkViewSubmit(t, r, p, 2, true)
	if !bytes.Equal(r.jointData, uploadBytes(original)) {
		t.Fatal("packet joints not restored")
	}
}

func TestPosePlaybackValidation(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	bad := mgl32.Ident4()
	bad[1] = float32(math.NaN())
	for _, samples := range [][]mgl32.Mat4{nil, {bad}, {mgl32.Mat4{}}} {
		if _, err := NewPoseClip(1, samples); err == nil {
			t.Fatal("invalid samples accepted")
		}
	}
	c := playbackClip(t)
	if r.SetPosePlayback(nil, []PoseTrack{{}}) == nil || r.SetPosePlayback(c, nil) == nil || r.SetPosePlayback(c, []PoseTrack{{Frame: bad[1]}}) == nil {
		t.Fatal("invalid track accepted")
	}
}

type playbackDevice struct {
	gfx.Device
	reject, fail bool
}

func (d *playbackDevice) Caps() gfx.Caps {
	c := d.Device.Caps()
	c.Backend = gfx.BackendVulkan
	return c
}
func (d *playbackDevice) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if d.reject && desc.Label == "pose.input" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}
func (d *playbackDevice) WriteBuffer(id gfx.BufferID, offset uint64, b []byte) error {
	if d.fail {
		d.fail = false
		return gfx.ErrUnsupported
	}
	return d.Device.WriteBuffer(id, offset, b)
}
func TestPosePlaybackRetry(t *testing.T) {
	for _, reject := range []bool{true, false} {
		r, d := newRenderer(t, null.Config{Lag: 2}, Config{AntiAliasing: AAOff})
		p := posedShadowScene(t, r, 1)
		device := &playbackDevice{Device: d, reject: reject}
		r.dev = device
		if err := r.SetPosePlayback(playbackClip(t), []PoseTrack{{FramesPerTick: 1}}); err != nil {
			t.Fatal(err)
		}
		checkViewSubmit(t, r, p, 1, true)
		if got := r.GPUAnimationStats(); got.GPU == reject {
			t.Fatal(got)
		}
		if !reject {
			p.Tick++
			device.fail = true
			if _, err := r.RenderIfChanged(p, 1); !errors.Is(err, gfx.ErrUnsupported) {
				t.Fatal(err)
			}
			checkViewSubmit(t, r, p, 1, true)
			if got := r.GPUAnimationStats(); got.Dispatches != 1 || got.ControlBytes != 32 {
				t.Fatal(got)
			}
		}
		closeAll(t, r, d)
	}
}

func TestVulkanPosePlayback(t *testing.T) { checkPosePlayback(t, gfx.BackendVulkan) }
func TestDX12PosePlayback(t *testing.T)   { checkPosePlayback(t, gfx.BackendDX12) }
func TestMetalPosePlayback(t *testing.T)  { checkPosePlayback(t, gfx.BackendMetal) }

func checkPosePlayback(t *testing.T, backend gfx.Backend) {
	s, d := newPoseStage(t, backend, 256, 128, Config{AntiAliasing: AAOff, GPUInstances: true, GPUShadowCulling: true, GPUShadowInvalidation: true, NoBackgroundPrewarm: true})
	p := s.p
	m := testscene.CubeMesh()
	m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
	for j := range m.Skin {
		m.Skin[j].Weights[0] = 1
		m.Skin[j].Joints[0] = 1
	}
	id := s.mesh(m)
	mat := s.unlit(mgl32.Vec4{1, 1, 1, 1})
	const actors = 257
	tracks := make([]PoseTrack, actors)
	for i := range tracks {
		palette, j := p.AddPalette(2)
		j[0], j[1] = mgl32.Ident4(), mgl32.Ident4()
		tracks[i].FramesPerTick = 1
		at := mgl32.Translate3D(float32(i*4)-2, 0, -6)
		p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Material: mat, Transform: at, Color: mgl32.Vec4{1, .25, .125, 1}, Palette: palette})
	}
	tracks[1] = PoseTrack{Frame: 1, FramesPerTick: -1}
	_ = s.draw()
	clip := playbackClip(t)
	if err := s.r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	type instant struct {
		tick  uint64
		alpha float32
	}
	times := []instant{{0, 0}, {0, .5}, {1, 0}, {3, .5}, {256, 0}, {1<<28 + 1, .25}}
	var images [][]byte
	for i, k := range times {
		p.Tick, p.Alpha = k.tick, k.alpha
		checkViewSubmit(t, s.r, p, 1, true)
		got := s.r.GPUAnimationStats()
		expected := uint64(16)
		if i == 0 || i >= 4 {
			expected = 16 * (actors + 1)
		}
		if !got.GPU || got.Dispatches != 1 || got.ControlBytes != expected || got.Joints != 2*actors || (got.ClipBytes != 0) != (i == 0) {
			t.Fatal(i, got)
		}
		if i > 0 && s.r.GPUInstanceStats().Reused != actors {
			t.Fatal(s.r.GPUInstanceStats())
		}
		d.checkDispatches(t, s.r, false)
		images = append(images, s.read().Pix)
		checkViewSubmit(t, s.r, p, 1, false)
	}
	if bytes.Equal(images[0], images[1]) || !bytes.Equal(images[0], images[4]) {
		t.Fatal("expected motion and loop")
	}
	p.Sun.Ambient = .3
	checkViewSubmit(t, s.r, p, 1, true)
	if got := s.r.GPUAnimationStats(); got.Dispatches != 0 || got.ControlBytes != 0 || got.ClipBytes != 0 {
		t.Fatal(got)
	}
	if err := s.r.SetPosePlayback(nil, nil); err != nil {
		t.Fatal(err)
	}
	reference := posePlayback{clip: clip, tracks: tracks}
	for i, k := range times {
		p.Tick, p.Alpha = k.tick, k.alpha
		reference.sample(p)
		copy(p.Joints, reference.scratch)
		if got := s.draw().Pix; !bytes.Equal(got, images[i]) {
			t.Fatalf("CPU and GPU differ at frame %d", i)
		}
	}
}

// NeedsFrame can be polled repeatedly before a window image is acquired.
// A held scene must wake for the animation clock, even on identical packets.
func TestPosePlaybackScheduler(t *testing.T) {
	r, d := newRenderer(t, null.Config{SurfaceWidth: 64, SurfaceHeight: 32}, Config{RedrawOnChange: true, AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	p := posedShadowScene(t, r, 1)
	p.Views[0].Target = gfx.TargetSurface
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	if err := r.SetPosePlayback(playbackClip(t), []PoseTrack{{FramesPerTick: 1}}); err != nil {
		t.Fatal(err)
	}
	var pk gfx.Packets
	for tick := range 3 {
		// Clone the arrays because publication resets the other packet.
		scene := NewScene(p)
		*pk.Back() = scene.packet
		pk.Back().Tick = uint64(tick)
		pk.Publish()
		if !r.NeedsFrame(&pk) || !r.NeedsFrame(&pk) {
			t.Fatal("missed animation tick", tick)
		}
		front, _ := pk.Front()
		if drawn, err := r.drawScene(r.publishedScene(&pk, front), front); err != nil || !drawn {
			t.Fatal(drawn, err)
		}
		if r.NeedsFrame(&pk) {
			t.Fatal("static animation sample requested another draw", tick)
		}
	}
}

func TestVulkanPosePlaybackShadow(t *testing.T) { checkPosePlaybackShadow(t, gfx.BackendVulkan) }
func TestDX12PosePlaybackShadow(t *testing.T)   { checkPosePlaybackShadow(t, gfx.BackendDX12) }
func TestMetalPosePlaybackShadow(t *testing.T)  { checkPosePlaybackShadow(t, gfx.BackendMetal) }

func checkPosePlaybackShadow(t *testing.T, backend gfx.Backend) {
	s, d := newPoseStage(t, backend, 128, 128, Config{VirtualShadows: true, GPUShadowCulling: true, GPUShadowInvalidation: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 8, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .19, Range: 16, Color: white.Vec3(), Intensity: 80, Radius: -1, Shadows: true}}
	floor := s.mesh(testscene.CubeMesh())
	p.Instances = []gfx.Instance{{Mesh: floor, Color: white, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(3, .1, 3))}}
	skin := testscene.CubeMesh()
	skin.Skin = make([]gfx.Influence, len(skin.Vertices)/skin.Format.Floats())
	for j := range skin.Skin {
		skin.Skin[j].Weights[0] = 1
	}
	palette, joints := p.AddPalette(1)
	joints[0] = mgl32.Ident4()
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.mesh(skin), Palette: palette, Color: white, Transform: mgl32.Translate3D(-.13, 6, 0).Mul4(mgl32.Scale3D(.07, .07, .07))})
	samples := []mgl32.Mat4{mgl32.Ident4(), mgl32.Translate3D(4, 0, 0)}
	clip, err := NewPoseClip(1, samples)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.r.SetPosePlayback(clip, []PoseTrack{{FramesPerTick: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	var frames [][]byte
	for i := range 3 {
		p.Tick = uint64(i)
		checkViewSubmit(t, s.r, p, 1, true)
		d.checkDispatches(t, s.r, false)
		frames = append(frames, s.read().Pix)
	}
	if bytes.Equal(frames[0], frames[1]) || !bytes.Equal(frames[0], frames[2]) {
		t.Fatal("stale animated shadow")
	}
	if err := s.r.SetPosePlayback(nil, nil); err != nil {
		t.Fatal(err)
	}
	s.r.cfg.NoShadowCache = true
	for i, want := range frames {
		p.Joints[0] = samples[i%2]
		if got := s.draw().Pix; !bytes.Equal(got, want) {
			t.Fatal("animated shadow differs from forced CPU redraw", i)
		}
	}
}

type poseTransferCounter struct {
	gfx.Device
	joints, controls gfx.BufferID
	total            uint64
}

func (d *poseTransferCounter) WriteBuffer(id gfx.BufferID, offset uint64, data []byte) error {
	if id == d.joints || id == d.controls {
		d.total += uint64(len(data))
	}
	return d.Device.WriteBuffer(id, offset, data)
}

// Time the same raster scene and 512 independent 64-joint palettes, including
// queue completion. Exclude clip creation and the first upload.
func BenchmarkVulkanPosePlayback(b *testing.B) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		b.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	for _, mode := range []string{"cpu", "gpu"} {
		b.Run(mode, func(b *testing.B) {
			s := newStage(b, 256, 128, Config{AntiAliasing: AAOff, GPUInstances: true, NoBackgroundPrewarm: true})
			p := s.p
			const actors, joints = 512, 64
			m := testscene.CubeMesh()
			m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
			for i := range m.Skin {
				m.Skin[i].Weights[0] = 1
				m.Skin[i].Joints[0] = joints - 1
			}
			mesh := s.mesh(m)
			tracks := make([]PoseTrack, actors)
			for i := range tracks {
				palette, _ := p.AddPalette(joints)
				at := mgl32.Translate3D(float32(i%32)-16, float32(i/32)-8, -21).Mul4(mgl32.Scale3D(.24, .24, .24))
				p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Palette: palette, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: at})
				tracks[i] = PoseTrack{Frame: float32(i%16) / 8, FramesPerTick: .125}
			}
			frames := make([]mgl32.Mat4, joints*2)
			for i := range frames {
				frames[i] = mgl32.Translate3D(0, float32(i/joints), 0)
			}
			clip, err := NewPoseClip(joints, frames)
			if err != nil {
				b.Fatal(err)
			}
			if err = s.r.SetPosePlayback(clip, tracks); err != nil {
				b.Fatal(err)
			}
			s.r.animation.failed = mode == "cpu"
			draw := func() {
				p.Tick++
				if ok, err := s.r.RenderIfChanged(p, 1); !ok || err != nil {
					b.Fatal(ok, err)
				}
			}
			wait := func() {
				if err := s.r.dev.Wait(s.r.last); err != nil {
					b.Fatal(err)
				}
			}
			for range 12 {
				draw()
			}
			wait()
			if got := s.r.GPUAnimationStats(); got.GPU != (mode == "gpu") {
				b.Fatal(got)
			}
			device := &poseTransferCounter{Device: s.r.dev, joints: s.r.shared.joints, controls: s.r.animation.input}
			s.r.dev = device
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				draw()
			}
			wait()
			b.StopTimer()
			b.ReportMetric(float64(device.total)/float64(b.N), "upload-B/frame")
		})
	}
}

// A backend name alone cannot select the compute pass. Verify both the
// submitted commands and the values sent by the ordinary CPU upload path.
func TestPosePlaybackBackends(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend gfx.Backend
		limit   func(*gfx.Limits)
		gpu     bool
	}{
		{"Vulkan", gfx.BackendVulkan, nil, true},
		{"DX12", gfx.BackendDX12, nil, true},
		{"Metal", gfx.BackendMetal, nil, true},
		{"Null", gfx.BackendNull, nil, false},
		{"Software", gfx.BackendSoftware, nil, false},
		{"GLES", gfx.BackendGLES, nil, false},
		{"Bindings", gfx.BackendDX12, func(l *gfx.Limits) { l.MaxStorageBuffersPerShaderStage = 2 }, false},
		{"Invocations", gfx.BackendMetal, func(l *gfx.Limits) { l.MaxComputeInvocationsPerWorkgroup = 63 }, false},
		{"Workgroup", gfx.BackendDX12, func(l *gfx.Limits) { l.MaxComputeWorkgroupSizeX = 63 }, false},
		{"Dispatch", gfx.BackendMetal, func(l *gfx.Limits) { l.MaxComputeWorkgroupsPerDimension = 1 }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := gfx.BaselineLimits()
			if tc.limit != nil {
				tc.limit(&limits)
			}
			r, dev := newRenderer(t, null.Config{Limits: limits}, Config{
				AntiAliasing: AAOff, DisableRayTracing: true, NoInstanceCulling: true,
				DynamicGI: GIConfig{Enabled: tc.gpu, Rays: 8, ProbeBudget: 1},
			})
			defer closeAll(t, r, dev)
			d := &computeRecorder{Device: dev, backend: tc.backend, dispatches: make(map[string]int)}
			r.dev = d
			p := posedShadowScene(t, r, 33) // 66 joints span two workgroups.
			original := slices.Clone(p.Joints)
			tracks := make([]PoseTrack, len(p.Palettes))
			tracks[0].FramesPerTick = 1
			clip := playbackClip(t)
			if err := r.SetPosePlayback(clip, tracks); err != nil {
				t.Fatal(err)
			}
			check := func(label string) {
				t.Helper()
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
				stats := r.GPUAnimationStats()
				if stats.GPU != tc.gpu || (stats.Dispatches == 1) != tc.gpu || d.dispatches[label] != int(stats.Dispatches) {
					t.Fatal(label, stats, d.dispatches)
				}
			}
			p.Tick = 1
			check("trogon.pose.cs_pose")
			if tc.gpu {
				if stats := r.GPUAnimationStats(); stats.GITriangles == 0 || stats.GIJoints != 0 || d.dispatches["dynamicgi.skin"] == 0 || d.dispatches["dynamicgi.probes"] == 0 {
					t.Fatal("missing GPU pose consumer", stats, d.dispatches)
				}
				if err := r.SetDynamicGI(GIConfig{}); err != nil {
					t.Fatal(err)
				}
			}
			ref := posePlayback{clip: clip, tracks: tracks}
			ref.sample(p)
			if !slices.Equal(original, p.Joints) || !tc.gpu && !bytes.Equal(r.jointData, uploadBytes(ref.scratch)) {
				t.Fatal("packet changed or CPU clip upload missing")
			}

			if err := r.SetPosePlayback(nil, nil); err != nil {
				t.Fatal(err)
			}
			p = packet(nil, 0)
			packetCrowd(t, r, p)
			cyclePalettes(p, 0, 16)
			check("trogon.pose.cs_gather")
			if !bytes.Equal(r.jointData, uploadBytes(p.Joints)) {
				t.Fatal("incorrect packet palette upload")
			}
		})
	}
}

func TestPoseProgramLimits(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{AntiAliasing: AAOff})
	defer closeAll(t, r, dev)
	r.dev = &playbackDevice{Device: dev}
	// 42 complete three-joint actors fit in one 128-matrix program group.
	// Their history copies require two independent 64-matrix groups.
	a := posePlayback{clip: programRig(t, 3), tracks: make([]PoseTrack, 42)}
	p := &gfx.FramePacket{}
	r.limits.MaxComputeWorkgroupsPerDimension = 1
	fits := func() bool { return a.canCompute(r, p, len(a.tracks)*a.clip.joints) }
	if !fits() {
		t.Fatal("unnecessary fallback for a packed program")
	}
	a.tracks = append(a.tracks, PoseTrack{})
	if fits() {
		t.Fatal("packed a partial actor across the dispatch boundary")
	}
	a.tracks = a.tracks[:42]
	r.aa = AATemporal
	if fits() {
		t.Fatal("accepted oversized history dispatch")
	}
	r.limits.MaxComputeWorkgroupsPerDimension = 2
	if !fits() {
		t.Fatal("rejected exact history dispatch limit")
	}
	r.limits.MaxComputeWorkgroupStorageSize = 128*jointStride - 1
	if fits() {
		t.Fatal("accepted undersized program workgroup memory")
	}
	r.limits = gfx.BaselineLimits()
	r.limits.MaxStorageBufferBindingSize = 2*126*jointStride - 1
	if fits() {
		t.Fatal("accepted oversized history storage")
	}
	r.aa = AAOff
	r.limits.MaxStorageBufferBindingSize = 126 * jointStride
	if !fits() {
		t.Fatal("rejected exact output storage limit")
	}
	r.limits.MaxBufferSize = 126*jointStride - 1
	if fits() {
		t.Fatal("accepted oversized output")
	}
	r.limits = gfx.BaselineLimits()
	a.tracks = a.tracks[:1]
	r.limits.MaxStorageBufferBindingSize = uint64(len(a.clip.samples))*jointStride - 1
	if fits() {
		t.Fatal("accepted oversized sample table")
	}
}
