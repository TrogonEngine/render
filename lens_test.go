package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

func TestLensHistory(t *testing.T) {
	v := gfx.View{View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 2, .1)}
	v.Lens = gfx.LensEffects{MotionBlur: 2, MaxMotionPixels: 100, SamplePairs: 99,
		Origin: [3]float64{1e10, 0, 0}, FocusDistance: 3, DefocusPixels: 25}
	var h lensHistory
	width := float32(96)
	draw := func(frame uint64, moving bool) gpuFrame {
		t.Helper()
		f := gpuFrame{InvProj: v.Proj.Inv(), OutputSize: mgl32.Vec4{width, 48}}
		h.fill(&f, &v, frame)
		if (f.Shutter[0] > 0) != moving {
			t.Fatalf("unexpected motion at frame %d: %v", frame, f.Shutter)
		}
		return f
	}
	draw(1, false)
	v.Lens.Origin[0] += .25
	f := draw(2, true)
	if f.Shutter != (mgl32.Vec4{1, 64, 0, 8}) || f.Focus[1] != 12 {
		t.Fatal("unbounded lens", f.Shutter, f.Focus)
	}
	point := mgl32.Vec4{0, 0, -4, 1}
	prev := f.PreviousClip.Mul4x1(v.Proj.Mul4x1(point))
	point[0] += .25
	if !prev.ApproxEqualThreshold(v.Proj.Mul4x1(point), 1e-5) {
		t.Fatal("lost sub-metre origin translation", prev)
	}
	draw(3, false)
	v.View = mgl32.Translate3D(-1, 0, 0)
	draw(4, true)
	v.Lens.Cut = true
	v.View = mgl32.Ident4()
	draw(5, false)
	v.Lens.Cut = false
	v.Lens.Origin[0]++
	draw(7, false)
	width++
	v.Lens.Origin[0]++
	draw(8, false)
	v.Lens.MotionBlur = 0
	draw(9, false)
	v.Lens.MotionBlur = .5
	v.Lens.Origin[0]++
	draw(10, false)
	v.Proj = gfx.PerspectiveReverseZ(.9, 2, .1)
	v.Lens.Origin[0]++
	draw(11, false)
}

// Two colours on the same plane isolate the filter from changes in
// geometry. Shift the absolute origin to simulate a moving camera while
// preserving pixel-identical input for comparisons.
func TestLensImage(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{ShadowSize: 64, ProbeSize: 16, TargetBucket: 32})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	m := cube()
	m.Vertices = append(m.Vertices, 1, 1, 0, 0, 0, 1)
	m.Indices = append(m.Indices, 1, 3, 2)
	mesh, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 97, 63
	p := packet([]gfx.MeshID{mesh}, 2)
	// Unlit surfaces have constant colour all the way to the bucket edges.
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Pipelines().Prewarm(LitKey(hdrFormat, LitUnlit)); err != nil {
		t.Fatal(err)
	}
	p.Environment = gfx.Environment{NoAO: true, NoBloom: true, NoContactShadows: true}
	v := &p.Views[0]
	v.Width, v.Height, v.Proj = w, h, gfx.PerspectiveReverseZ(1, float32(w)/h, .1)
	for i := range p.Instances {
		p.Instances[i].Material = mat
		p.Instances[i].Transform = mgl32.Translate3D(float32(i-1)*4, -2, -2).Mul4(mgl32.Scale3D(4, 4, 4))
	}
	p.Instances[1].Color = mgl32.Vec4{.005, .005, .005, 1}
	draw := func() []byte {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		pix := make([]byte, w*h*4)
		if err := r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		if r.Stats().Shaders.ErrorDraws != 0 {
			t.Fatal("shader substitution")
		}
		return pix
	}
	base := draw()
	idx := 4 * ((h/2)*w + w/2 + 1)
	if int(base[idx-16])-int(base[idx]) < 90 {
		t.Fatal("test plane has no edge")
	}
	v.Lens.MotionBlur = 1
	if !bytes.Equal(base, draw()) {
		t.Fatal("motion on first frame")
	}
	v.Lens.Origin[0] += .5
	moved := draw()
	if moved[idx] <= base[idx]+10 || moved[0] != base[0] || moved[(w-1)*4] != base[(w-1)*4] {
		t.Fatal("expected a softened edge with intact margins", base[idx], moved[idx])
	}
	if !bytes.Equal(base, draw()) {
		t.Fatal("trail after camera stopped")
	}
	v.Lens.MotionStart = 3
	v.Lens.Origin[0] += .5
	if !bytes.Equal(base, draw()) {
		t.Fatal("protected subject blurred")
	}
	v.Lens = gfx.LensEffects{FocusDistance: 2, DefocusPixels: 8}
	if !bytes.Equal(base, draw()) {
		t.Fatal("focal plane blurred")
	}
	v.Lens.FocusDistance = 1
	if draw()[idx] <= base[idx]+10 {
		t.Fatal("missing defocus")
	}
	v.Lens = gfx.LensEffects{Vignette: .6}
	if graded := draw(); graded[0] >= base[0] || graded[idx] != base[idx] {
		t.Fatal("vignette must darken corners and preserve centre")
	}
	v.Lens = gfx.LensEffects{}
	if !bytes.Equal(base, draw()) {
		t.Fatal("toggle failed to restore original")
	}

	// Place the right surface at twice the distance. A horizontal streak
	// must stop at the depth break even though the two colours touch.
	p.Instances[1].Transform = mgl32.Translate3D(0, -4, -4).Mul4(mgl32.Scale3D(8, 8, 8))
	v.Lens = gfx.LensEffects{MotionBlur: 1, MaxMotionPixels: 8}
	split := draw()
	v.Lens.Origin[0] += 1
	if got := draw(); got[idx] != split[idx] || got[idx-16] != split[idx-16] {
		t.Fatal("motion crossed a depth discontinuity")
	}
}
