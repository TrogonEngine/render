package render

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

// ball is a sphere in the full vertex format with four targets: 0 pulls its
// top up, 1 pushes its right side in, 2 moves nothing, and 3 slides all of it
// by one unit to the right.
func ball() *gfx.MeshData {
	s := testscene.SphereMesh(12, 18)
	m := &gfx.MeshData{Label: "ball", Format: gfx.MeshPosNormalUVTangent, Indices: s.Indices}
	var up, in, slide gfx.MorphTarget
	for v := range uint32(len(s.Vertices) / gfx.MeshVertexFloats) {
		p := mgl32.Vec3(s.Vertices[v*gfx.MeshVertexFloats:][:3])
		t := mgl32.Vec3{-p[2], 0, p[0]}
		if t.Len() < 1e-3 {
			t = mgl32.Vec3{1, 0, 0}
		}
		t = t.Normalize()
		m.Vertices = append(m.Vertices, p[0], p[1], p[2], p[0], p[1], p[2], p[0]*.5+.5, p[2]*.5+.5, t[0], t[1], t[2], 1)
		if p[1] > .2 {
			up.Vertices = append(up.Vertices, v)
			up.Position = append(up.Position, mgl32.Vec3{0, (p[1] - .2) * .9, 0})
			up.Normal = append(up.Normal, mgl32.Vec3{p[0] * .7, -.2, p[2] * .7})
		}
		if p[0] > .3 {
			in.Vertices = append(in.Vertices, v)
			in.Position = append(in.Position, mgl32.Vec3{(.3 - p[0]) * 1.2, 0, p[2] * .1})
			in.Normal = append(in.Normal, mgl32.Vec3{.1, p[1], p[2]})
			in.Tangent = append(in.Tangent, mgl32.Vec3{.2, p[0] * .5, 0})
		}
		slide.Vertices = append(slide.Vertices, v)
		slide.Position = append(slide.Position, mgl32.Vec3{1, 0, 0})
	}
	m.Morphs = []gfx.MorphTarget{up, in, {}, slide}
	return m
}

// moved is m without targets, in the shape that the weights give it.
func moved(m *gfx.MeshData, weights ...float32) *gfx.MeshData {
	out := *m
	out.Morphs, out.Vertices = nil, slices.Clone(m.Vertices)
	n := m.Format.Floats()
	for k, w := range weights {
		t := &m.Morphs[k]
		for i, v := range t.Vertices {
			at := out.Vertices[int(v)*n:]
			for a := range 3 {
				if len(t.Position) > 0 {
					at[a] += w * t.Position[i][a]
				}
				if len(t.Normal) > 0 {
					at[3+a] += w * t.Normal[i][a]
				}
				if len(t.Tangent) > 0 {
					at[8+a] += w * t.Tangent[i][a]
				}
			}
		}
	}
	for v := 0; v < len(out.Vertices); v += n {
		normal := mgl32.Vec3(out.Vertices[v+3:][:3]).Normalize()
		copy(out.Vertices[v+3:], normal[:])
	}
	return &out
}

// bent gives every vertex of m two joints, by height.
func bent(m *gfx.MeshData) *gfx.MeshData {
	n := m.Format.Floats()
	m.Skin = make([]gfx.Influence, len(m.Vertices)/n)
	for i := range m.Skin {
		w := min(max(m.Vertices[i*n+1]+.5, 0), 1)
		m.Skin[i] = gfx.Influence{Joints: [4]uint16{0, 1}, Weights: [4]float32{1 - w, w}}
	}
	return m
}

// differ returns how many pixels are more than slack steps apart.
func differ(a, b []byte, slack int) int {
	n := 0
	for i := 0; i < len(a); i += 4 {
		for k := range 4 {
			if d := int(a[i+k]) - int(b[i+k]); max(d, -d) > slack {
				n++
				break
			}
		}
	}
	return n
}

// Every pass draws the shape that the weights give, as if the mesh had been
// uploaded in it: depth, shadows, colour with and without a normal map or an
// alpha mask, picking and probes, with and without a skin and multisampling.
func TestMorphedMeshLooksMoved(t *testing.T) {
	const w, h = 64, 64
	weights := []float32{.8, .6, 0, -.25}
	for _, skinned := range []bool{false, true} {
		for _, aa := range []AntiAliasing{AAOff, AAMSAA4x} {
			t.Run(fmt.Sprintf("skinned=%v/%v", skinned, aa), func(t *testing.T) {
				t.Parallel()
				s := newStage(t, w, h, Config{AntiAliasing: AAOff})
				if aa == AAMSAA4x {
					if s.r.dev.Caps().Backend == gfx.BackendSoftware {
						t.Skip("the software driver has no multisampling")
					}
					if err := s.r.SetAntiAliasing(aa); err != nil {
						t.Fatal(err)
					}
				}
				shape := ball
				if skinned {
					shape = func() *gfx.MeshData { return bent(ball()) }
				}
				var normals []byte
				for i := range 16 * 16 {
					normals = append(normals, byte(128+40*(i%3-1)), byte(128+40*(i/16%3-1)), 230, 255)
				}
				tex, err := s.r.UploadTexture(&gfx.TextureData{Label: "bumps", Width: 16, Height: 16, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{normals}})
				if err != nil {
					t.Fatal(err)
				}
				holes := checker(16, 16)
				for i := 3; i < len(holes); i += 4 {
					holes[i] = byte(255 * (i / 4 / 4 % 2))
				}
				mask, err := s.r.UploadTexture(&gfx.TextureData{Label: "holes", Width: 16, Height: 16, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{holes}})
				if err != nil {
					t.Fatal(err)
				}
				material := func(d gfx.MaterialDesc) gfx.MaterialID {
					id, err := s.r.CreateMaterial(&d)
					if err != nil {
						t.Fatal(err)
					}
					return id
				}
				gloss := gfx.MaterialParams{BaseColor: mgl32.Vec4{.8, .4, .2, 1}, Roughness: .4, NormalScale: 1, AlphaCutoff: .5}
				materials := map[string]gfx.MaterialID{
					"plain":  material(gfx.MaterialDesc{Params: gloss}),
					"normal": material(gfx.MaterialDesc{Params: gloss, Textures: gfx.MaterialTextures{Normal: tex}}),
					"masked": material(gfx.MaterialDesc{Params: gloss, Alpha: gfx.AlphaMask, Textures: gfx.MaterialTextures{BaseColor: mask}}),
				}
				probe, err := s.r.CreateProbe("room")
				if err != nil {
					t.Fatal(err)
				}
				mirror := material(gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Metallic: 1, Roughness: .05}})
				white := mgl32.Vec4{1, 1, 1, 1}
				base, ref, still := s.mesh(shape()), s.mesh(moved(shape(), weights...)), s.mesh(moved(shape()))
				// Creating the first morph mesh queues all its shader variants.
				// Finish their compilation before timing a settled draw.
				if err := s.r.PrewarmBuiltins(); err != nil {
					t.Fatal(err)
				}
				for _, m := range s.r.materials.All() {
					keys := append(m.keys(), s.r.sceneKey(m.lit, true))
					if err := s.r.cache.Prewarm(s.r.morphKeys(keys...)...); err != nil {
						t.Fatal(err)
					}
				}
				s.p.Instances = []gfx.Instance{
					{Color: white, Transform: mgl32.Translate3D(0, 1, 0).Mul4(mgl32.HomogRotate3DY(.3))},
					{Mesh: s.mesh(solid()), Color: white, Transform: mgl32.Translate3D(-4, -1, -4).Mul4(mgl32.Scale3D(8, 1, 8))},
					{Mesh: s.mesh(testscene.SphereMesh(8, 12)), Material: mirror, Color: white, Transform: mgl32.Translate3D(1.6, .6, 1.2).Mul4(mgl32.Scale3D(.6, .6, .6))},
				}
				if skinned {
					n, joints := s.p.AddPalette(2)
					joints[0] = mgl32.Ident4()
					joints[1] = mgl32.Translate3D(.1, .2, 0).Mul4(mgl32.HomogRotate3DZ(.4))
					s.p.Instances[0].Palette = n
				}
				s.p.Morphs = []gfx.MorphWeight{{Target: 3, Weight: -.25}, {Target: 1, Weight: .6}, {Target: 0, Weight: .8}}
				s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.5, -1, -.3}, Color: mgl32.Vec3{1.5, 1.4, 1.2}, Ambient: .2, Shadows: true}
				s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{-2, 3, 2}, Color: mgl32.Vec3{.3, .5, 1}, Intensity: 4, Range: 9}}
				s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.1, .2, .5}, Horizon: mgl32.Vec3{.5, .5, .5}, Ground: mgl32.Vec3{.1, .1, .1}}
				s.p.Probes = []gfx.ProbePlacement{{Probe: probe, Position: mgl32.Vec3{1.6, .6, 1.2}, BoxMin: mgl32.Vec3{1, 0, .5}, BoxMax: mgl32.Vec3{2.5, 2, 2}}}
				s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{2.5, 3.2, 6}, mgl32.Vec3{.3, .9, 0}, mgl32.Vec3{0, 1, 0})
				s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.8, 1, .1)
				for i := range s.p.Instances {
					s.p.Instances[i].Entity[0] = byte(i + 1)
				}
				shot := func(mesh gfx.MeshID, morphs gfx.MorphRange) (pixels, ids []byte) {
					s.p.Instances[0].Mesh, s.p.Instances[0].Morphs = mesh, morphs
					if err := s.r.CaptureProbe(probe); err != nil {
						t.Fatal(err)
					}
					img := s.draw()
					id, err := s.r.ReadIDs(s.p)
					if err != nil {
						t.Fatal(err)
					}
					return img.Pix, id.Pixels
				}
				if skinned {
					delete(materials, "plain") // the software driver is slow
				}
				for name, mat := range materials {
					s.p.Instances[0].Material = mat
					got, gotIDs := shot(base, gfx.MorphRange{First: 0, Count: 3})
					want, wantIDs := shot(ref, gfx.MorphRange{})
					// Rounding may flip a pixel of an edge.
					if n := differ(got, want, 4); n > 4 {
						t.Errorf("%s: %d pixels are not those of the moved mesh", name, n)
					}
					if n := differ(gotIDs, wantIDs, 0); n > 4 {
						t.Errorf("%s: picking differs from the moved mesh in %d pixels", name, n)
					}
					if name != "masked" {
						continue
					}
					plain, plainIDs := shot(still, gfx.MorphRange{})
					if a, b := differ(want, plain, 4), differ(wantIDs, plainIDs, 0); a < w*h/20 || b < w*h/40 {
						t.Errorf("only %d pixels and %d IDs show the weights", a, b)
					}
				}
			})
		}
	}
}

// A square that a weight slides and grows covers exactly the pixels it
// should.
func TestMorphPixels(t *testing.T) {
	const size = 64
	s := newStage(t, size, size, Config{AntiAliasing: AAOff})
	// Corners at ±1 at a distance where the view is 8 units wide: 8 pixels a
	// unit. Target 0 slides it by 1 unit, target 1 lifts its top by 2.
	m := &gfx.MeshData{Label: "square", Format: gfx.MeshPosNormal, Indices: []uint32{2, 0, 1, 2, 1, 3}}
	for _, c := range [][2]float32{{-1, -1}, {1, -1}, {-1, 1}, {1, 1}} {
		m.Vertices = append(m.Vertices, c[0], c[1], 0, 0, 0, 1)
	}
	m.Morphs = []gfx.MorphTarget{
		{Vertices: []uint32{0, 1, 2, 3}, Position: [][3]float32{{1}, {1}, {1}, {1}}},
		{Vertices: []uint32{2, 3}, Position: [][3]float32{{0, 2}, {0, 2}}},
	}
	red := mgl32.Vec3{.8, .1, .1}
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(2*float32(math.Atan(1)), 1, .1)
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(m), Material: s.unlit(red.Vec4(1)), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -4)}}
	for _, c := range []struct {
		slide, lift    float32
		x0, x1, y0, y1 int // pixels
	}{
		{0, 0, 24, 40, 24, 40},
		{1, 0, 32, 48, 24, 40},
		{-2, 0, 8, 24, 24, 40},
		{.5, .5, 28, 44, 16, 40},
		{0, 1, 24, 40, 8, 40},
		{0, -.5, 24, 40, 32, 40},
	} {
		s.p.Morphs = s.p.Morphs[:0]
		s.p.Instances[0].Morphs = s.p.AddMorphs([]float32{c.slide, c.lift})
		img := s.draw()
		for y := range size {
			for x := range size {
				want := mgl32.Vec3{}
				if x >= c.x0 && x < c.x1 && y >= c.y0 && y < c.y1 {
					want = red
				}
				if r := img.NRGBAAt(x, y).R; r > 100 != (want == red) {
					t.Fatalf("slide %v lift %v: pixel %d,%d has red %d", c.slide, c.lift, x, y, r)
				}
			}
		}
		wantPixel(t, "inside", img, (c.x0+c.x1)/2, (c.y0+c.y1)/2, red)
	}
}

// A mesh that has targets but no active one, or only weights that count for
// nothing, is drawn like one without: the same pixels, passes and draws, and
// no program that morphs.
func TestUnmorphedIsUntouched(t *testing.T) {
	nan := float32(math.NaN())
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.5, -1, -.3}, Color: mgl32.Vec3{1.5, 1.4, 1.2}, Ambient: .2, Shadows: true}
	plain := s.mesh(moved(ball()))
	if s.r.cache.has(LitShader+".morph") || s.r.lay.morph != 0 {
		t.Error("a scene without targets has the programs that morph")
	}
	s.p.Instances = []gfx.Instance{{Mesh: plain, Transform: mgl32.Translate3D(0, 0, -4), Color: mgl32.Vec4{1, .5, .2, 1}}}
	s.draw() // the environment's maps
	want := s.draw()
	passes, batches := len(s.r.cmds.Passes), slices.Clone(s.r.batches)
	var ops []gfx.Op
	for _, c := range s.r.cmds.Cmds {
		ops = append(ops, c.Op)
	}
	s.p.Instances[0].Mesh = s.mesh(ball())
	// A new handle redraws the atlas once. Compare like-for-like warm
	// frames below, and require identical pixels on the cold draw too.
	if img := s.draw(); !bytes.Equal(img.Pix, want.Pix) || s.r.ShadowCacheStats().Rendered != s.r.cascades() {
		t.Fatal("replacement mesh did not rebuild identical shadows")
	}
	for name, weights := range map[string][]gfx.MorphWeight{
		"none": nil, "zero": {{Target: 0}}, "no such target": {{Target: 4, Weight: 1}, {Target: math.MaxUint32, Weight: 1}},
		"not finite": {{Target: 0, Weight: nan}, {Target: 1, Weight: float32(math.Inf(1))}},
		"too large":  {{Target: 3, Weight: math.MaxFloat32}, {Target: 2, Weight: 1}},
	} {
		s.p.Morphs = weights
		s.p.Instances[0].Morphs = gfx.MorphRange{Count: uint32(len(weights))}
		if img := s.draw(); !bytes.Equal(img.Pix, want.Pix) {
			t.Errorf("%s: the picture changed", name)
		}
		if len(s.r.cmds.Passes) != passes || len(s.r.batches) != len(batches) || s.r.batches[0].morphed {
			t.Errorf("%s: %d passes and batches %+v, want %d and %+v", name, len(s.r.cmds.Passes), s.r.batches, passes, batches)
		}
		if !slices.EqualFunc(s.r.cmds.Cmds, ops, func(c gfx.Command, op gfx.Op) bool { return c.Op == op }) {
			t.Errorf("%s: other commands", name)
		}
		if got := s.r.Stats().Morphs; got != (gfx.MorphStats{}) {
			t.Errorf("%s: stats %+v", name, got)
		}
	}
}

// many is a triangle with n targets, where target i moves it by i+1 along X.
func many(n int) *gfx.MeshData {
	m := cube()
	for i := range n {
		x := float32(i + 1)
		m.Morphs = append(m.Morphs, gfx.MorphTarget{Vertices: []uint32{0, 1, 2}, Position: [][3]float32{{x}, {x}, {x}}})
	}
	return m
}

func uploaded(t testing.TB, r *Renderer, id gfx.MeshID) *mesh {
	t.Helper()
	m, ok := r.meshes.Get(meshHandle(id))
	if !ok {
		t.Fatal("no such mesh")
	}
	return m
}

func TestStrongestMorphsWin(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(many(40))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	// Targets 0 to 9 are weak, 10 to 14 strong, half of them negative, and
	// 15 to 39 all equal: the lowest of those fill the rest.
	var sum float32
	for i := range uint32(40) {
		w := float32(.5)
		switch {
		case i < 10:
			w = .1
		case i < 15:
			w = float32(i) * (1 - 2*float32(i%2))
		}
		if i >= 10 && i < 26 {
			sum += max(w, -w) * float32(i+1)
		}
		p.Morphs = append(p.Morphs, gfx.MorphWeight{Target: i, Weight: w})
	}
	p.Instances[0].Morphs = gfx.MorphRange{Count: 40}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(r.morphs.data)
	if got := r.Stats().Morphs; got != (gfx.MorphStats{Instances: 1, Weights: gfx.MaxActiveMorphs, Overflow: 24}) {
		t.Errorf("stats %+v", got)
	}
	if grow := r.spheres[0][3] - uploaded(t, r, id).radius; math.Abs(float64(grow/sum)-1) > 1e-3 {
		t.Errorf("the bounds grow by %v, want %v", grow, sum)
	}
	// The order in the packet does not matter.
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		rng.Shuffle(len(p.Morphs), func(i, j int) { p.Morphs[i], p.Morphs[j] = p.Morphs[j], p.Morphs[i] })
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(r.morphs.data, want) {
			t.Fatal("other weights won")
		}
	}
	p.Instances[0].Morphs.Count++
	if err := r.Render(p); err == nil || !strings.Contains(err.Error(), "instance 0 has morph weights 0+41 of 40") {
		t.Errorf("weights past the packet's: %v", err)
	}
}

// A mesh that its weights carry into the view is drawn, and the bounds used
// for that hold every vertex, also under a skin.
func TestMorphBounds(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	base := bent(ball())
	rigid, err := r.CreateMesh(ball())
	if err != nil {
		t.Fatal(err)
	}
	skinned, err := r.CreateMesh(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{rigid, skinned}, 2)
	var joints []mgl32.Mat4
	p.Instances[1].Palette, joints = p.AddPalette(2)
	rng := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		weights := []float32{rng.Float32()*6 - 3, rng.Float32()*6 - 3, 1, rng.Float32()*6 - 3}
		p.Morphs = p.Morphs[:0]
		at := p.AddMorphs(weights)
		for i := range p.Instances {
			p.Instances[i].Morphs = at
			p.Instances[i].Transform = mgl32.Translate3D(rng.Float32(), 2, -3).Mul4(mgl32.HomogRotate3DY(rng.Float32())).Mul4(mgl32.Scale3D(1, 2, .5))
		}
		joints[0] = mgl32.Translate3D(rng.Float32()*3, 0, 0)
		joints[1] = mgl32.HomogRotate3DX(rng.Float32() * 3).Mul4(mgl32.Scale3D(1, 1, 2))
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		m := moved(base, weights...)
		for v := range len(m.Vertices) / 12 {
			at := mgl32.Vec3(m.Vertices[v*12:][:3]).Vec4(1)
			skin := m.Skin[v]
			joint := joints[0].Mul(skin.Weights[0]).Add(joints[1].Mul(skin.Weights[1]))
			for i, q := range []mgl32.Vec4{at, joint.Mul4x1(at)} {
				q = p.Instances[i].Transform.Mul4x1(q)
				if s := r.spheres[i]; q.Vec3().Sub(s.Vec3()).Len() > s[3] {
					t.Fatalf("instance %d with weights %v: vertex %d at %v is outside %v", i, weights, v, q, s)
				}
			}
		}
	}

	// Far to the left of the view, and back in it by target 3.
	p.Instances = p.Instances[:1]
	p.Instances[0].Transform = mgl32.Translate3D(-50, 0, -5)
	draws := func(w float32) int {
		p.Morphs = p.Morphs[:0]
		p.Instances[0].Morphs = p.AddMorphs([]float32{0, 0, 0, w})
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, c := range r.cmds.Cmds {
			if c.Op == gfx.OpDrawIndexed {
				n++
			}
		}
		return n
	}
	if out, in := draws(1), draws(50); out != 0 || in != 2 {
		t.Errorf("%d draws out of the view, %d in it", out, in)
	}
}

// A level of detail may stray further from the full mesh where it is morphed,
// and the meshlets do not bound the shape: such an instance draws finer, and
// whole.
func TestMorphsAndLevels(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m := lodMesh(true)
	m.Morphs = []gfx.MorphTarget{
		{Vertices: []uint32{0}, Position: [][3]float32{{.2, 0, 0}}},
		{Vertices: []uint32{0, 1, 2}, Normal: [][3]float32{{1}, {1}, {1}}},
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 4)
	for i := range p.Instances { // TestLODSelection: a pixel is about z/29
		p.Instances[i].Transform = mgl32.Translate3D(0, 0, -20)
	}
	for i, w := range [][]float32{nil, {.1}, {5}, {0, 1}} {
		p.Instances[i].Morphs = p.AddMorphs(w)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	for i, want := range []uint8{1, 1, 0, 1} {
		if got, _ := r.InstanceLevel(i); got != want {
			t.Errorf("instance %d draws level %d, want %d", i, got, want)
		}
	}
	if len(r.batches) != 3 {
		t.Fatalf("batches %+v", r.batches)
	}
	for _, b := range r.batches {
		if b.morphed == (b.job >= 0) {
			t.Errorf("batch %+v: only what is not morphed is culled by meshlets", b)
		}
	}
}

// The parts of one morphed entity join in the depth passes as they do when it
// is not morphed, and share their weights.
func TestMorphedPartsJoin(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m := many(2)
	m.Indices = append(m.Indices, 2, 1, 0)
	m.Submeshes = []gfx.IndexRange{{First: 0, Count: 3}, {First: 3, Count: 3}}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 4)
	a, b := p.AddMorphs([]float32{1, 0}), p.AddMorphs([]float32{0, 1})
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Ident4()
		p.Instances[i].Submesh = uint32(i % 2)
	}
	for _, c := range []struct {
		morphs  [4]gfx.MorphRange
		batches int
		depth   int
		weights int
	}{
		{[4]gfx.MorphRange{}, 2, 1, 0},
		{[4]gfx.MorphRange{a, a, b, b}, 2, 1, 2},
		{[4]gfx.MorphRange{a, a, {}, {}}, 4, 2, 1}, // a morphed entity and a still one
		{[4]gfx.MorphRange{a, b, b, a}, 2, 2, 3},
	} {
		for i := range p.Instances {
			p.Instances[i].Morphs = c.morphs[i]
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if len(r.batches) != c.batches || len(r.depthBatches) != c.depth || r.Stats().Morphs.Weights != c.weights {
			t.Errorf("%v: %d batches, %d for depth, %d weights, want %+v", c.morphs, len(r.batches), len(r.depthBatches), r.Stats().Morphs.Weights, c)
		}
	}
}

// A material with a shader of its own draws the base shape in every pass, and
// the ray-traced scene includes both the base and morphed shapes.
func TestMorphsThatCannotShow(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(many(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	text, _ := builtinFile("lit.wgsl")
	if err := r.RegisterShader(r.MaterialProgram("custom", text)); err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Shader: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 3)
	p.Morphs = []gfx.MorphWeight{{Weight: 1}}
	for i := range 2 {
		p.Instances[i].Morphs = gfx.MorphRange{Count: 1}
	}
	p.Instances[0].Material = mat
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, true, false} {
		if got := r.morphs.state(int32(i)) != 0; got != want {
			t.Errorf("instance %d morphed: %v", i, got)
		}
	}
	p.Environment.RayTracing = true
	settle(t, r, p)
	if got := r.rt.instOrder; !slices.Equal(got, []int32{0, 1, 2}) {
		t.Errorf("rays see instances %v, want 0, 1 and 2", got)
	}
}

func TestMorphValidation(t *testing.T) {
	nan := float32(math.NaN())
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev) // which fails on leaked handles
	for want, target := range map[string]gfx.MorphTarget{
		"delta 0 is for vertex 3 of 3": {Vertices: []uint32{3}, Position: [][3]float32{{1}}},
		"delta 1 is for vertex 1 of 3": {Vertices: []uint32{1, 1}, Position: [][3]float32{{1}, {1}}},
		"2 position deltas for 1":      {Vertices: []uint32{1}, Position: [][3]float32{{1}, {1}}},
		"2 normal deltas for 1":        {Vertices: []uint32{1}, Normal: [][3]float32{{1}, {1}}},
		"2 tangent deltas for 1":       {Vertices: []uint32{1}, Tangent: [][3]float32{{1}, {1}}},
		"vertex 2 changes by":          {Vertices: []uint32{2}, Position: [][3]float32{{0, nan}}},
	} {
		m := cube()
		m.Morphs = []gfx.MorphTarget{{}, target}
		if _, err := r.CreateMesh(m); err == nil || !strings.Contains(err.Error(), `mesh "tri" morph target 1: `+want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	// Targets that move nothing cost nothing but their place.
	m := cube()
	m.Morphs = []gfx.MorphTarget{{}, {Vertices: []uint32{1}, Position: [][3]float32{{}}}}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	p.Instances[0].Morphs = p.AddMorphs([]float32{1, 1})
	if err := r.Render(p); err != nil || r.Stats().Morphs.Instances != 0 {
		t.Errorf("%v, %+v", err, r.Stats().Morphs)
	}
}

// crowd is a packet of n instances of a mesh with 52 targets, each with 20
// weights of its own.
func crowd(t testing.TB, r *Renderer, n int) *gfx.FramePacket {
	id, err := r.CreateMesh(many(52))
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, n)
	rng := rand.New(rand.NewPCG(5, 6))
	for i := range p.Instances {
		w := make([]float32, 52)
		for k := range 20 {
			w[(k*7+i)%52] = rng.Float32()
		}
		p.Instances[i].Morphs = p.AddMorphs(w)
	}
	return p
}

// Morphed instances draw without allocating or building a pipeline inside a
// frame, and the same packet gives the same bytes on another renderer.
func TestMorphFrames(t *testing.T) {
	var data [2][]byte
	for k := range data {
		dev := null.New(null.Config{})
		r, err := New(dev, Config{Logger: quietLogger(), ShadowSize: 64, ProbeSize: 16})
		if err != nil {
			t.Fatal(err)
		}
		p := crowd(t, r, 100)
		p.Sun.Shadows = true
		settle(t, r, p)
		if n := r.Stats().Pipelines.InFrame; n != 0 {
			t.Errorf("%d pipelines were built inside a frame", n)
		}
		if got := r.Stats().Morphs; got.Instances != 100 || got.Weights != 1600 || got.Overflow != 400 {
			t.Errorf("stats %+v", got)
		}
		if a := testing.AllocsPerRun(50, func() {
			if err := r.Render(p); err != nil {
				panic(err)
			}
		}); a != 0 {
			t.Error("allocations", a)
		}
		data[k] = append(slices.Clone(r.morphs.data), r.instData...)
		// Another anti-aliasing mode and new materials find their pipelines
		// in the background too.
		if err := r.SetAntiAliasing(AAMSAA4x); err != nil {
			t.Fatal(err)
		}
		if p.Instances[0].Material, err = r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaMask}); err != nil {
			t.Fatal(err)
		}
		settle(t, r, p)
		if n := r.Stats().Pipelines.InFrame; n != 0 {
			t.Errorf("%d pipelines were built inside a frame after the settings changed", n)
		}
		if err := r.DestroyMesh(p.Instances[0].Mesh); err != nil {
			t.Fatal(err)
		}
		closeAll(t, r, dev)
	}
	if !bytes.Equal(data[0], data[1]) {
		t.Error("the same packet packed differently")
	}
}

func BenchmarkMorphedInstances(b *testing.B) {
	for _, morphing := range []bool{false, true} {
		b.Run(fmt.Sprintf("morphed=%v", morphing), func(b *testing.B) {
			r, dev := newRenderer(b, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
			defer closeAll(b, r, dev)
			p := crowd(b, r, 1000)
			if !morphing {
				for i := range p.Instances {
					p.Instances[i].Morphs = gfx.MorphRange{}
				}
			}
			if err := r.PrewarmBuiltins(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// The picture of the README: a ball at several weights of its targets.
func TestMorphPicture(t *testing.T) {
	dir := os.Getenv("TROGON_MORPH_OUT")
	if dir == "" {
		t.Skip("TROGON_MORPH_OUT is not set")
	}
	const size = 240
	s := newStage(t, size, size, Config{AntiAliasing: AAOff})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.5, -1, -.4}, Color: mgl32.Vec3{1.6, 1.5, 1.3}, Ambient: .3, Shadows: true}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.2, .3, .6}, Horizon: mgl32.Vec3{.6, .65, .7}, Ground: mgl32.Vec3{.2, .2, .2}}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{2.2, 2.6, 5.2}, mgl32.Vec3{0, 1, 0}, mgl32.Vec3{0, 1, 0})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.85, 1, .1)
	s.p.Instances = []gfx.Instance{
		{Mesh: s.mesh(ball()), Color: mgl32.Vec4{.9, .4, .2, 1}, Transform: mgl32.Translate3D(0, 1, 0)},
		{Mesh: s.mesh(solid()), Color: mgl32.Vec4{.7, .7, .7, 1}, Transform: mgl32.Translate3D(-4, -1, -4).Mul4(mgl32.Scale3D(8, 1, 8))},
	}
	strip := image.NewNRGBA(image.Rect(0, 0, size*5, size))
	for i, w := range [][]float32{{0, 0}, {.5, 0}, {1, 0}, {1, 1}, {-.6, 1}} {
		s.p.Morphs = s.p.Morphs[:0]
		s.p.Instances[0].Morphs = s.p.AddMorphs(w)
		s.draw()
		draw.Draw(strip, image.Rect(size*i, 0, size*(i+1), size), s.draw(), image.Point{}, draw.Src)
	}
	f, err := os.Create(filepath.Join(dir, "morphs.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, strip); err != nil {
		t.Fatal(err)
	}
}
