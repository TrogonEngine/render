package render

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

const tintFragment = `@fragment fn fs_main(in: LitOut) -> @location(0) vec4<f32> {
#ifdef TINT
    return vec4<f32>(0.8, 0.1, 0.2, 1.0)*in.color;
#else
    return material.base_color;
#endif
}`

func TestMorphMaterialPixels(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	if err := s.r.RegisterMorphMaterial("paint", tintFragment, "TINT"); err != nil {
		t.Fatal(err)
	}
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Shader: "paint", Features: []string{"TINT"}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Color: mgl32.Vec4{1, 1, 1, 1}, Material: mat, Transform: mgl32.Translate3D(0, 0, -4)}}
	in := &s.p.Instances[0]
	in.Entity[0] = 1
	weight := s.p.AddMorphs([]float32{0, 0, 0, .6})
	shot := func(id gfx.MeshID, weights gfx.MorphRange) ([]byte, []byte) {
		in.Mesh, in.Morphs = id, weights
		pix := s.draw().Pix
		ids, err := s.r.ReadIDs(s.p)
		if err != nil {
			t.Fatal(err)
		}
		if s.r.Stats().Shaders.ErrorDraws != 0 {
			t.Fatal("error material drawn")
		}
		return pix, ids.Pixels
	}
	for _, skin := range []bool{false, true} {
		shape := ball()
		if skin {
			shape = bent(shape)
			n, joints := s.p.AddPalette(2)
			joints[0] = mgl32.Ident4()
			joints[1] = mgl32.HomogRotate3DZ(.3)
			in.Palette = n
		}
		base := s.mesh(shape)
		ref := s.mesh(moved(shape, 0, 0, 0, .6))
		plain, _ := shot(base, gfx.MorphRange{})
		got, ids := shot(base, weight)
		want, expectedIDs := shot(ref, gfx.MorphRange{})
		if differ(got, plain, 4) < 150 || differ(got, want, 4) > 4 || differ(ids, expectedIDs, 0) > 4 {
			t.Fatalf("skinned %v: shape changed %d pixels, differs from baked shape by %d pixels, %d IDs", skin, differ(got, plain, 4), differ(got, want, 4), differ(ids, expectedIDs, 0))
		}
	}
	if err := s.r.ReloadShader("paint", strings.Replace(tintFragment, "0.8, 0.1", "0.1, 0.8", 1)); err != nil {
		t.Fatal(err)
	}
	before, _ := shot(s.mesh(bent(ball())), weight)
	if err := s.r.ReloadShader("paint", tintFragment); err != nil {
		t.Fatal(err)
	}
	after, _ := shot(in.Mesh, weight)
	if bytes.Equal(before, after) {
		t.Fatal("reload did not update the skinned morph shader")
	}
}

func TestMorphMaterialRegistration(t *testing.T) {
	r, dev := newRenderer(t, null.Config{RejectShader: badShader}, Config{})
	defer closeAll(t, r, dev)
	for _, features := range [][]string{{"SKINNED"}, {"MORPHED"}, make([]string, 31)} {
		if err := r.RegisterMorphMaterial("paint", tintFragment, features...); err == nil {
			t.Fatal("accepted reserved features")
		}
	}
	if err := r.RegisterMorphMaterial("paint", tintFragment, "TINT"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"SKINNED", "MORPHED"} {
		if _, err := r.CreateMaterial(&gfx.MaterialDesc{Shader: "paint", Features: []string{key}}); err == nil {
			t.Fatal("accepted", key)
		}
	}
	k := materialKey("paint", 7, hdrFormat)
	before, err := r.cache.Get(k)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ReloadShader("paint", tintFragment+"\n#ifdef MORPHED\nBAD\n#endif\n"); err == nil {
		t.Fatal("accepted broken morph path")
	}
	if after, ok := r.cache.Lookup(k); !ok || after != before {
		t.Fatal("failed reload lost prior pipeline")
	}
}
