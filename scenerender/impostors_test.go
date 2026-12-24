package scenerender

import (
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
)

type pictureRenderer struct {
	snapshotRenderer
	made, freed int
	fail        bool
}

func (r *pictureRenderer) CreateImpostor(d *render.ImpostorData) (render.Impostor, error) {
	if r.fail {
		return render.Impostor{}, errors.New("no memory")
	}
	r.made++
	return render.Impostor{Mesh: gfx.MeshID(100 + r.made), Material: 9}, nil
}
func (r *pictureRenderer) DestroyImpostor(render.Impostor) error { r.freed++; return nil }

func TestImpostorByDistance(t *testing.T) {
	x := makeSnapshotScene(t, 0)
	r := &pictureRenderer{snapshotRenderer: snapshotRenderer{enabled: true}}
	x.reg.mesh = face(t, nil, nil)
	mi := gfx.DefaultMeshInstance()
	mi.Mesh[15] = 1
	mi.Color = mgl32.Vec4{.5, 1, 1, 1}
	box := x.s.at(mgl32.Vec3{0, 0, -100}, gfx.MeshInstanceComponentID, &mi)
	box[gfx.SceneImpostorComponentID] = &gfx.SceneImpostor{Distance: 50}
	camera := gfx.DefaultCamera()
	eye := x.s.at(mgl32.Vec3{}, gfx.CameraComponentID, &camera)[world.GlobalTransformComponentID].(*world.GlobalTransform)
	draw := func() []gfx.Instance {
		t.Helper()
		out := &gfx.FramePacket{}
		p := x.p
		x.changes++
		p.publishing++
		p.viewport(nil, r, x.s, out, x.w, x.changes)
		p.last = lastFrame{w: x.w, epoch: x.w.Epoch(), changes: x.changes, viewRect: p.viewRect, alpha: p.alpha, pending: p.pending}
		p.sweep(p.publishing)
		return out.Instances
	}
	if in := draw(); len(in) != 2 || in[0].Mesh != 7 || x.p.pending != 1 {
		t.Fatalf("before the bake: %+v, %d pending", in, x.p.pending)
	}
	if in := draw(); len(in) != 1 || in[0].Mesh != 101 || in[0].Material != 9 || in[0].Fade != 0 || in[0].Color != mi.Color || x.p.pending != 0 {
		t.Fatalf("far: %+v, %d pending", in, x.p.pending)
	}
	eye.Position[2] = -47.5 // 52.5 m away, half way through the fade
	in := draw()
	if len(in) != 3 || in[0].Mesh != 101 || in[1].Mesh != 7 || in[0].Fade != -in[1].Fade || in[1].Fade < .49 || in[1].Fade > .51 {
		t.Fatalf("fading: %+v", in)
	}
	eye.Position[2] = -60
	if in := draw(); len(in) != 2 || in[0].Mesh != 7 || in[0].Fade != 0 {
		t.Fatalf("near: %+v", in)
	}
	eye.Position[2] = 0
	mi.Mesh[15] = 1
	x.reg.rev = 2 // a reload makes a new picture
	draw()
	if in := draw(); len(in) != 1 || in[0].Mesh != 102 || r.freed != 1 {
		t.Fatalf("reloaded: %+v, %d freed", in, r.freed)
	}
	r.fail = true
	x.reg.rev = 3
	draw()
	draw()
	if in := draw(); len(in) != 2 || in[0].Mesh != 7 || x.p.pending != 0 {
		t.Fatalf("failed: %+v, %d pending", in, x.p.pending)
	}
	r.fail = false
	x.reg.rev = 4
	draw()
	draw()
	delete(box, gfx.SceneImpostorComponentID)
	for range 4 {
		draw()
	}
	if len(x.p.impostors) != 0 || r.freed != r.made {
		t.Fatalf("%d left, %d made, %d freed", len(x.p.impostors), r.made, r.freed)
	}
}

// A mesh that bends has no single picture.
func TestNoImpostorForMorphs(t *testing.T) {
	x := makeSnapshotScene(t, 0)
	r := &pictureRenderer{snapshotRenderer: snapshotRenderer{enabled: true}}
	mi := gfx.DefaultMeshInstance()
	mi.Mesh[15] = 1
	x.s.at(mgl32.Vec3{0, 0, -100}, gfx.MeshInstanceComponentID, &mi)[gfx.SceneImpostorComponentID] = &gfx.SceneImpostor{Distance: 5}
	camera := gfx.DefaultCamera()
	x.s.at(mgl32.Vec3{}, gfx.CameraComponentID, &camera)
	for range 3 {
		out := &gfx.FramePacket{}
		x.p.publishing++
		x.p.viewport(nil, r, x.s, out, x.w, 0)
		if len(out.Instances) != 2 || out.Instances[0].Mesh != 7 {
			t.Fatalf("%+v", out.Instances)
		}
	}
	if r.made != 0 {
		t.Error("made a picture")
	}
}
