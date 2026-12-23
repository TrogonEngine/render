package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"uuid"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

// extraQuad appends a square of side 2 centred on (cx, cy), facing +Z,
// whose vertices all have UV set 0 uv0, UV set 1 uv1 and colour c.
func extraQuad(m *gfx.MeshData, cx, cy float32, uv0, uv1 mgl32.Vec2, c mgl32.Vec4) {
	base := uint32(len(m.Vertices) / gfx.MeshExtraVertexFloats)
	for _, d := range [][2]float32{{-1, -1}, {1, -1}, {-1, 1}, {1, 1}} {
		m.Vertices = append(m.Vertices, cx+d[0], cy+d[1], 0, 0, 0, 1, uv0[0], uv0[1], 1, 0, 0, 1, uv1[0], uv1[1], c[0], c[1], c[2], c[3])
	}
	m.Indices = append(m.Indices, base+2, base, base+1, base+2, base+1, base+3)
}

// standardOf is m without its extra attributes.
func standardOf(m *gfx.MeshData) *gfx.MeshData {
	out := &gfx.MeshData{Label: m.Label, Format: gfx.MeshPosNormalUVTangent, Indices: m.Indices}
	for v := 0; v < len(m.Vertices); v += gfx.MeshExtraVertexFloats {
		out.Vertices = append(out.Vertices, m.Vertices[v:v+gfx.MeshFullVertexFloats]...)
	}
	return out
}

// twoSquares are squares 8 pixels a unit wide at (-2, 0) and (2, 0) in a
// 64-pixel view with a 90° field at distance 4: centred on pixels (16, 32)
// and (48, 32).
func twoSquares(s *stage, left, right mgl32.Vec4) *gfx.MeshData {
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(2*float32(math.Atan(1)), 1, .1)
	m := &gfx.MeshData{Label: "squares", Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(m, -2, 0, mgl32.Vec2{.25, .5}, mgl32.Vec2{.75, .5}, left)
	extraQuad(m, 2, 0, mgl32.Vec2{.25, .5}, mgl32.Vec2{.75, .5}, right)
	return m
}

// Vertex colours multiply the base colour (glTF COLOR_0) on rigid,
// skinned and morphed meshes alike.
func TestVertexColorPixels(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	red, green := mgl32.Vec3{.8, .1, .1}, mgl32.Vec3{.1, .8, .1}
	white := s.unlit(mgl32.Vec4{1, 1, 1, 1})
	half := s.unlit(mgl32.Vec4{.5, 1, 1, 1})
	for _, c := range []struct {
		name        string
		skin, morph bool
		lift        float32 // the morph target's weight, in units
	}{
		{name: "rigid"},
		{name: "skinned", skin: true},
		{name: "morphed", morph: true, lift: 1},
		{name: "skinned and morphed", skin: true, morph: true, lift: 1},
	} {
		m := twoSquares(s, red.Vec4(1), green.Vec4(1))
		in := gfx.Instance{Material: white, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -4)}
		s.p.Palettes, s.p.Joints, s.p.Morphs = s.p.Palettes[:0], s.p.Joints[:0], s.p.Morphs[:0]
		if c.skin {
			m.Skin = make([]gfx.Influence, len(m.Vertices)/gfx.MeshExtraVertexFloats)
			for i := range m.Skin {
				m.Skin[i].Weights[0] = 1
			}
			pal, joints := s.p.AddPalette(1)
			joints[0] = mgl32.Translate3D(0, -1, 0)
			in.Palette = pal
		}
		if c.morph {
			all := make([]uint32, len(m.Vertices)/gfx.MeshExtraVertexFloats)
			lift := make([][3]float32, len(all))
			for i := range all {
				all[i], lift[i] = uint32(i), [3]float32{0, 1}
			}
			m.Morphs = []gfx.MorphTarget{{Vertices: all, Position: lift}}
			in.Morphs = s.p.AddMorphs([]float32{c.lift})
		}
		in.Mesh = s.mesh(m)
		s.p.Instances = []gfx.Instance{in}
		y := 32
		if c.skin {
			y += 8
		}
		y -= int(8 * c.lift)
		img := s.draw()
		wantPixel(t, c.name+" red square", img, 16, y, red)
		wantPixel(t, c.name+" green square", img, 48, y, green)
		// The instance colour and the material's still multiply.
		s.p.Instances[0].Color = mgl32.Vec4{1, .5, 1, 1}
		s.p.Instances[0].Material = half
		img = s.draw()
		wantPixel(t, c.name+" tinted red square", img, 16, y, mgl32.Vec3{.4, .05, .1})
		wantPixel(t, c.name+" tinted green square", img, 48, y, mgl32.Vec3{.05, .4, .1})
	}
}

// uvTexture is a 2x1 linear texture: red at UV (0.25, 0.5) and green at
// (0.75, 0.5), with alphas a0 and a1.
func uvTexture(t *testing.T, s *stage, a0, a1 uint8) gfx.TextureID {
	t.Helper()
	id, err := s.r.UploadTexture(&gfx.TextureData{Label: "uv", Width: 2, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{204, 26, 26, a0, 26, 204, 26, a1}}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Each texture samples the UV set its material names: the base colour
// here, red at UV0 and green at UV1. A mesh without a second set samples
// the first.
func TestUV1BaseColorPixels(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	tex := uvTexture(t, s, 255, 255)
	material := func(uv1 gfx.TextureSet) gfx.MaterialID {
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "uv", Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1},
			Textures: gfx.MaterialTextures{BaseColor: tex, UV1: uv1}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	uv0, uv1 := material(0), material(gfx.TexBaseColor)
	others := material(gfx.TexMetallicRoughness | gfx.TexNormal | gfx.TexOcclusion | gfx.TexEmissive)
	m := twoSquares(s, mgl32.Vec4{1, 1, 1, 1}, mgl32.Vec4{1, 1, 1, 1})
	extra, plain := s.mesh(m), s.mesh(standardOf(m))
	red, green := mgl32.Vec3{.8, .1, .1}, mgl32.Vec3{.1, .8, .1}
	for _, c := range []struct {
		name     string
		mesh     gfx.MeshID
		material gfx.MaterialID
		want     mgl32.Vec3
	}{
		{"UV0 material", extra, uv0, red},
		{"UV1 material", extra, uv1, green},
		{"UV1 for the other textures", extra, others, red},
		{"UV1 material on a mesh without UV1", plain, uv1, red},
	} {
		s.p.Instances = []gfx.Instance{{Mesh: c.mesh, Material: c.material, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -4)}}
		img := s.draw()
		wantPixel(t, c.name, img, 16, 32, c.want)
		wantPixel(t, c.name, img, 48, 32, c.want)
	}
}

// Vertex colour alpha cuts an alpha-masked material out in the depth
// prepass, the opaque pass and picking.
func TestVertexAlphaCutout(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "cutout", Features: []string{"UNLIT"}, Alpha: gfx.AlphaMask,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1, AlphaCutoff: .5}})
	if err != nil {
		t.Fatal(err)
	}
	green := mgl32.Vec3{.1, .8, .1}
	m := twoSquares(s, mgl32.Vec4{.8, .1, .1, 0}, green.Vec4(1))
	entity := uuid.New()
	s.p.Instances = []gfx.Instance{{Entity: entity, Mesh: s.mesh(m), Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -4)}}
	img := s.draw()
	wantPixel(t, "cut-out square", img, 16, 32, mgl32.Vec3{})
	wantPixel(t, "opaque square", img, 48, 32, green)
	ids, err := s.r.ReadIDs(s.p)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids.At(16, 32); got != (uuid.UUID{}) {
		t.Errorf("picked %v through the cut-out square", got)
	}
	if got := ids.At(48, 32); got != entity {
		t.Errorf("picked %v on the opaque square, want %v", got, entity)
	}
}

// An alpha-masked base colour cuts out by the alpha of the UV set it
// samples, in the opaque pass and picking: transparent at UV0, opaque at
// UV1.
func TestUV1Cutout(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	tex := uvTexture(t, s, 0, 255)
	m := s.mesh(twoSquares(s, mgl32.Vec4{1, 1, 1, 1}, mgl32.Vec4{1, 1, 1, 1}))
	for _, c := range []struct {
		uv1  gfx.TextureSet
		want mgl32.Vec3
	}{{0, mgl32.Vec3{}}, {gfx.TexBaseColor, mgl32.Vec3{.1, .8, .1}}} {
		mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "cutout", Features: []string{"UNLIT"}, Alpha: gfx.AlphaMask,
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}, Textures: gfx.MaterialTextures{BaseColor: tex, UV1: c.uv1}})
		if err != nil {
			t.Fatal(err)
		}
		entity := uuid.New()
		s.p.Instances = []gfx.Instance{{Entity: entity, Mesh: m, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -4)}}
		wantPixel(t, "square", s.draw(), 16, 32, c.want)
		ids, err := s.r.ReadIDs(s.p)
		if err != nil {
			t.Fatal(err)
		}
		if got := ids.At(16, 32) == entity; got != (c.uv1 != 0) {
			t.Errorf("UV1 %b: picked %t", c.uv1, got)
		}
	}
}

// Masked casters with the extra attributes draw into the shadow map and
// the depth prepass with their own variants, in the right place. The
// software device runs no fragment shader in a depth-only pass, so the
// alpha test itself (shadow.wgsl and depth.wgsl fs_mask, the same as in
// picking) is not visible here: a standard masked caster with a
// transparent texel casts a full shadow on it too.
func TestExtraMaskedCaster(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	p := s.p
	p.Sun = gfx.DirectionalLight{Color: mgl32.Vec3{1, 1, 1}, Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true}
	square := &gfx.MeshData{Label: "wall", Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(square, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, mgl32.Vec4{})
	wall := s.mesh(standardOf(square))
	tex := uvTexture(t, s, 0, 255)
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "leaf", Alpha: gfx.AlphaMask, DoubleSided: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}, Textures: gfx.MaterialTextures{BaseColor: tex, UV1: gfx.TexBaseColor}})
	if err != nil {
		t.Fatal(err)
	}
	leaf := &gfx.MeshData{Label: "leaf", Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(leaf, 0, 0, mgl32.Vec2{.25, .5}, mgl32.Vec2{.75, .5}, mgl32.Vec4{1, 1, 1, 1})
	caster := s.mesh(leaf)
	centre := func(x float32) uint8 {
		p.Instances = []gfx.Instance{{Mesh: wall, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, 1)), Color: mgl32.Vec4{1, 1, 1, 1}},
			{Mesh: caster, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(x, 0, -3)}}
		return s.draw().NRGBAAt(32, 32).R
	}
	lit, shadowed := centre(-8), centre(-2.9)
	t.Logf("wall centre: caster aside %d, in the light %d", lit, shadowed)
	if lit < 40 || int(shadowed) > int(lit)/2 {
		t.Error("the caster with the extra attributes cast no shadow where it should")
	}
	m, _ := s.r.meshes.Get(meshHandle(caster))
	mm, _ := s.r.material(mat)
	for _, k := range []gfx.PipelineKey{mm.depthKey(false), shadowKey(mm.mask)} {
		k = s.r.meshKey(m, k, batch{})
		if _, st := s.r.cache.state(k); st != pipeReady || k.VertexLayout != 1 || k.Shader != depthMaskShader && k.Shader != shadowMask {
			t.Errorf("%s: vertex layout %d, state %d", k.Shader, k.VertexLayout, st)
		}
	}
}

// Every mesh program builds with the extra attributes: rigid, skinned,
// morphed and both, each lit feature and the custom morph materials.
func TestExtraVariantsBuild(t *testing.T) {
	s := newStage(t, 16, 16, Config{AntiAliasing: AAOff})
	r := s.r
	if err := r.registerMorphs(); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterMorphMaterial("test.custom", "@fragment fn fs_main(in: LitOut) -> @location(0) vec4<f32> { return in.color * textureSample(base_color_tex, material_sampler, lit_uv(in, 0u)); }"); err != nil {
		t.Fatal(err)
	}
	var keys []gfx.PipelineKey
	for f := range uint32(8) {
		keys = append(keys, materialKey(LitShader, f, hdrFormat), captureKey(LitShader, f))
	}
	pick := depthKey(false)
	pick.ColorFormat = gfx.FormatRGBA8Unorm
	for _, k := range []gfx.PipelineKey{depthKey(false), depthKey(true), shadowKey(false), shadowKey(true), motionKey(), pick} {
		keys = append(keys, k)
	}
	pick.Shader = pickMaskShader
	keys = append(keys, pick)
	pick.Shader = pickShader
	keys = append(keys, pick, errorKey(false), errorKey(true))
	custom := materialKey("test.custom", 0, hdrFormat)
	bit := r.morphs.custom["test.custom"]
	for _, k := range keys {
		k.VertexLayout = 1
		for _, v := range []gfx.PipelineKey{k, r.skinKey(k), r.morphKey(k, false), r.morphKey(k, true)} {
			if _, err := r.cache.Get(v); err != nil {
				t.Errorf("%s %b: %v", v.Shader, v.Features, err)
			}
		}
	}
	// Hardware ray queries pose skinned meshes of either stride.
	var deform rayDeformer
	if err := deform.pipeline(r); err != nil {
		t.Errorf("ray deform: %v", err)
	}
	deform.free(r)
	custom.VertexLayout = 1
	for shape := range uint32(4) {
		k := custom
		k.Features |= shape * bit
		if _, err := r.cache.Get(k); err != nil {
			t.Errorf("custom shape %d: %v", shape, err)
		}
	}
}

// A steady-state frame that draws meshes with the extra attributes, skinned
// and morphed too, allocates nothing.
func TestExtraFrameAllocs(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, dev)
	m := &gfx.MeshData{Label: "squares", Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(m, 0, 0, mgl32.Vec2{}, mgl32.Vec2{1, 1}, mgl32.Vec4{1, 0, 0, 1})
	rigid, _ := r.CreateMesh(m)
	m.Skin = make([]gfx.Influence, 4)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0, 1}, Position: [][3]float32{{0, 1}, {0, 1}}}}
	skinned, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p, err := fullPacket(r, []gfx.MeshID{rigid, rigid}, 300)
	if err != nil {
		t.Fatal(err)
	}
	pal, joints := p.AddPalette(1)
	joints[0] = mgl32.Ident4()
	p.Instances = append(p.Instances, gfx.Instance{Mesh: skinned, Palette: pal, Morphs: p.AddMorphs([]float32{.5}), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -3)})
	waitPipelines(t, r)
	for range 3 {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		waitPipelines(t, r)
	}
	if s := r.Settled(0); !s.Settled {
		t.Fatalf("not settled: %+v", s)
	}
	if a := testing.AllocsPerRun(50, func() { _ = r.Render(p) }); a != 0 {
		t.Errorf("a steady-state frame with the extra attributes allocates %v times", a)
	}
	if s := r.Stats(); s.Pipelines.InFrame != 0 || s.SkippedDraws != 0 {
		t.Fatalf("stats %+v", s)
	}
}

// extraOf is position and normal mesh m with UV sets at 0 and white
// vertices.
func extraOf(m *gfx.MeshData) *gfx.MeshData {
	out := *m
	out.Format, out.Vertices = gfx.MeshPosNormalUVTangentUV1Color, nil
	for v := 0; v < len(m.Vertices); v += gfx.MeshVertexFloats {
		out.Vertices = append(append(out.Vertices, m.Vertices[v:v+gfx.MeshVertexFloats]...), 0, 0, 1, 0, 0, 1, 0, 0, 1, 1, 1, 1)
	}
	return &out
}

// The compute ray tracer poses a skinned caster with the extra
// attributes. (Hardware ray queries pose it in ray_deform.wgsl, which
// needs a GPU.)
func TestExtraAnimatedRayShadow(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	p := s.p
	p.Environment.RayTracing = true
	p.Sun = gfx.DirectionalLight{Color: mgl32.Vec3{1, 1, 1}, Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true}
	wall := s.mesh(testscene.CubeMesh())
	caster := extraOf(testscene.CubeMesh())
	caster.Skin = make([]gfx.Influence, len(caster.Vertices)/caster.Format.Floats())
	for i := range caster.Skin {
		caster.Skin[i].Weights[0] = 1
	}
	box := s.mesh(caster)
	pal, joints := p.AddPalette(1)
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{
		{Mesh: wall, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, .1)), Color: white},
		{Mesh: box, Transform: mgl32.Translate3D(-2.9, 0, -3), Palette: pal, Color: white},
	}
	draw := func(x float32) uint8 {
		p.Frame++
		joints[0] = mgl32.Translate3D(x, 0, 0)
		c := s.draw().NRGBAAt(32, 32)
		if !s.r.views[0].rtOn {
			t.Fatal("compute ray tracing inactive")
		}
		return c.R
	}
	dark, lit, again := draw(0), draw(-5), draw(0)
	t.Logf("joint shadow %d -> %d -> %d", dark, lit, again)
	if int(dark)+40 > int(lit) || again != dark {
		t.Error("the skinned caster with the extra attributes did not move its ray-traced shadow")
	}
}
