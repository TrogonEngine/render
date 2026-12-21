package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestProceduralPoseValidationAndBounds(t *testing.T) {
	rest := mgl32.Ident4()
	if _, err := NewProceduralPose(1, []PoseOscillator{{Rest: rest}}); err == nil {
		t.Fatal("accepted empty period")
	}
	for _, joint := range []PoseOscillator{
		{}, {Rest: rest, Angle: 1}, {Rest: rest, Pivot: mgl32.Vec3{float32(math.NaN())}},
		{Rest: rest, Phase: float32(math.Inf(-1))}, {Rest: rest, Translation: mgl32.Vec3{math.MaxFloat32}},
	} {
		if _, err := NewProceduralPose(4, []PoseOscillator{joint}); err == nil {
			t.Fatal("accepted invalid joint", joint)
		}
	}
	joints := []PoseOscillator{{Rest: rest, Axis: mgl32.Vec3{0, 0, 4}, Pivot: mgl32.Vec3{1, 0, 0}, Angle: math.Pi / 2, Translation: mgl32.Vec3{0, 0, 2}}}
	clip, err := NewProceduralPose(4, joints)
	if err != nil {
		t.Fatal(err)
	}
	clear(joints)
	var out [1]mgl32.Mat4
	v := mgl32.Vec3{2, 0, 0}
	for step := range 256 {
		p := gfx.FramePacket{Tick: uint64(step / 64), Alpha: float32(step%64) / 64}
		clip.sampleActor(&p, PoseTrack{FramesPerTick: 1}, out[:])
		point := out[0].Mul4x1(v.Vec4(1)).Vec3()
		if step == 64 && !point.ApproxEqualThreshold(mgl32.Vec3{1, 1, 2}, .00001) {
			t.Fatal("wrong pivot or axis", point)
		}
		if point.Sub(v).Len() > clip.translation+clip.displacement*v.Len() || point.Len() > clip.translation+clip.stretch*v.Len() {
			t.Fatal("nonconservative envelope", step, point)
		}
	}
}

// Opt into readback for this test alone.
type readableJoints struct{ gfx.Device }

func (d readableJoints) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	copy := *desc
	copy.Usage |= gfx.BufferCopySrc
	return d.Device.CreateBuffer(&copy)
}

func TestVulkanPoseProcedural(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 96, 64, Config{AntiAliasing: AATemporal, DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	dev := r.dev
	r.dev = readableJoints{dev}
	if err := r.ensureJointBuffer(r.shared.jointCap + 1); err != nil {
		t.Fatal(err)
	}
	r.dev = dev
	clip, err := NewProceduralPose(11, []PoseOscillator{
		{Rest: mgl32.Translate3D(.1, 0, .05).Mul4(mgl32.Scale3D(1, .7, .8)), Axis: mgl32.Vec3{1, -3, 4}, Pivot: mgl32.Vec3{.25, .25, 0}, Angle: 1.7, Translation: mgl32.Vec3{.1, .2, -.15}, Phase: -1.25},
		{Rest: mgl32.Ident4(), Translation: mgl32.Vec3{.2, .1, .3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tracks := []PoseTrack{{Frame: 2, FramesPerTick: -.5}, {Frame: -1, FramesPerTick: 1.5}}
	pal, _ := p.AddPalette(2)
	p.AddPalette(2)
	p.Instances = []gfx.Instance{{Mesh: s.mesh(motionTriangle(true)), MotionID: 1, Transform: mgl32.Translate3D(0, 0, -2), Color: mgl32.Vec4{1, 1, 1, 1}, Palette: pal}}
	if err := r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	ref := posePlayback{clip: clip, tracks: tracks}
	got := make([]mgl32.Mat4, len(p.Joints))
	for frame, tick := range []uint64{0, 3, 255, 256, 1<<32 + 3} {
		p.Frame, p.Tick, p.Alpha = uint64(frame), tick, .25
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		stats := r.GPUAnimationStats()
		if !stats.GPU || stats.GIJoints != 0 || stats.GITriangles != 1 || stats.Dispatches != 3 || stats.GIPoseDispatches != 1 || (frame == 0) != (stats.ClipBytes == 4*jointStride) {
			t.Fatal(frame, stats)
		}
		if err := dev.(gfx.BufferReader).ReadBuffer(r.shared.joints, 0, uploadBytes(got)); err != nil {
			t.Fatal(err)
		}
		ref.sample(p)
		for i, m := range got {
			if !m.ApproxFuncEqual(ref.scratch[i], func(a, b float32) bool { return abs32(a-b) < .0001 }) {
				t.Fatalf("frame %d joint %d GPU %v CPU %v", frame, i, m, ref.scratch[i])
			}
		}
	}
	p.Frame++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); stats.GITriangles != 0 || stats.GIJoints != 0 || stats.ControlBytes != 0 {
		t.Fatal("repeated frozen work", stats)
	}
}
