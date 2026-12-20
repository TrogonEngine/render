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

func TestVulkanPosePlaybackMotion(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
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
		if !r.GPUAnimationStats().GPU {
			t.Fatal("playback fell back")
		}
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

func TestVulkanPosePlaybackGI(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 96, 64, Config{AntiAliasing: AAOff, DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	pal, _ := p.AddPalette(2)
	p.AddPalette(2)
	p.Instances = []gfx.Instance{{Mesh: s.mesh(motionTriangle(true)), Transform: mgl32.Translate3D(0, 0, -2), Color: mgl32.Vec4{1, 1, 1, 1}, Palette: pal}}
	if err := r.SetPosePlayback(playbackClip(t), []PoseTrack{{FramesPerTick: 1}, {FramesPerTick: -1}}); err != nil {
		t.Fatal(err)
	}
	s.draw()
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
	p.Tick++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.GPUAnimationStats(); !stats.GPU || stats.GIJoints != 2 {
		t.Fatal(stats)
	}
	if _, ok := r.GIProgress(); !ok || p.Joints[0] != (mgl32.Mat4{}) {
		t.Fatal("inactive GI or overwritten packet")
	}
}
