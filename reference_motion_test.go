package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestReferenceDeformedSurface(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{DisableRayTracing: true})
	defer closeAll(t, r, d)
	m := motionTriangle(true)
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	_, packed, err := packMorphs(m, 3)
	if err != nil {
		t.Fatal(err)
	}
	r.rt.meshes = map[gfx.MeshID]*rtMesh{id: {deform: newRTDeform(m, packed, nil), parts: []rtPart{{corners: []uint32{2, 0, 1}}}}}
	v := gfx.View{View: mgl32.Ident4(), Proj: mgl32.Ident4()}
	prev := &gfx.FramePacket{Views: []gfx.View{v}}
	pal, joints := prev.AddPalette(1)
	joints[0] = mgl32.Translate3D(.125, .25, 0)
	in := gfx.Instance{Mesh: id, MotionID: 42, Palette: pal, Transform: mgl32.Ident4()}
	prev.Instances = []gfx.Instance{in}
	prev.Instances[0].Morphs = prev.AddMorphs([]float32{.25})
	// Current pose has returned to rest. The previous hit has barycentrics
	// (.25,.5,.25) in the BLAS corner order, followed by morph and skin.
	prev.Instances[0].Transform = mgl32.Translate3D(-.125, 0, 0)
	now := []gfx.Instance{in}
	s := r.previousSurfaces(prev, now, v)
	got := s[0].vector(mgl32.Vec3{}, 0, .5, .25, 8, 8, 27)
	if !got.ApproxEqualThreshold(mgl32.Vec2{2.5, -1.5}, 1e-4) {
		t.Fatal("previous projected hit", got)
	}
	v.Lens.Cut = true
	if r.previousSurfaces(prev, now, v) != nil {
		t.Fatal("motion across cut")
	}
}

func TestVulkanReferenceAnimatedMotion(t *testing.T) {
	checkReferenceAnimatedMotion(t, gfx.BackendVulkan)
}
func TestDX12ReferenceAnimatedMotion(t *testing.T) { checkReferenceAnimatedMotion(t, gfx.BackendDX12) }
func TestMetalReferenceAnimatedMotion(t *testing.T) {
	checkReferenceAnimatedMotion(t, gfx.BackendMetal)
}

func checkReferenceAnimatedMotion(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	mesh := solid()
	n := len(mesh.Vertices) / mesh.Format.Floats()
	mesh.Skin = make([]gfx.Influence, n)
	var target gfx.MorphTarget
	for i := range n {
		mesh.Skin[i].Weights[0] = 1
		target.Vertices = append(target.Vertices, uint32(i))
		target.Position = append(target.Position, [3]float32{1, 0, 0})
	}
	mesh.Morphs = []gfx.MorphTarget{target}
	p := s.p
	palette, j := p.AddPalette(1)
	j[0] = mgl32.Ident4()
	p.Instances = []gfx.Instance{{Mesh: s.mesh(mesh), MotionID: 9, Transform: mgl32.Translate3D(-.5, -.5, -3), Color: mgl32.Vec4{1, 1, 1, 1}, Palette: palette}}
	prev := *p
	prev.Joints = []mgl32.Mat4{mgl32.Translate3D(.1, 0, 0)}
	prev.Instances = []gfx.Instance{p.Instances[0]}
	prev.Instances[0].Morphs = prev.AddMorphs([]float32{.1})
	frame, err := s.r.TraceReference(t.Context(), p, ReferenceSettings{Previous: &prev, Samples: 1, Bounces: 1})
	if err != nil {
		t.Fatal(err)
	}
	hit := frame.Pixels[24*48+24]
	expected := .2 * p.Views[0].Proj[0] * 24 / 2
	if hit.Object != 1 || mgl32.Abs(hit.Motion[0]-expected) > .01 || mgl32.Abs(hit.Motion[1]) > .01 {
		t.Fatal("motion", hit.Motion, "want", expected, "at", hit.Position)
	}
}
