package render

import (
	"os"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func giFloor(n int) *gfx.MeshData {
	m := &gfx.MeshData{}
	for z := 0; z <= n; z++ {
		for x := 0; x <= n; x++ {
			m.Vertices = append(m.Vertices, float32(x)/float32(n), 0, float32(z)/float32(n), 0, 1, 0)
		}
	}
	for z := range n {
		for x := range n {
			a := uint32(z*(n+1) + x)
			b := a + uint32(n+1)
			m.Indices = append(m.Indices, a, b, a+1, b, b+1, a+1)
		}
	}
	return m
}

func TestGIProxyGeometry(t *testing.T) {
	const n = 48
	m := giFloor(n)
	first := clusterGI(m)
	if first == m || len(first.Indices)*2 >= len(m.Indices) || len(first.Indices) == 0 {
		t.Fatal(len(m.Indices), len(first.Indices))
	}
	for range 5 {
		if !slices.Equal(first.Indices, clusterGI(m).Indices) {
			t.Fatal("non-deterministic proxy")
		}
	}
	for i := range n + 1 {
		for _, idx := range []int{i, n*(n+1) + i, i * (n + 1), i*(n+1) + n} {
			if !slices.Contains(first.Indices, uint32(idx)) {
				t.Fatal("opened seam", idx)
			}
		}
	}
	t.Log("triangles before/after", len(m.Indices)/3, len(first.Indices)/3)
	m.Submeshes = []gfx.IndexRange{{Count: 3}, {First: 3, Count: uint32(len(m.Indices) - 3)}}
	if clusterGI(m) != m {
		t.Fatal("merged materials")
	}
}

func TestGIProxyCache(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{RetainGISources: true})
	defer closeAll(t, r, d)
	m := giFloor(17)
	m.LODs = []gfx.MeshLOD{{Indices: []uint32{0, 306, 17, 306, 323, 17}, Error: 1}}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	m.LODs[0].Indices[0] = 3
	g := &r.autoGI
	p := packet([]gfx.MeshID{id}, 2)
	proxy := g.proxies.selectMeshes(r, p, &g.work)[id]
	if len(proxy.Indices) != 6 || proxy.Indices[0] != 0 || g.work.Simplified != 2 || g.work.TrianglesSaved != 2*(17*17*2-2) {
		t.Fatal("lost authored LOD", g.work)
	}
	p.Instances[0].Transform = mgl32.Translate3D(3, 0, 0)
	if g.proxies.selectMeshes(r, p, &g.work)[id] != proxy {
		t.Fatal("recomputed for rigid motion")
	}
	mat := defaultMaterialDesc()
	mat.Alpha = gfx.AlphaMask
	p.Instances[1].Material, err = r.CreateMaterial(&mat)
	if err != nil {
		t.Fatal(err)
	}
	if g.proxies.selectMeshes(r, p, &g.work)[id] != g.src.Meshes[id] || g.work.Simplified != 0 {
		t.Fatal("used simplified cutout")
	}
	if err := r.DestroyMesh(id); err != nil || g.proxies.cache[id] != nil || g.proxies.selected[id] != nil {
		t.Fatal("leaked proxy", err)
	}
}

func TestGILightingBurst(t *testing.T) {
	c := GIConfig{ProbeBudget: 4, BurstProbeBudget: 12}
	if _, err := c.normalized(); err != nil {
		t.Fatal(err)
	}
	var l giLighting
	p := packet(nil, 0)
	check := func(budget int) {
		t.Helper()
		if got := l.schedule(c, p, 32); got != budget {
			t.Fatalf("budget %d want %d", got, budget)
		}
	}
	for range 12 {
		check(4)
	}
	p.Sun.Direction = mgl32.Vec3{.4, -1, 0}
	check(12)
	check(12)
	check(12)
	check(4)
	p.Sun.Color[0] += .01
	check(4)
	p.Lights = []gfx.Light{{Intensity: 40, Color: mgl32.Vec3{1, 1, 1}}}
	check(12)
	c.BurstProbeBudget = 0
	check(4)
	c.BurstProbeBudget = 3
	if _, err := c.normalized(); err == nil {
		t.Fatal("accepted a lower burst budget")
	}
}

func TestVulkanGIProxyBurst(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	c := GIConfig{Enabled: true, Quality: "low", AutoProxies: true, Rays: 8, Bounces: 1, ProbeBudget: 2, BurstProbeBudget: 16}
	s := newStage(t, 48, 48, Config{DynamicGI: c, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	mesh := s.mesh(giFloor(36))
	s.p.Instances = []gfx.Instance{{Mesh: mesh, Transform: mgl32.Translate3D(0, -1, -2), Color: mgl32.Vec4{1, 1, 1, 1}}}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}}
	check := func(budget, expected int) {
		t.Helper()
		if err := s.r.Render(s.p); err != nil {
			t.Fatal(err)
		}
		work := s.r.GIWork()
		left, on := s.r.GIProgress()
		if !on || left != expected || work.ProbeBudget != budget || work.Simplified != 1 || work.TrianglesSaved == 0 || len(s.p.GIProxies) != 0 || s.p.Environment.Irradiance != nil {
			t.Fatalf("GI work %+v, remaining %d active %t", work, left, on)
		}
	}
	const visits = 32 * 7 * 4 * 7
	check(2, visits-2)
	s.p.Sun.Color = mgl32.Vec3{.15, .15, .15}
	check(16, visits-16)
	s.p.GIProxies = s.p.Instances
	if err := s.r.Render(s.p); err != nil {
		t.Fatal(err)
	}
	if st := s.r.GIWork(); st.Authored != 1 || st.Simplified != 0 {
		t.Fatal("ignored explicit model", st)
	}
}
