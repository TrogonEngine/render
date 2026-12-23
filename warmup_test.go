package render

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestPrewarmFrame(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 4}, Config{})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Views[0].Target = gfx.TargetSurface
	if r.PrewarmFrame(p) == nil || r.last != 0 {
		t.Fatal("accepted a visible warmup")
	}
	p.Views[0].Target = gfx.TargetOffscreen
	if err := r.PrewarmFrame(p); err != nil {
		t.Fatal(err)
	}
	if r.last == 0 || dev.Completed() < r.last {
		t.Fatal("returned before GPU completion")
	}
}

func TestPrewarmSkinnedInstances(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{NoBackgroundPrewarm: true, AntiAliasing: AATemporal})
	defer closeAll(t, r, dev)
	data := cube()
	rigid, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	data.Skin = make([]gfx.Influence, 3)
	for i := range data.Skin {
		data.Skin[i].Weights[0] = 1
	}
	skin, err := r.CreateMesh(data)
	if err != nil {
		t.Fatal(err)
	}
	desc := defaultMaterialDesc()
	desc.Surface = &gfx.SurfaceGraph{Detail: .2}
	id, err := r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	mat, _ := r.material(id)
	msh, _ := r.meshes.Get(meshHandle(skin))
	lit := r.materialShape(msh, mat.lit, batch{})
	if err := r.PrewarmSkinnedInstances([]gfx.Instance{{Mesh: rigid, Material: id}}); err != nil {
		t.Fatal(err)
	}
	if _, ready := r.cache.peek(lit); ready {
		t.Fatal("rigid geometry triggered skinned compilation")
	}
	in := gfx.Instance{Mesh: skin, Material: id}
	if err := r.PrewarmSkinnedInstances([]gfx.Instance{in, in, {Mesh: skin}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []gfx.PipelineKey{lit, r.materialShape(msh, mat.capture, batch{}), r.skinKey(r.defMat.lit), r.skinKey(motionKey()), r.skinKey(mat.depthKey(true)), r.skinKey(mat.casterKey(false))} {
		for _, k := range []gfx.PipelineKey{key, mirrorKey(key)} {
			if _, ready := r.cache.peek(k); !ready {
				t.Fatal("missing skinning variant", k)
			}
		}
	}
	if err := r.PrewarmSkinnedInstances([]gfx.Instance{{Mesh: skin, Material: ^gfx.MaterialID(0)}}); err == nil {
		t.Fatal("accepted absent material")
	}
}
