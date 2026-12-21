package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"slices"
	"testing"
)

type patchRayDevice struct {
	*rayCacheTestDevice
	slots      []uint32
	placements []gfx.RayInstance
}

func (d *patchRayDevice) CreateRayGroupPatched(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance, previous gfx.BindGroupID, slots []uint32) (gfx.BindGroupID, error) {
	d.slots = slices.Clone(slots)
	d.placements = slices.Clone(instances)
	return d.CreateRayGroupCached(layout, geometry, instances, previous, nil)
}

func TestRayDeltaPlacementUpload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: true, GPUInstances: true})
	defer closeAll(t, r, dev)
	w := &patchRayDevice{rayCacheTestDevice: &rayCacheTestDevice{Device: dev}}
	r.dev = w
	rigid, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	m := cube()
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	skin, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{rigid}, 2048)
	p.Environment.RayTracing = true
	pal, joints := p.AddPalette(1)
	joints[0] = mgl32.Ident4()
	for _, i := range []int{3, 19} {
		p.Instances[i].Mesh = skin
		p.Instances[i].Palette = pal
	}
	settle(t, r, p)
	scene := NewScene(p)
	draw := func(slots ...uint32) {
		t.Helper()
		w.slots = nil
		if drew, err := r.RenderScene(scene); err != nil || !drew || !r.HardwareRayQueriesActive() {
			t.Fatal(drew, err)
		}
		if !slices.Equal(w.slots, slots) {
			t.Fatalf("got slots %v want %v", w.slots, slots)
		}
		for i, k := range slots {
			if w.placements[i] != r.rt.native.instances[k] {
				t.Fatal("wrong replacement", k)
			}
		}
	}
	draw()
	in := scene.Instance(7)
	in.Transform[14]++
	scene.SetInstance(7, in)
	draw(7)
	scene.SetJoint(0, mgl32.Translate3D(0, 1, 0))
	in = scene.Instance(19)
	in.Transform[12]++
	scene.SetInstance(19, in)
	draw(3, 19)
	p.Views[0].View[12]++
	scene.UpdateFrame(p)
	draw()
}

func TestRayPoseAdaptiveBudget(t *testing.T) {
	const mib = 1 << 20
	b := rayPoseBudget{limit: 256 * mib, free: 192 * mib}
	if !b.plan(30*mib, 140*mib, 2*mib, false) || b.planned != [2]uint64{30 * mib, 140 * mib} {
		t.Fatal(b)
	}
	b.resident = b.planned
	b.available(gfx.DeviceStats{HeapBudget: 512 * mib, HeapUsage: 511 * mib}, 0)
	if !b.plan(30*mib, 140*mib, 2*mib, false) || b.plan(31*mib, 140*mib, 2*mib, false) {
		t.Fatal(b)
	}
	b.available(gfx.DeviceStats{}, 32*mib)
	if !b.plan(31*mib, 140*mib, 2*mib, false) || b.plan(33*mib, 140*mib, 2*mib, false) {
		t.Fatal(b)
	}
	if b.plan(256, 257*mib, 1, true) || b.plan(256, 256, 17*mib, false) || !b.plan(256, 256, 17*mib, true) {
		t.Fatal("device and host limits", b)
	}
}
