package render

import (
	"encoding/binary"
	"os"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestPoseConsumers(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	r.dev = &playbackDevice{Device: d}
	p := posedShadowScene(t, r, 3)
	for i := range p.Instances {
		p.Instances[i].MotionID = uint64(i + 1)
	}
	orig := slices.Clone(p.Joints)
	clip := playbackClip(t)
	tracks := []PoseTrack{{FramesPerTick: 1}, {Frame: 1}, {Frame: 2, FramesPerTick: -1}}
	if err := r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	g := &r.autoGI
	g.init()
	for _, in := range p.Instances {
		g.src.Meshes[in.Mesh] = motionTriangle(true)
		g.src.Materials[in.Material] = &gfx.MaterialDesc{}
	}
	for tick := range 3 {
		p.Tick = uint64(tick)
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if got := r.GPUAnimationStats(); !got.GPU || got.Dispatches != 3 {
			t.Fatal(got)
		}
		q := *p
		q.Instances = slices.Clone(p.Instances[:2])
		q.Instances = append(q.Instances, p.Instances[0])
		joints := r.animation.giJoints(&q, g)
		ref := posePlayback{clip: clip, tracks: tracks}
		ref.sample(p)
		if !slices.Equal(joints[:4], ref.scratch[:4]) || joints[4] != (mgl32.Mat4{}) {
			t.Fatal("GI palette mismatch")
		}
		r.animation.giJoints(&q, g)
		want := uint32(2)
		if tick == 0 {
			want = 4
		}
		if got := r.GPUAnimationStats().GIJoints; got != want {
			t.Fatalf("sampled %d GI joints, want %d", got, want)
		}
	}
	if !slices.Equal(orig, p.Joints) {
		t.Fatal("modified caller palettes")
	}
	if err := r.SetPosePlayback(nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(r.motion.last) != 0 {
		t.Fatal("retained invalid history")
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
}

// Include the actual buffers consumed by raster and the probe builder in
// readbacks. No readback flags are needed in production.
type poseReadback struct {
	*parityDevice
	triangles gfx.BufferID
	skin      gfx.PipelineID
}

func (d *poseReadback) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	b := *desc
	switch b.Label {
	case "skin.joints", "pose.gi", "dynamicgi.input":
		b.Usage |= gfx.BufferCopySrc
	}
	return d.parityDevice.CreateBuffer(&b)
}

func (d *poseReadback) CreateBindGroup(desc *gfx.BindGroupDesc) (gfx.BindGroupID, error) {
	if desc.Label == "dynamicgi.scene" {
		for _, e := range desc.Entries {
			if e.Binding == 2 {
				d.triangles = e.Buffer
			}
		}
	}
	return d.parityDevice.CreateBindGroup(desc)
}

func (d *poseReadback) CreateComputePipeline(desc *gfx.ComputePipelineDesc) (gfx.PipelineID, error) {
	id, err := d.parityDevice.CreateComputePipeline(desc)
	if desc.Label == "dynamicgi.skin" {
		d.skin = id
	}
	return id, err
}

func requirePoseBackend(t *testing.T, backend gfx.Backend) {
	t.Helper()
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for pose readback", backend)
	}
}

func newPoseStage(t *testing.T, backend gfx.Backend, w, h int, cfg Config) (*stage, *poseReadback) {
	t.Helper()
	requirePoseBackend(t, backend)
	s, native := newParityStage(t, w, h, cfg)
	d := &poseReadback{parityDevice: native}
	s.r.dev = d
	return s, d
}

func (d *poseReadback) checkDispatches(t *testing.T, r *Renderer, gi bool) {
	t.Helper()
	if !r.GPUAnimationStats().GPU || d.dispatches[r.animation.pipe] == 0 {
		t.Fatal("missing GPU pose dispatch", r.GPUAnimationStats())
	}
	if gi && (r.autoGI.hostDeformation || d.dispatches[d.skin] == 0 || d.dispatches[d.probes] == 0) {
		t.Fatalf("GPU skin dispatches %d, probe dispatches %d, host deformation %t", d.dispatches[d.skin], d.dispatches[d.probes], r.autoGI.hostDeformation)
	}
}

// GI must evaluate a separate palette while the raster palette still
// contains the previous frame's joints for temporal motion.
func (d *poseReadback) checkPalettes(t *testing.T, r *Renderer, want []mgl32.Mat4, tolerance float32) {
	t.Helper()
	d.checkDispatches(t, r, true)
	if r.animation.giOutput == 0 || r.animation.giOutput == r.shared.joints {
		t.Fatal("missing separate GI palette")
	}
	for _, id := range []gfx.BufferID{r.shared.joints, r.animation.giOutput} {
		got := make([]mgl32.Mat4, len(want))
		if err := d.ReadBuffer(id, 0, uploadBytes(got)); err != nil {
			t.Fatal(err)
		}
		for i, m := range got {
			if !m.ApproxFuncEqual(want[i], func(a, b float32) bool { return abs32(a-b) < tolerance }) {
				t.Fatalf("GI palette %t, joint %d/%d GPU %v CPU %v", id == r.animation.giOutput, i, len(want), m, want[i])
			}
		}
	}
}

func TestVulkanPosePlaybackMotion(t *testing.T) { checkPosePlaybackMotion(t, gfx.BackendVulkan) }
func TestDX12PosePlaybackMotion(t *testing.T)   { checkPosePlaybackMotion(t, gfx.BackendDX12) }
func TestMetalPosePlaybackMotion(t *testing.T)  { checkPosePlaybackMotion(t, gfx.BackendMetal) }

func checkPosePlaybackMotion(t *testing.T, backend gfx.Backend) {
	requirePoseBackend(t, backend)
	for _, gi := range []bool{false, true} {
		t.Run(map[bool]string{false: "Raster", true: "AutomaticGI"}[gi], func(t *testing.T) { testPlaybackMotion(t, backend, gi) })
	}
}

func testPlaybackMotion(t *testing.T, backend gfx.Backend, gi bool) {
	const w, h = 96, 64
	s, d := newPoseStage(t, backend, w, h, Config{AntiAliasing: AATemporal, DynamicGI: GIConfig{Enabled: gi, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	pal, _ := p.AddPalette(1)
	step := float32(.125) / p.Views[0].Proj[0]
	clip, err := NewPoseClip(1, []mgl32.Mat4{mgl32.Ident4(), mgl32.Translate3D(step, 0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(motionTriangle(true)), MotionID: 1, Transform: mgl32.Translate3D(-1, -.78, -2).Mul4(mgl32.Scale3D(2, 1.55, 1)), Color: mgl32.Vec4{1, 1, 1, 1}, Palette: pal}}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.SetPosePlayback(clip, []PoseTrack{{FramesPerTick: 1}}); err != nil {
		t.Fatal(err)
	}
	p.Tick = 0
	s.draw()
	velocity := make([]byte, w*h*8)
	for i, dx := range []uint16{0xb000, 0x3000, 0} {
		p.Frame++
		p.Tick = uint64(min(i+1, 2))
		s.draw()
		if stats := r.GPUAnimationStats(); !stats.GPU || gi && i < 2 && (stats.GITriangles != 1 || stats.GIJoints != 0) {
			t.Fatal("playback fell back", stats)
		}
		d.checkDispatches(t, r, gi)
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, velocity); err != nil {
			t.Fatal(err)
		}
		data := velocity[8*(43*w+39):]
		x, flag := binary.LittleEndian.Uint16(data), binary.LittleEndian.Uint16(data[6:])
		if dx == 0 {
			// Subnormal half floats are below the motion pass tolerance.
			if x&0x7fff <= 0x0400 {
				x = 0
			}
		}
		if x+1 < dx || x > dx+1 || flag != 0x3c00 {
			t.Fatalf("frame %d: velocity %04x flag %04x, want %04x 3c00", i, x, flag, dx)
		}
	}
}

func poseProbeScene(t *testing.T, s *stage) {
	t.Helper()
	r, p := s.r, s.p
	pal, _ := p.AddPalette(2)
	p.AddPalette(2)
	// Only the second joint of playbackClip moves.
	mesh := motionTriangle(true)
	for i := range mesh.Skin {
		mesh.Skin[i].Joints[0] = 1
	}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(mesh), Transform: mgl32.Translate3D(0, 0, -2), Color: mgl32.Vec4{1, 1, 1, 1}, Palette: pal}}
	if err := r.SetPosePlayback(playbackClip(t), []PoseTrack{{FramesPerTick: 1}, {FramesPerTick: -1}}); err != nil {
		t.Fatal(err)
	}
}

// The first corner in the actual probe triangle buffer is the origin,
// translated by the selected joint and then the model transform.
func (d *poseReadback) checkTriangle(t *testing.T, s *stage, gpuSkin bool) {
	t.Helper()
	d.checkDispatches(t, s.r, gpuSkin)
	want := [...]mgl32.Vec3{{0, 0, -2}, {1, 0, -2}, {0, 1, -2}}
	var got mgl32.Vec3
	if err := d.ReadBuffer(d.triangles, 0, uploadBytes(got[:])); err != nil {
		t.Fatal(err)
	}
	if got != want[s.p.Tick] {
		t.Fatalf("tick %d: GI triangle starts at %v, want %v", s.p.Tick, got, want[s.p.Tick])
	}
}

func TestVulkanPosePlaybackGI(t *testing.T) { checkPosePlaybackGI(t, gfx.BackendVulkan) }
func TestDX12PosePlaybackGI(t *testing.T)   { checkPosePlaybackGI(t, gfx.BackendDX12) }
func TestMetalPosePlaybackGI(t *testing.T)  { checkPosePlaybackGI(t, gfx.BackendMetal) }

func checkPosePlaybackGI(t *testing.T, backend gfx.Backend) {
	s, d := newPoseStage(t, backend, 96, 64, Config{AntiAliasing: AAOff, DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	poseProbeScene(t, s)
	s.draw()
	d.checkTriangle(t, s, true)
	p.Tick = 1
	p.Sun.Color[0] = -1
	if err := r.Render(p); err == nil || r.animation.valid {
		t.Fatalf("expected GI rejection before dispatch, got %v", err)
	}
	p.Sun.Color[0] = 0
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); !stats.GPU || stats.Dispatches != 1 {
		t.Fatal("skipped GPU retry", stats)
	}
	d.checkTriangle(t, s, true)
	p.Tick++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); !stats.GPU || stats.GIJoints != 0 || stats.GITriangles != 1 {
		t.Fatal(stats)
	}
	d.checkTriangle(t, s, true)
	if _, ok := r.GIProgress(); !ok || p.Joints[0] != (mgl32.Mat4{}) {
		t.Fatal("inactive GI or overwritten packet")
	}
	// A new clip can have the same controls, frame and palette allocation.
	if err := r.SetPosePlayback(playbackClip(t), []PoseTrack{{FramesPerTick: 1}, {FramesPerTick: -1}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); stats.GITriangles != 1 || stats.GIJoints != 0 {
		t.Fatal("reused retired clip", stats)
	}
	// Advancing an unused track must leave GI geometry resident.
	if err := r.SetPosePlayback(r.animation.clip, []PoseTrack{{Frame: 2}, {FramesPerTick: -1}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	p.Tick++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); stats.GITriangles != 0 || stats.GIJoints != 0 || stats.Dispatches != 1 {
		t.Fatal("reskinned frozen actor", stats)
	}
}

// Expose a device that can shade probes and sample palettes but cannot
// run the larger workgroups required by GPU tree construction.
type limitedPoseTree struct{ gfx.Device }

func (d limitedPoseTree) Caps() gfx.Caps {
	caps := d.Device.Caps()
	caps.Limits.MaxComputeInvocationsPerWorkgroup = 64
	return caps
}

func TestVulkanPosePlaybackHostTree(t *testing.T) { checkPosePlaybackHostTree(t, gfx.BackendVulkan) }
func TestDX12PosePlaybackHostTree(t *testing.T)   { checkPosePlaybackHostTree(t, gfx.BackendDX12) }
func TestMetalPosePlaybackHostTree(t *testing.T)  { checkPosePlaybackHostTree(t, gfx.BackendMetal) }

func checkPosePlaybackHostTree(t *testing.T, backend gfx.Backend) {
	s, d := newPoseStage(t, backend, 96, 64, Config{AntiAliasing: AAOff, DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	poseProbeScene(t, s)
	dev := r.dev
	r.dev = limitedPoseTree{dev}
	defer func() { r.dev = dev }()
	for tick := range 3 {
		p.Tick = uint64(tick)
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		stats := r.GPUAnimationStats()
		if _, active := r.GIProgress(); !active || !stats.GPU || stats.GIJoints != 2 || stats.GITriangles != 0 || stats.Dispatches != 1 {
			t.Fatal("host tree fallback", tick, stats, active)
		}
		d.checkTriangle(t, s, false)
		if d.dispatches[d.skin] != 0 || d.dispatches[d.probes] == 0 {
			t.Fatal("expected CPU skinning with GPU probes")
		}
		if p.Joints[1] != (mgl32.Mat4{}) {
			t.Fatal("CPU mirror leaked into packet")
		}
	}
}
