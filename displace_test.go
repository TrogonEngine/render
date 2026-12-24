package render

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// boxMesh is a cube of side 1 whose faces share no vertex and have texture
// coordinates that do not meet at the edges.
func boxMesh() *gfx.MeshData {
	m := &gfx.MeshData{Label: "box", Format: gfx.MeshPosNormalUVTangent}
	for i, f := range [][3]mgl32.Vec3{{{0, 0, 1}, {1, 0, 0}, {0, 1, 0}}, {{0, 0, -1}, {-1, 0, 0}, {0, 1, 0}}, {{1, 0, 0}, {0, 0, -1}, {0, 1, 0}},
		{{-1, 0, 0}, {0, 0, 1}, {0, 1, 0}}, {{0, 1, 0}, {1, 0, 0}, {0, 0, -1}}, {{0, -1, 0}, {1, 0, 0}, {0, 0, 1}}} {
		first := uint32(4 * i)
		for _, c := range [4][2]float32{{-.5, -.5}, {.5, -.5}, {.5, .5}, {-.5, .5}} {
			p := f[0].Mul(.5).Add(f[1].Mul(c[0])).Add(f[2].Mul(c[1]))
			m.Vertices = append(m.Vertices, p[0], p[1], p[2], f[0][0], f[0][1], f[0][2], c[0]+.31*float32(i), .5-c[1], f[1][0], f[1][1], f[1][2], 1)
		}
		m.Indices = append(m.Indices, first, first+1, first+2, first, first+2, first+3)
	}
	return m
}

func displacedBox(texels float32) *displacedMesh {
	d := boxMesh()
	return newDisplacedMesh(wordsOf(floatBytes(d.Vertices)), 12, 6, d.Indices, texels, 0)
}

func TestDisplacedMeshIsClosed(t *testing.T) {
	for _, texels := range []float32{64, 300, 1024, 1 << 20} {
		m := displacedBox(texels)
		shared := make([]int, len(m.edges))
		var area float32
		for _, f := range m.faces {
			for _, e := range f.edge {
				shared[e]++
			}
			a, b, c := m.vec(f.corner[0], 0), m.vec(f.corner[1], 0), m.vec(f.corner[2], 0)
			area += b.Sub(a).Cross(c.Sub(a)).Dot(m.vec(f.corner[0], 3)) / 2
		}
		longest := float32(0)
		for i, e := range m.edges {
			if shared[i] != 2 {
				t.Fatalf("%v texels: an edge of a closed box has %d faces", texels, shared[i])
			}
			longest = max(longest, e.span*texels)
		}
		if math.Abs(float64(area-6)) > 1e-3 {
			t.Errorf("%v texels: the cut faces cover %v, want 6", texels, area)
		}
		if n := len(m.faces); n > 4*displacedFaces || texels <= 1024 && longest > displacedTexels {
			t.Errorf("%v texels: %d faces, the longest edge has %v texels", texels, n, longest)
		}
	}
}

func TestDisplacedLevels(t *testing.T) {
	m := displacedBox(1024)
	view := func(dist float32) []displacedView {
		v := gfx.View{View: mgl32.LookAtV(mgl32.Vec3{0, 0, dist}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0}), Proj: gfx.PerspectiveReverseZ(1, 1, .1)}
		id := mgl32.Ident4()
		return []displacedView{newDisplacedView(&v, 1080, &id)}
	}
	levels := make([]uint8, len(m.edges))
	last := uint64(math.MaxUint64)
	for _, dist := range []float32{1.5, 4, 12, 40} {
		visible, _ := m.levels(view(dist), mgl32.Vec3{1, 1, 1}, .1, 1024, 6, false, nil, levels, nil)
		_, n := m.size(levels)
		if !visible || n >= last {
			t.Errorf("from %v m: visible %v, %d triangles after %d", dist, visible, n, last)
		}
		last = n
	}
	if visible, _ := m.levels(view(4000), mgl32.Vec3{1, 1, 1}, .1, 1024, 6, false, nil, levels, nil); visible {
		t.Error("a relief of a fraction of a pixel is still drawn")
	}
	// Small steps of the camera leave the cut alone.
	m.levels(view(4), mgl32.Vec3{1, 1, 1}, .1, 1024, 6, false, nil, levels, nil)
	next := make([]uint8, len(levels))
	if _, changed := m.levels(view(4.02), mgl32.Vec3{1, 1, 1}, .1, 1024, 6, true, levels, next, nil); changed {
		t.Error("two centimetres change the cut")
	}
	if _, changed := m.levels(view(9), mgl32.Vec3{1, 1, 1}, .1, 1024, 6, true, levels, next, nil); !changed {
		t.Error("five metres leave the cut as it was")
	}
	// A mesh made small and drawn large is cut like a large one.
	var small [2]uint64
	for i, axes := range []mgl32.Vec3{{1, 1, 1}, {2, 2, 2}} {
		m.levels(view(8*axes[0]/2), axes, .1, 1024, 6, false, nil, next, nil)
		_, small[i] = m.size(next)
	}
	if small[0] != small[1] {
		t.Errorf("the same picture at two scales takes %v triangles", small)
	}
	// A second camera close by adds triangles, it takes none away.
	both := append(view(12), view(1.5)...)
	m.levels(both, mgl32.Vec3{1, 1, 1}, .1, 1024, 6, false, nil, next, nil)
	m.levels(view(1.5), mgl32.Vec3{1, 1, 1}, .1, 1024, 6, false, nil, levels, nil)
	for i := range next {
		if next[i] < levels[i] {
			t.Fatal("two cameras get a coarser edge than one")
		}
	}
}

// heightMap makes the metallic/roughness texture of a relief.
func heightMap(t *testing.T, r *Renderer, n int, h func(x, y int) byte) gfx.TextureID {
	t.Helper()
	pix := make([]byte, 4*n*n)
	for y := range n {
		for x := range n {
			copy(pix[4*(y*n+x):], []byte{h(x, y), 255, 0, 255})
		}
	}
	id, err := r.UploadTexture(&gfx.TextureData{Label: "height", Width: uint32(n), Height: uint32(n), Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pix}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func reliefMaterial(t *testing.T, r *Renderer, height gfx.TextureID, g gfx.SurfaceGraph) gfx.MaterialID {
	t.Helper()
	id, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "relief", Surface: &g, Textures: gfx.MaterialTextures{MetallicRoughness: height},
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.5, .5, .5, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func needsCompute(t *testing.T, r *Renderer) {
	t.Helper()
	if !r.dev.Caps().Backend.DesktopCompute() {
		t.Skip("displacement needs a desktop GPU")
	}
}

// No gap opens at the hard edges, the texture seams or between two levels:
// every edge of the finished geometry has a triangle on both sides, with the
// same bits at both ends.
func TestDisplacementHasNoCracks(t *testing.T) {
	s := pictured(t)
	needsCompute(t, s.r)
	box, err := s.r.CreateMesh(boxMesh())
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	height := heightMap(t, s.r, 128, func(x, y int) byte { return byte(rng.Uint32()) })
	in := s.add(0, 0, 0, 1, 1)
	in.Mesh, in.Material = box, reliefMaterial(t, s.r, height, gfx.SurfaceGraph{Displacement: .2, Midlevel: .5, UVScale: 1.7})
	in.Transform = mgl32.HomogRotate3D(.7, mgl32.Vec3{1, 2, 3}.Normalize())
	s.p.Views[0].Height, s.p.Views[0].Width = 200, 200
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{.3, .75, .3}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	relieved(t, s)
	st := s.r.Stats().Displacement
	if st.Instances != 1 || st.Triangles < 5000 {
		t.Fatalf("stats %+v", st)
	}
	var d *displacedDraw
	for _, d = range s.r.displaced.live {
	}
	seen := map[uint8]bool{}
	for _, l := range d.levels {
		seen[l] = true
	}
	if len(seen) < 3 {
		t.Fatalf("the view gives only the levels %v; the test needs steps between them", seen)
	}
	m, _ := s.r.meshes.Get(meshHandle(d.mesh))
	points, triangles := d.base.mesh.size(d.levels)
	vertices, indices := make([]byte, points*48), make([]byte, triangles*12)
	dev := s.r.dev.(gfx.BufferReader)
	if err := dev.ReadBuffer(m.vbuf, 0, vertices); err != nil {
		t.Fatal(err)
	}
	if err := dev.ReadBuffer(m.ibuf, 0, indices); err != nil {
		t.Fatal(err)
	}
	v, idx := wordsOf(vertices), wordsOf(indices)
	at := func(i uint32) [3]uint32 { return [3]uint32(v[12*i:]) }
	open := map[[2][3]uint32]int{}
	drawn := 0
	for i := 0; i < len(idx); i += 3 {
		a, b, c := at(idx[i]), at(idx[i+1]), at(idx[i+2])
		if a == b || b == c || a == c {
			continue
		}
		drawn++
		for _, e := range [][2][3]uint32{{a, b}, {b, c}, {c, a}} {
			open[e]++
			open[[2][3]uint32{e[1], e[0]}]--
		}
	}
	gaps := 0
	for _, n := range open {
		if n != 0 {
			gaps++
		}
	}
	if gaps != 0 || drawn < 5000 {
		t.Errorf("%d of the edges of %d triangles are open", gaps, drawn)
	}
	// The relief stays within the bounds that culling uses.
	for i := range uint32(points) {
		p := mgl32.Vec3{math.Float32frombits(v[12*i]), math.Float32frombits(v[12*i+1]), math.Float32frombits(v[12*i+2])}
		for k := range 3 {
			if !(math.Abs(float64(p[k]-m.center[k])) <= float64(m.half[k])+1e-5) {
				t.Fatalf("vertex %v lies outside the bounds %v ± %v", p, m.center, m.half)
			}
		}
	}
}

// relieved draws until the displaced meshes are prepared.
func relieved(t *testing.T, s *lightStage) func(x, y int) [3]byte {
	t.Helper()
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		softwareView(t, s.r, s.p)
		if s.r.Stats().Displacement.Waiting == 0 {
			return softwareView(t, s.r, s.p)
		}
		if time.Since(start) > time.Minute {
			t.Fatal("the displaced meshes are not prepared")
		}
	}
}

// The relief moves the outline, casts its shadow and is lit by its slope.
func TestDisplacementMovesTheOutline(t *testing.T) {
	s := pictured(t)
	needsCompute(t, s.r)
	// A block stands on the right half of the plate.
	height := heightMap(t, s.r, 64, func(x, y int) byte {
		if x >= 32 {
			return 255
		}
		return 0
	})
	in := s.add(0, 0, 0, 1, 1)
	in.Transform = mgl32.Scale3D(4, 4, 4)
	in.Material = reliefMaterial(t, s.r, height, gfx.SurfaceGraph{Displacement: .25})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-1, -1, 0}, Color: mgl32.Vec3{2, 2, 2}, Shadows: true}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{0, 0, .4}, Horizon: mgl32.Vec3{0, 0, .4}, Ground: mgl32.Vec3{0, 0, .4}}
	v := &s.p.Views[0]
	v.View = mgl32.LookAtV(mgl32.Vec3{-6, .1, 0}, mgl32.Vec3{0, .1, 0}, mgl32.Vec3{0, 1, 0})
	v.Proj = gfx.PerspectiveReverseZ(.7, 1, .1)
	at := relieved(t, s)
	// The block is a metre high and six metres away: up to row 19.
	if above, side := at(32, 14), at(32, 25); above[2] < 150 || side[2] > above[2]-40 {
		t.Errorf("the sky is %v and the block's side %v", above, side)
	}
	if st := s.r.Stats().Displacement; st.Instances != 1 || st.Updates != 0 || st.Waiting != 0 {
		t.Errorf("a still picture: %+v", st)
	}
	// From above: the block's shadow lies on the left half beside it.
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 8, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	at = relieved(t, s)
	if far, near := at(18, 32), at(27, 32); int(far[0]) < int(near[0])+40 {
		t.Errorf("the plate is %v far from the block and %v in its shadow", far, near)
	}
	// A level height map takes the block away, and its shadow.
	flat := heightMap(t, s.r, 64, func(x, y int) byte { return 0 })
	s.p.Instances[0].Material = reliefMaterial(t, s.r, flat, gfx.SurfaceGraph{Displacement: .25})
	at = relieved(t, s)
	if far, near := at(18, 32), at(27, 32); int(far[0]) > int(near[0])+4 {
		t.Errorf("without the block the plate is %v and %v", far, near)
	}
}

// A slope without a normal map is lit as a slope.
func TestDisplacementNormals(t *testing.T) {
	s := pictured(t)
	needsCompute(t, s.r)
	ramp := heightMap(t, s.r, 64, func(x, y int) byte { return byte(x * 4) })
	in := s.add(0, 0, 0, 1, 1)
	in.Transform = mgl32.Scale3D(4, 4, 4)
	in.Material = reliefMaterial(t, s.r, ramp, gfx.SurfaceGraph{Displacement: 1})
	s.p.Environment.Intensity = 0
	light := func(x float32) byte {
		s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{x, -1, 0}, Color: mgl32.Vec3{1, 1, 1}}
		return relieved(t, s)(32, 32)[0]
	}
	// The ramp climbs 45 degrees to the right, so it faces up and left.
	if left, right := light(1), light(-1); left < right+60 {
		t.Errorf("the ramp gets %d from its own side and %d from behind", left, right)
	}
}

func TestDisplacementBudget(t *testing.T) {
	s := pictured(t)
	needsCompute(t, s.r)
	height := heightMap(t, s.r, 256, func(x, y int) byte { return byte(x ^ y) })
	mat := reliefMaterial(t, s.r, height, gfx.SurfaceGraph{Displacement: .1})
	for i := range 4 {
		s.add(float32(i%2)*2-1, 0, float32(i/2)*2-1, 1.8, 1.8).Material = mat
	}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	s.p.Views[0].Width, s.p.Views[0].Height = 512, 512
	relieved(t, s)
	full := s.r.Stats().Displacement
	s.r.cfg.DisplacementTriangles = int(full.Triangles / 5)
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.51, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	relieved(t, s)
	less := s.r.Stats().Displacement
	if full.Instances != 4 || less.Instances != 4 || less.Triangles > full.Triangles/5 || less.Triangles < full.Triangles/50 {
		t.Errorf("full %+v, with a fifth of the triangles %+v", full, less)
	}
	s.r.cfg.DisplacementTriangles = -1
	relieved(t, s)
	if st := s.r.Stats().Displacement; st.Instances != 0 || st.Flat != 4 {
		t.Errorf("turned off: %+v", st)
	}
	if err := s.r.DestroyMesh(s.plate); err != nil {
		t.Fatal(err)
	}
	if n := len(s.r.displaced.live) + len(s.r.displaced.bases); n != 0 {
		t.Errorf("%d objects outlive their mesh", n)
	}
}

// Where the device cannot displace, the mesh is drawn as it is.
func TestDisplacementFallsBack(t *testing.T) {
	s := pictured(t)
	if s.r.dev.Caps().Backend.DesktopCompute() {
		t.Skip("this device displaces")
	}
	height := heightMap(t, s.r, 16, func(x, y int) byte { return 255 })
	s.add(0, 0, 0, 4, 4).Material = reliefMaterial(t, s.r, height, gfx.SurfaceGraph{Displacement: 1})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}}
	if c := relieved(t, s)(32, 32); c[0] < 40 {
		t.Errorf("the flat plate is %v", c)
	}
	if st := s.r.Stats().Displacement; st.Flat != 1 || st.Instances != 0 {
		t.Errorf("stats %+v", st)
	}
}

// A kept scene shows the relief too, in the shape its cameras ask for, and
// goes back to its own records when the relief goes.
func TestDisplacementInScene(t *testing.T) {
	s := pictured(t)
	needsCompute(t, s.r)
	height := heightMap(t, s.r, 64, func(x, y int) byte { return byte(255 * (x / 8 % 2)) })
	relief := reliefMaterial(t, s.r, height, gfx.SurfaceGraph{Displacement: .2})
	in := s.add(0, 0, 0, 4, 4)
	in.Material = relief
	in.MotionID = 7
	scene := NewScene(s.p)
	show := func() gfx.DisplacementStats {
		t.Helper()
		for range 400 {
			if _, err := s.r.RenderScene(scene); err != nil {
				t.Fatal(err)
			}
			waitSettled(t, s.r.Pipelines())
			if st := s.r.Stats().Displacement; st.Waiting == 0 {
				return st
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("the mesh is not prepared")
		return gfx.DisplacementStats{}
	}
	s.p.Views[0].Width, s.p.Views[0].Height = 256, 256
	scene.UpdateFrame(s.p)
	near := show()
	if near.Instances != 1 || s.p.Instances[0].Mesh != s.plate || scene.Instance(0).Mesh != s.plate {
		t.Fatalf("%+v; the packet's own mesh is %v", near, scene.Instance(0).Mesh)
	}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 30, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	scene.UpdateFrame(s.p)
	if far := show(); far.Instances != 1 || far.Triangles >= near.Triangles {
		t.Errorf("from 6 m %+v, from 30 m %+v", near, far)
	}
	scene.SetInstance(0, gfx.Instance{Mesh: s.plate, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Scale3D(4, 4, 4)})
	if st := show(); st.Instances != 0 {
		t.Errorf("without the material: %+v", st)
	}
}
