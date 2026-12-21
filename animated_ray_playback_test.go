package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type rayPlaybackDevice struct {
	*rayCacheTestDevice
	rejectSubmit, rejectTop bool
	scene                   *rtScene
	top, instances          int
}

func (d *rayPlaybackDevice) CreateRayVertexBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	return d.CreateBuffer(desc)
}

func (d *rayPlaybackDevice) WriteBuffer(id gfx.BufferID, offset uint64, b []byte) error {
	switch id {
	case d.scene.tlasNodes:
		if d.rejectTop {
			return gfx.ErrUnsupported
		}
		d.top += len(b)
	case d.scene.instances:
		d.instances += len(b)
	}
	return d.Device.WriteBuffer(id, offset, b)
}

func (d *rayPlaybackDevice) Submit(list *gfx.CommandList) (gfx.SubmissionIndex, error) {
	if d.rejectSubmit && list == &d.scene.gpu.cmd {
		d.rejectSubmit = false
		return 0, gfx.ErrUnsupported
	}
	return d.Device.Submit(list)
}

func TestNativeRayPlayback(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: true, AntiAliasing: AAOff})
	defer closeAll(t, r, dev)
	d := &rayPlaybackDevice{rayCacheTestDevice: &rayCacheTestDevice{Device: &playbackDevice{Device: dev}}, scene: &r.rt}
	r.dev = d
	m := cube()
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
		m.Skin[i].Joints[0] = 1
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 2)
	p.Environment.RayTracing = true
	for i := range p.Instances {
		pal, joints := p.AddPalette(2)
		joints[1] = mgl32.Translate3D(99, 0, 0) // deliberately unrelated to playback
		p.Instances[i].Palette = pal
	}
	clip := playbackClip(t)
	tracks := []PoseTrack{{FramesPerTick: 1}, {Frame: 1}}
	if err = r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	settle(t, r, p)
	draw := func() {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if !r.GPUAnimationStats().GPU || p.Joints[1][12] != 99 {
			t.Fatalf("lost playback or changed input: %+v", r.GPUAnimationStats())
		}
	}
	d.instances = 0
	p.Tick = 1
	draw()
	if got := r.RayBuildStats(); got.Refit != 1 || got.Reused != 1 || d.instances != 0 || len(r.animation.scratch) != 0 {
		t.Fatalf("moving and frozen poses: %+v, instance writes %d CPU matrices %d", got, d.instances, len(r.animation.scratch))
	}
	if r.GPUAnimationStats().Dispatches != 1 || len(r.rt.gpu.cmd.Cmds) < 10 || r.rt.gpu.cmd.Cmds[1].ID != uint64(r.animation.pipe) {
		t.Fatal("pose computation must precede BLAS deformation")
	}
	draw()
	if !r.RayBuildStats().SceneReused || r.rt.gpu.cmd.Len() != 0 || r.GPUAnimationStats().Dispatches != 0 {
		t.Fatal("unchanged frame performed GPU work")
	}
	tracks[1].Frame = 2
	if err = r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	draw()
	if got := r.RayBuildStats(); got.Refit != 1 || got.Reused != 1 {
		t.Fatalf("track change: %+v", got)
	}
	// A native build can fail after GPU sampling succeeded. Build the
	// portable tree from sampled poses, never from the placeholders.
	d.fail = true
	p.Tick = 2
	draw()
	if r.HardwareRayQueriesActive() || len(r.rt.poses.tris) == 0 || rayPosition(r.rt.poses.tris) != (mgl32.Vec3{0, 1, 0}) {
		t.Fatal("fallback did not use the current clip")
	}
	d.fail = false
	d.rejectSubmit = true
	p.Tick = 3
	draw()
	if d.rejectSubmit || !r.HardwareRayQueriesActive() || rayPosition(r.rt.poses.tris) != (mgl32.Vec3{-1, 0, 0}) || r.GPUAnimationStats().Dispatches != 1 {
		t.Fatal("failed deformation submission lost the raster pose or native fallback")
	}
}

func TestRayResidentInstanceWrites(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	d := &rayPlaybackDevice{rayCacheTestDevice: &rayCacheTestDevice{Device: dev}, scene: &r.rt}
	r.dev = d
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 16)
	p.Environment.RayTracing = true
	settle(t, r, p)
	draw := func(want int) {
		t.Helper()
		d.top, d.instances = 0, 0
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if d.top != 0 || d.instances != want {
			t.Fatalf("got %d node bytes, %d instance bytes, want 0, %d", d.top, d.instances, want)
		}
	}
	draw(0)
	p.Instances[7].Color[0] = 0.25
	draw(gpuRtInstanceSize)
	draw(0)
	d.rejectTop = true
	p.Instances[7].Transform[12] += 0.125
	if err := r.Render(p); err == nil {
		t.Fatal("missing injected node upload failure")
	}
	d.rejectTop = false
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if d.top != len(r.rt.tlas.nodes)*gpuBvhNodeSize || d.instances != gpuRtInstanceSize {
		t.Fatalf("retry wrote %d node bytes, %d instance bytes", d.top, d.instances)
	}
	draw(0)
	p.Instances[7].Transform[12] += 0.125
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if d.top == 0 || d.top >= len(r.rt.tlas.nodes)*gpuBvhNodeSize || d.instances != gpuRtInstanceSize {
		t.Fatalf("sparse edit wrote %d node bytes, %d instance bytes", d.top, d.instances)
	}
}
