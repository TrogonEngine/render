//go:build trogon_rayquery && !rust && !(js && wasm)

package render

import (
	"encoding/binary"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Read back the native BLAS input in this test only. The same data is
// consumed directly by the shading pass in production.
func TestNativeRayDeformation(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan ray queries")
	}
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	requireRayDevice(t, s)
	p, r := s.p, s.r
	p.Environment.RayTracing = true
	m := cube()
	m.Morphs = []gfx.MorphTarget{
		{Vertices: []uint32{0, 1, 2}, Position: [][3]float32{{0, 0, 2}, {0, 0, 2}, {0, 0, 2}}},
		{Vertices: []uint32{1}, Normal: [][3]float32{{1, 0, -1}}},
	}
	unskinned := s.mesh(m)
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i] = gfx.Influence{Joints: [4]uint16{0, 1}, Weights: [4]float32{.5, .5}}
	}
	id := s.mesh(m)
	pal, joints := p.AddPalette(2)
	joints[0] = mgl32.Scale3D(-2, 1, 2)
	joints[1] = mgl32.Translate3D(6, 0, 0).Mul4(joints[0])
	p.Morphs = []gfx.MorphWeight{{Weight: .5}, {Target: 1, Weight: 1}}
	shape := gfx.MorphRange{Count: 2}
	p.Instances = []gfx.Instance{
		{Mesh: id, Palette: pal, Morphs: shape, Transform: mgl32.Translate3D(0, 0, -6)},
		{Mesh: unskinned, Morphs: shape, Transform: mgl32.Translate3D(0, 0, -4)},
	}
	if err := r.SetGraphicsFeatures(true, false, false); err != nil {
		t.Fatal(err)
	}
	expected := joints
	check := func() {
		t.Helper()
		p.Frame++
		s.draw()
		scene := &r.rt
		if !r.HardwareRayQueriesActive() || !scene.gpu.enabled || scene.gpu.bytes != 2*rayTriangleSize || len(scene.poses.tris) != 0 {
			t.Fatalf("GPU deformation inactive (native %t, failed %t, output %d)", r.HardwareRayQueriesActive(), scene.gpu.failed, scene.gpu.bytes)
		}
		var data [2 * rayTriangleSize]byte
		if err := r.dev.(gfx.BufferReader).ReadBuffer(scene.blasTris, scene.staticTris, data[:]); err != nil {
			t.Fatal(err)
		}
		for key, g := range scene.poses.cache {
			mesh := scene.meshes[key.mesh]
			d := mesh.deform
			for i, corner := range mesh.parts[key.part].corners {
				at := uint64(g.triOff)*rayTriangleSize - scene.staticTris + uint64(i*16)
				b := data[at:]
				v := d.vertices[corner].morph(corner, d.deltas, r.morphs.data[:2*gpuMorphActiveSize])
				if key.palette != 0 {
					v = v.skin(d.skin[corner], expected)
				}
				if got := rayPosition(b); !got.ApproxEqualThreshold(v.pos, 1e-5) || binary.LittleEndian.Uint32(b[12:]) != octNormal(v.normal) {
					t.Fatalf("mesh %d corner %d got %v normal %08x, want %v normal %08x", key.mesh, corner, got, binary.LittleEndian.Uint32(b[12:]), v.pos, octNormal(v.normal))
				}
			}
		}
	}
	check()
	check()
	if !r.RayBuildStats().SceneReused || r.rt.gpu.cmd.Len() != 0 {
		t.Fatal("unchanged pose was recomputed")
	}
	p.Instances[0], p.Instances[1] = p.Instances[1], p.Instances[0]
	check()
	if r.RayBuildStats().Reused != 2 {
		t.Fatal("reordered poses did not reuse BLAS")
	}
	p.Morphs[0].Weight = -.25
	check()
	if r.RayBuildStats().Refit != 2 {
		t.Fatal("changed weights did not update both poses")
	}
	// A shared sampled clip writes the joints immediately before the
	// native deformation dispatch. Leave packet joints at their old pose.
	clip := playbackClip(t)
	tracks := []PoseTrack{{FramesPerTick: 1}}
	if err := r.SetPosePlayback(clip, tracks); err != nil {
		t.Fatal(err)
	}
	ref := posePlayback{clip: clip, tracks: tracks}
	for _, tick := range []uint64{0, 1, 256} {
		p.Tick, p.Alpha = tick, .5
		ref.sample(p)
		expected = ref.scratch
		check()
		if stats := r.GPUAnimationStats(); !stats.GPU || stats.Dispatches != 1 || len(r.animation.scratch) != 0 || r.RayBuildStats().Refit != 1 {
			t.Fatalf("clip tick %d: %+v, ray builds %+v", tick, stats, r.RayBuildStats())
		}
	}
	if err := r.SetGraphicsFeatures(false, false, false); err != nil {
		t.Fatal(err)
	}
	s.draw()
	if r.HardwareRayQueriesActive() || len(r.rt.poses.tris) != 2*rayTriangleSize {
		t.Fatal("portable pose fallback missing")
	}
	if err := r.DestroyMesh(id); err != nil {
		t.Fatal(err)
	}
	if len(r.rt.gpu.corners) != 1 {
		t.Fatal("mesh retained corner buffers")
	}
}
