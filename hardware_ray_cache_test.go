package render

import (
	"errors"
	"slices"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Two instances of one static part and two distinct poses of another mesh.
func rayCacheFixture() (*rtScene, *gfx.FramePacket) {
	p := packet([]gfx.MeshID{1, 2, 2, 1}, 4)
	s := &rtScene{
		meshes: map[gfx.MeshID]*rtMesh{
			1: {parts: []rtPart{{}}, nTris: 1, tris: make([]byte, rayTriangleSize)},
			2: {parts: []rtPart{{corners: []uint32{0, 1, 2}}}, nTris: 1},
		},
		staticTris: rayTriangleSize,
		geometry:   []rtGeometry{{}, {triOff: 1}, {triOff: 2}, {}},
		instOrder:  []int32{0, 1, 2, 3},
		tlas:       bvhBuilder{order: []uint32{0, 1, 2, 3}},
		poses:      rtPoses{tris: make([]byte, 2*rayTriangleSize), cache: make(map[rtPoseKey]rtGeometry)},
	}
	for i := uint32(1); i <= 2; i++ {
		p.Instances[i].Palette = i
		s.poses.cache[rtPoseKey{mesh: 2, palette: i}] = s.geometry[i]
		putF32(s.poses.tris[(i-1)*rayTriangleSize:], float32(i))
	}
	return s, p
}

func TestNativeGeometryCache(t *testing.T) {
	s, p := rayCacheFixture()
	c := &s.native.raySceneCache
	c.placements(s, p)
	if stats := c.inputs(s, true); stats != (RayBuildStats{Built: 3}) ||
		len(c.instances) != 4 || c.instances[3].Geometry != 0 || c.instances[3].CustomData != 3 {
		t.Fatalf("initial geometry %+v, instances %+v", stats, c.instances)
	}
	c.commit()
	// Adjust only a packed normal. Positions are unchanged.
	s.poses.tris[12]++
	c.placements(s, p)
	if !c.unchanged(s) {
		t.Fatal("normal-only change invalidated geometry")
	}
	p.Instances[2].Transform[12] = -5
	s.tlas.order = []uint32{2, 0, 1, 3}
	c.placements(s, p)
	if c.unchanged(s) {
		t.Fatal("missed placement change")
	}
	if stats := c.inputs(s, true); stats != (RayBuildStats{Reused: 3}) ||
		!slices.Equal(c.reuse, []uint32{3, 1, 2}) || c.instances[0].Transform[3] != -5 {
		t.Fatalf("reordered scene %+v, reuse %v, instances %+v", stats, c.reuse, c.instances)
	}
	for _, g := range c.geometry {
		if len(g.Vertices) != 0 {
			t.Fatal("transform-only update supplied vertices")
		}
	}
	c.commit()
	// Reuse the same palette index with changed contents.
	putF32(s.poses.tris, 4)
	c.placements(s, p)
	if c.unchanged(s) {
		t.Fatal("missed a pose change")
	}
	if stats := c.inputs(s, true); stats != (RayBuildStats{Reused: 2, Refit: 1}) ||
		!slices.Equal(c.reuse, []uint32{1, 2, 3}) || len(c.geometry[0].Vertices) != 0 ||
		len(c.geometry[1].Vertices) != 0 || len(c.geometry[2].Vertices) != 3 || c.geometry[2].Vertices[0][0] != 4 {
		t.Fatalf("partial refit %+v, reuse %v, geometry %+v", stats, c.reuse, c.geometry)
	}
	c.commit()
	// Lose the first pose and repack the second into its old upload range.
	delete(s.poses.cache, rtPoseKey{mesh: 2, palette: 1})
	s.poses.cache[rtPoseKey{mesh: 2, palette: 2}] = rtGeometry{triOff: 1}
	s.geometry[2].triOff = 1
	s.poses.tris = s.poses.tris[rayTriangleSize:]
	s.tlas.order = []uint32{2, 0, 3}
	c.placements(s, p)
	if stats := c.inputs(s, true); stats != (RayBuildStats{Reused: 2}) || !slices.Equal(c.reuse, []uint32{1, 2}) {
		t.Fatalf("repacked poses %+v, reuse %v", stats, c.reuse)
	}
	c.commit()
	if len(c.slots) != 2 || len(c.next) != 0 {
		t.Fatal("retained unused slots")
	}
	// Devices with only the base extension must receive the full geometry.
	p.Instances[0].Transform[12]++
	c.placements(s, p)
	if stats := c.inputs(s, false); stats != (RayBuildStats{Built: 2}) ||
		len(c.geometry[0].Vertices) != 3 || c.geometry[0].Vertices[0][0] != 2 || len(c.geometry[1].Vertices) != 3 {
		t.Fatalf("uncached fallback %+v, geometry %+v", stats, c.geometry)
	}
}

type rayCacheTestDevice struct {
	gfx.Device
	fail bool
	lost bool
}

func (d *rayCacheTestDevice) CreateRayLayout() (gfx.BindGroupLayoutID, error) {
	return d.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{})
}

func (d *rayCacheTestDevice) CreateRayGroup(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance) (gfx.BindGroupID, error) {
	return 0, gfx.ErrUnsupported
}

func (d *rayCacheTestDevice) CreateRayGroupCached(layout gfx.BindGroupLayoutID, geometry []gfx.RayGeometry, instances []gfx.RayInstance, previous gfx.BindGroupID, reuse []uint32) (gfx.BindGroupID, error) {
	if d.lost {
		return 0, gfx.ErrDeviceLost
	}
	if d.fail {
		return 0, gfx.ErrUnsupported
	}
	return d.CreateBindGroup(&gfx.BindGroupDesc{Layout: layout})
}

func TestNativeGeometryCacheFailure(t *testing.T) {
	d := null.New(null.Config{})
	cache := &rayCacheTestDevice{Device: d}
	r, err := New(cache, Config{HardwareRayQueries: true, NoBackgroundPrewarm: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, d)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 2)
	p.Environment.RayTracing = true
	settle(t, r, p)
	settle(t, r, p)
	if stats := r.RayBuildStats(); stats != (RayBuildStats{SceneReused: true, Reused: 1}) {
		t.Fatal(stats)
	}
	cache.fail = true
	p.Instances[1].Transform[12]++
	settle(t, r, p)
	if r.HardwareRayQueriesActive() || !r.views[0].rtOn || r.RayBuildStats() != (RayBuildStats{}) ||
		r.rt.native.group != 0 || r.rt.native.slots != nil {
		t.Fatal("failed build did not release old geometry and fall back to compute")
	}
	cache.fail = false
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if stats := r.RayBuildStats(); stats != (RayBuildStats{Built: 1}) {
		t.Fatalf("recovery: %+v", stats)
	}
	// The failed queue may have advanced its semaphore chain. Never
	// submit compute traversal to it as a recovery attempt.
	cache.lost = true
	p.Instances[1].Transform[12]++
	frames := r.Stats().Frames
	if err := r.Render(p); !errors.Is(err, gfx.ErrDeviceLost) || r.Stats().Frames != frames {
		t.Fatalf("lost device must stop the frame: %v", err)
	}
}

// Measure only CPU preparation for a moving instance. The static mesh
// has 8192 triangles, and there are two unchanged poses of 1024 triangles
// each. No driver work or deformation is included.
func BenchmarkRayTransformInputs(b *testing.B) {
	for _, tc := range []struct {
		name        string
		incremental bool
		want        RayBuildStats
	}{
		{"full", false, RayBuildStats{Built: 3}},
		{"cached", true, RayBuildStats{Reused: 3}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s, p := rayCacheFixture()
			const rigid, posed = 8192, 1024
			s.meshes[1].nTris = rigid
			s.meshes[1].tris = make([]byte, rigid*rayTriangleSize)
			s.staticTris = rigid * rayTriangleSize
			s.meshes[2].nTris = posed
			s.meshes[2].parts[0].corners = make([]uint32, 3*posed)
			s.poses.tris = make([]byte, 2*posed*rayTriangleSize)
			for key := range s.poses.cache {
				g := rtGeometry{triOff: rigid + (key.palette-1)*posed}
				s.geometry[key.palette], s.poses.cache[key] = g, g
			}
			c := &s.native.raySceneCache
			for range 2 {
				c.placements(s, p)
				c.inputs(s, tc.incremental)
				c.commit()
			}
			b.ReportAllocs()
			for b.Loop() {
				p.Instances[0].Transform[12]++
				c.placements(s, p)
				if c.unchanged(s) || c.inputs(s, tc.incremental) != tc.want {
					b.Fatal("unexpected transform build")
				}
				c.commit()
			}
		})
	}
}
