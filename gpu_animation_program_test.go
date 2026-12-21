package render

import (
	"errors"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func programRig(t testing.TB, n int) *PoseClip {
	t.Helper()
	joints := make([]PoseJoint, n)
	for i := range joints {
		joints[i] = PoseJoint{Parent: uint32(i), Rest: mgl32.Translate3D(.01, .02, 0), InverseBind: mgl32.Translate3D(-.01*float32(i+1), -.02*float32(i+1), 0)}
		if i%3 == 0 {
			joints[i].Layers = []PoseLayer{
				{Samples: []mgl32.Mat4{mgl32.Ident4(), mgl32.Translate3D(.02, -.05, .1)}, Cycles: 1, Factors: PoseControls{7: 1}},
				{Axis: mgl32.Vec3{1, -2, 1}, Angle: .17, Pivot: mgl32.Vec3{.05, -.04, 0}, Factors: PoseControls{0: 1, 4: -.1}, Cycles: -2, Phase: .11, Translation: mgl32.Vec3{0, .09, 0}},
			}
		}
	}
	c, err := NewPoseProgram(13, joints)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPoseProgramHierarchy(t *testing.T) {
	identity := mgl32.Ident4()
	samples := []mgl32.Mat4{identity, mgl32.Translate3D(4, 0, 0)}
	joints := []PoseJoint{
		{Rest: identity, InverseBind: mgl32.Translate3D(-5, 0, 0), Layers: []PoseLayer{{Axis: mgl32.Vec3{0, 0, 2}, Angle: math.Pi / 2, Factors: PoseControls{3: 1}}}},
		{Parent: 1, Rest: mgl32.Translate3D(2, 0, 0), InverseBind: mgl32.Translate3D(-1, 0, 0), Layers: []PoseLayer{{Samples: samples, Cycles: 1, Factors: PoseControls{7: 1}}}},
		{Parent: 1, Rest: identity, InverseBind: identity, Layers: []PoseLayer{{Translation: mgl32.Vec3{0, 1, 0}, Weight: 1, Cycles: 1}}},
	}
	c, err := NewPoseProgram(4, joints)
	if err != nil {
		t.Fatal(err)
	}
	clear(joints)
	clear(samples)
	var got [3]mgl32.Mat4
	for tick := range 4 {
		c.sampleActor(&gfx.FramePacket{Tick: uint64(tick)}, PoseTrack{FramesPerTick: 1, Controls: PoseControls{3: 1, 7: .5}}, got[:])
		expected := [3]mgl32.Vec3{{0, -5, 0}, {0, float32(min(tick, 4-tick)), 0}, {[4]float32{0, -1, 0, 1}[tick], 0, 0}}
		for i, m := range got {
			if !finite(m[:]...) || m.Col(3).Vec3().Sub(expected[i]).Len() > .00001 {
				t.Fatalf("tick=%d joint=%d translation=%v expected %v", tick, i, m.Col(3), expected[i])
			}
		}
	}
}

func TestPoseProgramValidationAndBounds(t *testing.T) {
	identity := mgl32.Ident4()
	j := PoseJoint{Rest: identity, InverseBind: identity}
	bad := func(period int, joints []PoseJoint) {
		t.Helper()
		if _, err := NewPoseProgram(period, joints); err == nil {
			t.Fatal("accepted invalid program", period, joints)
		}
	}
	bad(0, []PoseJoint{j})
	bad(1, nil)
	bad(1, []PoseJoint{{Rest: identity, InverseBind: identity, Parent: 1}})
	bad(1, []PoseJoint{{Rest: identity}})
	for _, layer := range []PoseLayer{{Angle: 1}, {Samples: []mgl32.Mat4{{}}}, {Samples: []mgl32.Mat4{identity}, Angle: 1}, {Weight: float32(math.NaN())}, {Translation: mgl32.Vec3{math.MaxFloat32}}, {Factors: PoseControls{2: float32(math.Inf(-1))}}} {
		j.Layers = []PoseLayer{layer}
		bad(1, []PoseJoint{j})
	}
	c := programRig(t, 128)
	var got [128]mgl32.Mat4
	for step := range 80 {
		c.sampleActor(&gfx.FramePacket{Tick: uint64(step), Alpha: .25}, PoseTrack{FramesPerTick: -.8, Controls: PoseControls{0: 1, 4: -1, 7: .6}}, got[:])
		v := mgl32.Vec3{3, -2, 4}
		for i, m := range got {
			p := m.Mul4x1(v.Vec4(1)).Vec3()
			if !finite(p[:]...) || p.Len() > c.translation+c.stretch*v.Len() || p.Sub(v).Len() > c.translation+c.displacement*v.Len() {
				t.Fatalf("bad envelope %d %d: %v", step, i, p)
			}
		}
	}
}

func TestPoseProgramUpdates(t *testing.T) {
	for _, gpu := range []bool{false, true} {
		r, d := newRenderer(t, null.Config{Lag: 2}, Config{AntiAliasing: AAOff})
		p := posedShadowScene(t, r, 5)
		device := &playbackDevice{Device: d}
		if gpu {
			r.dev = device
		}
		c := programRig(t, 2)
		tracks := make([]PoseTrack, 5)
		if err := r.SetPosePlayback(c, tracks); err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{-1, 5} {
			if r.SetPoseControls(i, PoseControls{}) == nil {
				t.Fatal("bad actor")
			}
		}
		if r.SetPoseControls(2, PoseControls{1.1}) == nil || r.SetPoseControls(2, PoseControls{float32(math.NaN())}) == nil {
			t.Fatal("bad channels")
		}
		checkViewSubmit(t, r, p, 1, true)
		if r.GPUAnimationStats().GPU != gpu {
			t.Fatal(r.GPUAnimationStats())
		}
		var old rayClipPose
		if gpu {
			old = r.animation.rayPose(3)
		}
		checkViewSubmit(t, r, p, 1, false)
		for _, x := range []float32{.25, .5, .5} {
			if err := r.SetPoseControls(2, PoseControls{x}); err != nil {
				t.Fatal(err)
			}
		}
		checkViewSubmit(t, r, p, 1, true)
		if got := r.GPUAnimationStats(); gpu && (got.ClipBytes != 0 || got.ControlBytes != 48 || got.Dispatches != 1 || r.animation.rayPose(3) == old) {
			t.Fatal("program transfer", got)
		}
		for i := range tracks {
			if r.animation.changedPalette(p, uint32(i+1)) != (i == 2) {
				t.Fatal("dirty palette", i)
			}
		}
		if !gpu && r.animation.scratch[0] == r.animation.scratch[4] {
			t.Fatal("ignored control")
		}
		tracks[2].Controls = PoseControls{.5}
		if err := r.SetPosePlayback(c, tracks); err != nil {
			t.Fatal(err)
		}
		checkViewSubmit(t, r, p, 1, false)
		tracks[3].Controls = PoseControls{7: 1}
		if err := r.SetPosePlayback(c, tracks); err != nil {
			t.Fatal(err)
		}
		if gpu {
			device.fail = true
			if _, err := r.RenderIfChanged(p, 1); !errors.Is(err, gfx.ErrUnsupported) {
				t.Fatal("failed update not returned", err)
			}
		}
		checkViewSubmit(t, r, p, 1, true)
		if gpu && r.GPUAnimationStats().ControlBytes != 16+5*48 {
			t.Fatal("incomplete retry", r.GPUAnimationStats())
		}
		closeAll(t, r, d)
	}
}

func TestVulkanPoseProgram(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 96, 64, Config{AntiAliasing: AATemporal, DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	dev := r.dev
	r.dev = readableJoints{dev}
	if err := r.ensureJointBuffer(1024); err != nil {
		t.Fatal(err)
	}
	r.dev = dev
	id := s.mesh(motionTriangle(true))
	// Exercise all quadrants and both ends of the shader's reduction range.
	angles := []float32{-131072, -8192, -4.5, -math.Pi / 2, math.Pi / 4, math.Pi, 5.3, 8192, 8193, 131072}
	joints := make([]PoseJoint, len(angles))
	for i, angle := range angles {
		joints[i] = PoseJoint{Rest: mgl32.Ident4(), InverseBind: mgl32.Ident4(),
			Layers: []PoseLayer{{Axis: mgl32.Vec3{1, -2, 1}, Angle: angle, Weight: 1}}}
	}
	// Keep the skinned triangle moving so every frame exercises GI updates.
	joints[0].Layers = append(joints[0].Layers, PoseLayer{Translation: mgl32.Vec3{0, .1, 0}, Cycles: 1, Weight: 1, Factors: PoseControls{7: -1}})
	turns, err := NewPoseProgram(13, joints)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*PoseClip{programRig(t, 1), programRig(t, 3), programRig(t, 65), programRig(t, 128), turns} {
		n := c.joints
		p.Palettes, p.Joints = nil, nil
		tracks := make([]PoseTrack, 1+128/n)
		for i := range tracks {
			p.AddPalette(n)
			tracks[i] = PoseTrack{Frame: float32(i) * .1, FramesPerTick: -.4, Controls: PoseControls{0: float32(i%9) * .1, 4: -1, 7: .6}}
		}
		p.Instances = []gfx.Instance{{Mesh: id, MotionID: 1, Transform: mgl32.Translate3D(0, 0, -2), Color: mgl32.Vec4{1, 1, 1, 1}, Palette: 1}}
		if err := r.SetPosePlayback(c, tracks); err != nil {
			t.Fatal(err)
		}
		got := make([]mgl32.Mat4, len(p.Joints))
		ref := posePlayback{clip: c, tracks: tracks}
		for frame, tick := range []uint64{255, 256, 256, 1<<32 + 3} {
			if frame == 2 {
				tracks[0].Controls = PoseControls{0: .4, 7: .3}
				if err := r.SetPoseControls(0, tracks[0].Controls); err != nil {
					t.Fatal(err)
				}
			}
			p.Frame++
			p.Tick, p.Alpha = tick, .25
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			stats := r.GPUAnimationStats()
			if !stats.GPU || stats.GIJoints != 0 || stats.GITriangles != 1 || stats.Dispatches != 3 || stats.GIPoseDispatches != 1 {
				t.Fatal(n, frame, stats)
			}
			if err := dev.(gfx.BufferReader).ReadBuffer(r.shared.joints, 0, uploadBytes(got)); err != nil {
				t.Fatal(err)
			}
			ref.sample(p)
			for i, m := range got {
				if !m.ApproxFuncEqual(ref.scratch[i], func(a, b float32) bool { return abs32(a-b) < .0005 }) {
					t.Fatalf("%d joints frame %d output %d GPU %v CPU %v", n, frame, i, m, ref.scratch[i])
				}
			}
		}
	}
}

func TestPoseProgramPortableRays(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AAOff, GPUInstances: true})
	defer closeAll(t, r, d)
	r.dev = &playbackDevice{Device: d}
	p := posedShadowScene(t, r, 6)
	p.Environment.RayTracing = true
	p.Instances[1].Palette = 1
	p.Instances[2].Palette = 1
	c := programRig(t, 2)
	tracks := make([]PoseTrack, 6)
	if err := r.SetPosePlayback(c, tracks); err != nil {
		t.Fatal(err)
	}
	settle(t, r, p)
	scene := NewScene(p)
	if _, err := r.RenderScene(scene); err != nil {
		t.Fatal(err)
	}
	if !r.GPUAnimationStats().GPU {
		t.Fatal("portable traversal disabled GPU raster pose")
	}
	if len(r.animation.scratch) != len(p.Joints) || r.animation.scratch[2] != (mgl32.Mat4{}) {
		t.Fatal("sampled an unused palette")
	}
	if err := r.SetPoseControls(0, PoseControls{.5}); err != nil {
		t.Fatal(err)
	}
	if drew, err := r.RenderScene(scene); err != nil || !drew {
		t.Fatal(drew, err)
	}
	if stats := r.GPUAnimationStats(); !stats.GPU || stats.RayJoints != 2 || r.RayInstancesVisited() != 3 {
		t.Fatal(stats, r.RayInstancesVisited())
	}
	in := scene.Instance(0)
	in.Transform[12]++
	scene.SetInstance(0, in)
	if _, err := r.RenderScene(scene); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); stats.RayJoints != 0 || stats.Dispatches != 0 {
		t.Fatal(stats)
	}
}

func TestPoseProgramFallbackEdits(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AAOff, GPUInstances: true})
	defer closeAll(t, r, d)
	p := posedShadowScene(t, r, 16)
	p.Environment.RayTracing = true
	if err := r.SetPosePlayback(programRig(t, 2), make([]PoseTrack, 16)); err != nil {
		t.Fatal(err)
	}
	settle(t, r, p)
	scene := NewScene(p)
	if _, err := r.RenderScene(scene); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 7, 15} {
		if err := r.SetPoseControls(i, PoseControls{.5}); err != nil {
			t.Fatal(err)
		}
		if drew, err := r.RenderScene(scene); err != nil || !drew {
			t.Fatal(drew, err)
		}
		if r.GPUAnimationStats().GPU || r.RayInstancesVisited() != 1 {
			t.Fatal(r.GPUAnimationStats(), r.RayInstancesVisited())
		}
	}
}
