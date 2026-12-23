package render

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// lodMesh is the test triangle with two LODs (the same triangle, as far
// as the null device cares) and, with meshlets, one meshlet a level.
func lodMesh(meshlets bool) *gfx.MeshData {
	m := cube()
	m.LODs = []gfx.MeshLOD{{Indices: []uint32{0, 1, 2}, Error: 0.05}, {Indices: []uint32{0, 1, 2}, Error: 1}}
	if meshlets {
		ml := []gfx.Meshlet{{IndexCount: 3, Radius: 1, ConeCutoff: 1}}
		m.Meshlets = ml
		for i := range m.LODs {
			m.LODs[i].Meshlets = ml
		}
	}
	return m
}

func TestLODSelection(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(lodMesh(false))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	// View 0 looks down -Z from the origin, 32 pixels tall with a 1 rad
	// field of view: a unit at distance 1 is about 29 pixels. LOD 1 (0.05)
	// is under a pixel past about 1.5, LOD 2 (1) past about 30.
	p := packet([]gfx.MeshID{id}, 0)
	for _, z := range []float32{-1, -20, -100} {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Transform: mgl32.Translate3D(0, 0, z), Color: mgl32.Vec4{1, 1, 1, 1}})
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	got := map[uint8]uint32{}
	for _, b := range r.batches {
		got[b.lod] += b.count
	}
	if len(r.batches) != 3 || got[0] != 1 || got[1] != 1 || got[2] != 1 {
		t.Fatalf("batches %+v, want one instance at each of LODs 0, 1 and 2", r.batches)
	}
	// Each level draws its own range of the index buffer.
	firsts := map[uint32]bool{}
	for _, c := range dev.LastSubmit().Cmds {
		if c.Op == gfx.OpDrawIndexed {
			firsts[c.First] = true
		}
	}
	if !firsts[0] || !firsts[3] || !firsts[6] {
		t.Errorf("indexed draws start at %v, want 0, 3 and 6", firsts)
	}
}

// TestLODSelectionAcrossViews: with several views, an instance gets the
// finest level any of them needs (§15.12): a second camera next to a mesh
// that the first sees from far away draws it at full detail.
func TestLODSelectionAcrossViews(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(lodMesh(false))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 0)
	p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Transform: mgl32.Translate3D(0, 0, -100), Color: mgl32.Vec4{1, 1, 1, 1}})
	lodOf := func() uint8 {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if len(r.batches) != 1 {
			t.Fatalf("%d batches, want 1", len(r.batches))
		}
		return r.batches[0].lod
	}
	if l := lodOf(); l != 2 {
		t.Fatalf("seen from 100 m away the mesh draws at LOD %d, want 2", l)
	}
	near := p.Views[0]
	near.View = mgl32.Translate3D(0, 0, 99) // the eye at z = -99, a metre away
	p.Views = append(p.Views, near)
	if l := lodOf(); l != 0 {
		t.Fatalf("with a second view a metre away the mesh draws at LOD %d, want 0", l)
	}
	// A collapsed view does not count.
	p.Views[1].Width = 0
	if l := lodOf(); l != 2 {
		t.Fatalf("with the near view collapsed the mesh draws at LOD %d, want 2", l)
	}
}

func TestLODValidation(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	bad := []func(*gfx.MeshData){
		func(m *gfx.MeshData) { m.LODs[0].Indices = []uint32{0, 1, 9} },
		func(m *gfx.MeshData) { m.LODs[0].Indices = []uint32{0, 1} },
		func(m *gfx.MeshData) { m.Meshlets = []gfx.Meshlet{{FirstIndex: 3, IndexCount: 3}} },
		func(m *gfx.MeshData) { m.Submeshes = []gfx.IndexRange{{Count: 3}, {Count: 3}} },
		func(m *gfx.MeshData) { m.LODs = make([]gfx.MeshLOD, gfx.MaxMeshLODs+1) },
	}
	for i, f := range bad {
		m := lodMesh(false)
		f(m)
		if _, err := r.CreateMesh(m); err == nil {
			t.Errorf("case %d: a bad mesh was accepted", i)
		}
	}
}

func TestClusterCulling(t *testing.T) {
	multi := gfx.FeatureIndirectFirstInstance | gfx.FeatureMultiDrawIndirect
	for _, f := range []gfx.Features{0, gfx.FeatureIndirectFirstInstance, multi} {
		for _, occ := range []bool{false, true} {
			name := map[bool]string{false: "frustum", true: "occlusion"}[occ] + map[gfx.Features]string{0: "", gfx.FeatureIndirectFirstInstance: "/first-instance", multi: "/multi-draw"}[f]
			t.Run(name, func(t *testing.T) { testClusterCulling(t, occ, f) })
		}
	}
}

func testClusterCulling(t *testing.T, occ bool, f gfx.Features) {
	r, dev := newRenderer(t, null.Config{Features: f}, Config{NoOcclusionCulling: !occ})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(lodMesh(true))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id, plain}, 6) // three of each
	p.Sun.Shadows = true
	p.Views[0].View = mgl32.Translate3D(-2.5, 0, -8) // every instance in view
	for frame := range 2 {
		before := r.Stats().Instances
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if !r.cull.active || r.cull.nJobs != 3 {
			t.Fatalf("cull active %v with %d jobs, want 3", r.cull.active, r.cull.nJobs)
		}
		var dispatches, indirect, direct, records int
		var instances uint64
		for _, c := range dev.LastSubmit().Cmds {
			switch c.Op {
			case gfx.OpDraw:
				instances += uint64(c.Instances)
			case gfx.OpDispatch:
				dispatches++
			case gfx.OpDrawIndexedIndirect:
				indirect++
				records += int(max(c.Count, 1))
			case gfx.OpDrawIndexed:
				direct++
				instances += uint64(c.Instances)
			}
		}
		// Each meshlet job draws one instance, including the late prepass.
		// The GPU only changes the index count.
		if got, want := r.Stats().Instances-before, instances+uint64(records); got != want {
			t.Errorf("frame %d counted %d instances, want %d direct and %d indirect", frame, got, instances, records)
		}
		// With multi-draw a pass draws a batch's instances in one command;
		// count its records.
		if !f.Has(gfx.FeatureMultiDrawIndirect) && records != indirect {
			t.Errorf("%d records in %d commands without multi-draw", records, indirect)
		}
		indirect = records
		// With first instances, each record points at its instance's place
		// in the instance buffer.
		for _, b := range r.batches {
			if b.job < 0 {
				continue
			}
			for k := range b.count {
				want := uint32(0)
				if f.Has(gfx.FeatureIndirectFirstInstance) {
					want = b.first + k
				}
				j := uint32(b.job) + k
				if got := binary.LittleEndian.Uint32(r.cull.argData[j*20+16:]); got != want {
					t.Errorf("job %d's first instance is %d, want %d", j, got, want)
				}
			}
		}
		// Reset and cull; the prepass and the opaque pass draw each culled
		// instance indirectly; the plain mesh (and every shadow map)
		// directly. Occlusion adds a dispatch a pyramid level, the late
		// setup and cull, and the late prepass's draws.
		wantD, wantI := 2, 6
		if occ {
			wantD, wantI = 2+len(r.views[0].occ.levels)+2, 9
		}
		if dispatches != wantD || indirect != wantI {
			t.Errorf("frame %d: %d dispatches and %d indirect draws, want %d and %d", frame, dispatches, indirect, wantD, wantI)
		}
		if frame == 1 {
			if direct != 2 || r.ShadowCacheStats().Reused != r.cascades() {
				t.Errorf("unchanged scene: %d direct draws and %+v, want the plain mesh in depth and color only", direct, r.ShadowCacheStats())
			}
		} else if direct < 3 {
			t.Errorf("%d direct draws, want the plain mesh's and the shadow casters'", direct)
		}
		// The second frame has last frame's visibility.
		if o := r.views[0].occ; occ && (o.valid != true || o.sig != r.cull.sig) {
			t.Errorf("frame %d: visibility valid %v", frame, o.valid)
		}
	}
	// A second frame with no culled meshes turns the pass off.
	r.DestroyMesh(id)
	p = packet([]gfx.MeshID{plain}, 2)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.cull.active {
		t.Error("cull pass still active without meshlets")
	}
}

func TestHzbLevels(t *testing.T) {
	for _, c := range []struct {
		w, h uint32
		want int
	}{{1, 1, 1}, {2, 2, 1}, {3, 1, 2}, {1920, 1080, 11}, {256, 144, 8}} {
		l := hzbLevels(c.w, c.h)
		if len(l) != c.want {
			t.Errorf("%dx%d: %d levels, want %d", c.w, c.h, len(l), c.want)
		}
		// Each level is half the last, rounded up, packed one after another,
		// down to 1x1: a texel of level k covers 2^(k+1) pixels a side.
		pw, ph, first := c.w, c.h, uint32(0)
		for k, v := range l {
			if v != [3]uint32{first, (pw + 1) / 2, (ph + 1) / 2} {
				t.Errorf("%dx%d level %d: %v", c.w, c.h, k, v)
			}
			pw, ph, first = v[1], v[2], first+v[1]*v[2]
		}
		if last := l[len(l)-1]; last[1] != 1 || last[2] != 1 {
			t.Errorf("%dx%d: last level %v", c.w, c.h, last)
		}
	}
}

// A batch whose culled indices would not fit the device's largest storage
// binding is drawn in full instead of failing the frame.
func TestClusterCullingOverflow(t *testing.T) {
	lim := gfx.BaselineLimits()
	lim.MaxStorageBufferBindingSize = 16 // four indices: fewer than any level of three instances
	r, dev := newRenderer(t, null.Config{Limits: lim}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(lodMesh(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(packet([]gfx.MeshID{id}, 3)); err != nil {
		t.Fatal(err)
	}
	// The instances are at different levels, so in batches of their own:
	// the ones over the limit draw in full, any that fit are culled.
	if r.cull.nJobs >= 3 || !r.cull.overflow {
		t.Errorf("%d jobs, overflow %v; want the batches over the limit drawn in full", r.cull.nJobs, r.cull.overflow)
	}
	var direct int
	for _, c := range dev.LastSubmit().Cmds {
		if c.Op == gfx.OpDrawIndexed {
			direct++
		}
	}
	if direct == 0 {
		t.Error("nothing drawn")
	}
}

func TestCasterPlanes(t *testing.T) {
	// A sun map of the sphere of radius 10 at the origin, the light from
	// above: its eye is above the sphere, its far plane under it.
	p := casterPlanes(sunMatrix(mgl32.Vec3{}, mgl32.Vec3{0, -1, 0}, 10, 1024))
	const far = -10 // the eye is radius + backoff above, the far plane 2*radius + backoff below it
	for _, c := range []struct {
		at   mgl32.Vec3
		want bool
	}{
		{mgl32.Vec3{0, 0, 0}, true},
		{mgl32.Vec3{9, 0, -9}, true},
		{mgl32.Vec3{30, 0, 0}, false},       // beside the map
		{mgl32.Vec3{0, 0, -12}, false},      // beside it, the other way
		{mgl32.Vec3{0, 500, 0}, true},       // between the light and the map: may cast
		{mgl32.Vec3{0, far - 5, 0}, false},  // under the far plane
		{mgl32.Vec3{0, far - 0.5, 0}, true}, // straddling it
	} {
		if got := p.inside(c.at.Vec4(1)); got != c.want {
			t.Errorf("sphere at %v: inside %v, want %v", c.at, got, c.want)
		}
	}
}

// Shadow maps leave out casters outside them.
func TestCasterCulling(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 0)
	p.Sun.Shadows = true
	near := gfx.Instance{Mesh: id, Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}
	farAway := near
	farAway.Transform = mgl32.Translate3D(5000, 0, 5000)
	p.Instances = []gfx.Instance{near, farAway}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	s := r.Stats()
	cascades := uint64(r.cfg.Cascades)
	if s.CulledCasters < cascades || s.CulledCasters >= 2*cascades {
		t.Errorf("%d casters culled in %d cascades, want the far one's in each and never the near one", s.CulledCasters, cascades)
	}
}

// A short gap costs one clipped triangle. With 257 triangles the renderer
// splits the run instead. Neither case should submit the two end gaps.
func TestShadowRunGaps(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	// Force the optional compact buffer to be unavailable. This path must
	// still submit every run when a large gap splits the batch.
	r.dev = rejectCasterBuffer{dev}
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 0)
	p.Sun.Shadows = true
	near := gfx.Instance{Mesh: id, Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}
	far := near
	far.Transform = mgl32.Translate3D(5000, 0, 5000)
	// Populate the environment before comparing draw counts.
	p.Instances = []gfx.Instance{near}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	var first uint64
	for _, n := range []int{1, 128, 129, 256, 257} {
		p.Instances = []gfx.Instance{far, near}
		for range n {
			p.Instances = append(p.Instances, far)
		}
		p.Instances = append(p.Instances, near, far)
		before := r.Stats()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		after := r.Stats()
		count := after.CulledCasters - before.CulledCasters
		draws := after.Draws - before.Draws
		want := uint64(2)
		if n == 1 {
			first = draws
		} else if n <= 256 {
			if draws != first {
				t.Errorf("%d triangles split a short run: %d draws, want %d", n, draws, first)
			}
		} else {
			want += uint64(n)
			if draws != first+uint64(r.cfg.Cascades) {
				t.Errorf("draws %d after split, before %d", draws, first)
			}
		}
		if count != want*uint64(r.cfg.Cascades) {
			t.Errorf("gap %d: culled %d", n, count)
		}
	}
}

func TestCasterPlaneScale(t *testing.T) {
	rng := rand.New(rand.NewPCG(17, 23))
	for _, m := range []mgl32.Mat4{
		sunMatrix(mgl32.Vec3{3, 4, -9}, mgl32.Vec3{-1, -2, -3}.Normalize(), 17, 1024),
		gfx.PerspectiveReverseZ(1.1, 1, .05).Mul4(mgl32.LookAtV(mgl32.Vec3{2, 1, -4}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})),
		mgl32.Ident4(), {},
	} {
		a, b, c, d := m.Row(0), m.Row(1), m.Row(2), m.Row(3)
		raw := [5]mgl32.Vec4{d.Add(a), d.Sub(a), d.Add(b), d.Sub(b), c}
		planes := casterPlanes(m)
		for i := range 10000 {
			s := mgl32.Vec4{rng.Float32()*40 - 20, rng.Float32()*40 - 20, rng.Float32()*40 - 20, rng.Float32() * 5}
			if i < 3 {
				s = mgl32.Vec4{2, 0, 0, 1 + float32(i-1)*1e-7}
			}
			want := true
			for _, p := range raw {
				if p.Vec3().Dot(s.Vec3())+p[3] < -s[3]*p.Vec3().Len() {
					want = false
					break
				}
			}
			if planes.inside(s) != want {
				t.Fatalf("sphere %v expected %v for %v", s, want, m)
			}
		}
	}
}

func TestShadowReach(t *testing.T) {
	light := mgl32.Vec4{2, -3, 1, 4}
	for _, tc := range []struct {
		x    float32
		want bool
	}{{6.999999, true}, {7, true}, {7.000001, false}} {
		if got := reaches(mgl32.Vec4{tc.x, -3, 1, 1}, light); got != tc.want {
			t.Errorf("caster at x=%g: reaches=%t, want %t", tc.x, got, tc.want)
		}
	}
	for _, r := range []float32{0, -1} {
		if !reaches(mgl32.Vec4{5000, 0, 0, 1}, mgl32.Vec4{0, 0, 0, r}) {
			t.Errorf("nonpositive light range %g rejected caster", r)
		}
	}
	rng := rand.New(rand.NewPCG(29, 37))
	sphere := func() mgl32.Vec4 {
		return mgl32.Vec4{rng.Float32()*40 - 20, rng.Float32()*40 - 20, rng.Float32()*40 - 20, rng.Float32() * 20}
	}
	for range 10000 {
		s, l := sphere(), sphere()
		d, r := s.Vec3().Sub(l.Vec3()), s[3]+l[3]
		want := l[3] <= 0 || d.Dot(d) <= r*r
		if reaches(s, l) != want {
			t.Fatalf("caster %v, light %v: want reaches=%t", s, l, want)
		}
	}
}
