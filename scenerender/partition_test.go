package scenerender

import (
	"image"
	"log/slog"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/null"
)

func TestPartitionDemandAndEviction(t *testing.T) {
	m := gridAsset(2)
	_, _, s := morphScene(t, m)
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{mesh: m, rev: 1}, mat: assets.DefaultMaterial()}
	cam := gfx.DefaultCamera()
	eye := s.at(mgl32.Vec3{}, gfx.CameraComponentID, &cam)[world.GlobalTransformComponentID].(*world.GlobalTransform)
	add := func(x float32, mesh, mat byte) {
		mi := gfx.DefaultMeshInstance()
		mi.Mesh[15], mi.Material[15] = mesh, mat
		s.at(mgl32.Vec3{x, 0, 0}, gfx.MeshInstanceComponentID, &mi)
	}
	// First cell in storage cannot fit as a whole. Its partial charge
	// must not allow the next cell to exceed the budget.
	add(-1, 2, 0)
	add(-2, 3, 0)
	add(0, 1, 5)
	add(1, 1, 5)
	add(16, 2, 0)
	add(200, 6, 0)
	add(210, 7, 0)
	c := Partition{Size: 16, Radius: 1, Budget: render.CellBytes{CPU: 3, GPU: 5}, Always: func(id uuid.UUID) bool { return id[15] == 7 },
		Estimate: func(_ assets.GUID, k assets.Kind) render.CellBytes {
			if k == assets.KindMesh {
				return render.CellBytes{CPU: 1, GPU: 2}
			}
			return render.CellBytes{CPU: 1, GPU: 1}
		}}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	p := New(Config{Partition: c})
	d := null.New(null.Config{})
	defer d.Close()
	r, err := render.New(d, render.Config{ShadowSize: 64, ProbeSize: 16, DisableRayTracing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer p.Shutdown(nil)
	p.reg, p.log, p.r, p.viewRect = reg, slog.New(slog.DiscardHandler), r, image.Rect(0, 0, 640, 360)
	out := &gfx.FramePacket{}
	draw := func() {
		p.publishing++
		out.Reset()
		p.draw(nil, r, s, out)
		p.sweep(p.publishing)
	}
	draw()
	st := p.PartitionStats()
	if st.Admitted != 3 || st.Cells != 2 || st.Outside != 1 || st.Always != 1 || st.DeniedCells != 1 || st.Denied != 2 || st.Reserved != c.Budget || len(out.Instances) != 4 {
		t.Fatal("demand", st, len(out.Instances))
	}
	if len(reg.held) != 4 || reg.held[3] || reg.held[6] || !reg.held[2] || !reg.held[7] {
		t.Fatal("pre-cull requested hidden assets", reg.held)
	}
	eye.Position[0] = 200
	draw()
	if !reg.held[1] || !reg.held[6] {
		t.Fatal("lost grace or new cell", reg.held)
	}
	draw()
	if len(reg.held) != 2 || !reg.held[6] || !reg.held[7] {
		t.Fatal("old asset still held", reg.held)
	}
	// Without estimates the visibility window retains source order and
	// avoids allocating a list for every draw.
	p.cfg.Partition = Partition{Size: 16, Radius: 1}
	eye.Position[0] = 0
	draw()
	if stats := p.PartitionStats(); stats.Admitted != 5 || stats.Cells != 3 || len(out.Instances) != 5 || out.Instances[0].Entity[15] != 1 {
		t.Fatal(stats, out.Instances)
	}
	// No supplied view means callers can choose any angle after extraction.
	p.viewRect = image.Rectangle{}
	draw()
	if len(out.Instances) != 7 {
		t.Fatal("camera-less extraction lost meshes", len(out.Instances))
	}
}

func TestAggregateGeometryUploadBudget(t *testing.T) {
	d := null.New(null.Config{})
	defer d.Close()
	r, err := render.New(d, render.Config{ShadowSize: 64, ProbeSize: 16, DisableRayTracing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.SetGraphicsFeatures(false, true, false); err != nil {
		t.Fatal(err)
	}
	m := gridAsset(80)
	_, _, s := morphScene(t, m)
	reg := &roomAssets{t: t, held: map[assets.Handle]bool{}, meshes: meshes{mesh: m, rev: 1}}
	for i := range 4 {
		mi := gfx.DefaultMeshInstance()
		mi.Mesh[15] = byte(i + 1)
		s.at(mgl32.Vec3{}, gfx.MeshInstanceComponentID, &mi)
	}
	const budget = 65536
	p := New(Config{GeometryUploadBytes: budget})
	p.reg, p.r, p.log = reg, r, slog.New(slog.DiscardHandler)
	defer p.Shutdown(nil)
	out := &gfx.FramePacket{}
	perMesh := [4]int{}
	for i := range 160 {
		out.Reset()
		p.publishing++
		p.draw(nil, r, s, out)
		st := p.GeometryStats()
		if st.UploadedBytes > budget || st.Resident < 4 || len(out.Instances) < 4 {
			t.Fatal(i, st, len(out.Instances))
		}
		if i < 4 && st.UploadedBytes != budget {
			t.Fatal("detail transfer starved", i, st)
		}
		// Rotating writes must never shuffle entity order in the packet.
		last := byte(0)
		for _, in := range out.Instances {
			if in.Entity[15] < last {
				t.Fatal("unstable publication", i)
			}
			last = in.Entity[15]
		}
		if i == 7 {
			for _, in := range out.Instances {
				perMesh[in.Entity[15]]++
			}
			for _, n := range perMesh {
				if n < 2 {
					t.Fatal("starved mesh", perMesh)
				}
			}
		}
		if p.pending == 0 {
			if i < 8 || st.Pending != 0 || st.Denied != 0 {
				t.Fatal("unexpected settlement", i, st)
			}
			return
		}
	}
	t.Fatal("never settled", p.GeometryStats())
}
