package render

import (
	"encoding/binary"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestVulkanMotionStream(t *testing.T) {
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	panel := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(panel, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	calls := 0
	effect := streamEffect(&calls)
	effect.WGSL = `
fn deform_vertex(i:u32, p:vec3<f32>, n:vec3<f32>, controls:vec4<f32>) -> DeformedVertex {
    return DeformedVertex(p + vec3<f32>(controls.x,0.0,0.0), n);
}`
	d, err := r.NewDeformationStream(standardOf(panel), effect)
	if err != nil {
		t.Fatal(err)
	}
	if !d.GPU() {
		t.Skip("requires GPU deformation")
	}
	p.Environment.RayTracing = false
	id := d.Mesh()
	p.Instances = []gfx.Instance{{Mesh: id, MotionID: 1, Transform: mgl32.Translate3D(0, 0, -2), Color: white},
		{Mesh: id, MotionID: 2, Transform: mgl32.Translate3D(5, 0, -2), Color: white}}
	for range 4 {
		p.Frame++
		s.draw()
	}
	snap := r.motion.snapshots.meshes[id]
	if snap == nil || !snap.ready {
		t.Fatal("no initial pose")
	}
	vel := make([]byte, w*h*8)
	check := func(want uint16, dispatches int) {
		t.Helper()
		p.Frame++
		s.draw()
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, vel); err != nil {
			t.Fatal(err)
		}
		b := vel[8*(h/2*w+w/2):]
		dx, tag := binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[6:])
		// Allow FP16 subnormals up to 2^-16 NDC, below 0.001 pixel at this width.
		if (want != 0 && (dx+1 < want || dx > want+1)) || (want == 0 && dx&0x7fff > 0x0100) || tag != 0x3c00 {
			t.Errorf("frame %d velocity %04x tag %04x, want %04x", p.Frame, dx, tag, want)
		}
		count := 0
		for _, c := range r.cmds.Cmds {
			if c.Op == gfx.OpSetBindGroup && c.ID == uint64(snap.group) {
				count++
			}
		}
		if count != dispatches || snap.revision != d.live.revision || calls != 0 {
			t.Fatalf("captures=%d submitted=%d live=%d host=%d", count, snap.revision, d.live.revision, calls)
		}
	}
	step := float32(.25) / p.Views[0].Proj[0]
	move := func(rev uint64, x float32) {
		if err := d.Update(rev, mgl32.Vec4{x}); err != nil {
			t.Fatal(err)
		}
	}
	move(1, step*2)
	move(2, step)
	check(0xb000, 1)
	check(0, 0)
	move(3, 0)
	check(0x3000, 1)
	if err := d.Close(); err != nil || len(r.motion.snapshots.meshes) != 0 {
		t.Fatal("stream cleanup", err)
	}
}
