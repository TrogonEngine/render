package render

import (
	"bytes"
	"encoding/binary"
	"image"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestTemporalCamera(t *testing.T) {
	v := gfx.View{View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 2, .1)}
	v.Lens.Origin[0] = 1e10
	var h temporalTargets
	size := mgl32.Vec4{128, 64, 1. / 128, 1. / 64}
	step := func(frame uint64, active, submitted bool) gpuFrame {
		t.Helper()
		f := gpuFrame{Proj: v.Proj, ViewProj: v.Proj.Mul4(v.View), InvProj: v.Proj.Inv(), InvViewProj: v.Proj.Mul4(v.View).Inv(), OutputSize: size}
		h.fill(&f, &v, frame, false)
		if (f.TemporalWeight > 0) != active || (f.TemporalJitter != (mgl32.Vec4{})) != active {
			t.Fatal(frame, f.TemporalJitter, f.TemporalWeight)
		}
		for _, m := range []mgl32.Mat4{f.ViewProj.Mul4(f.InvViewProj), f.Proj.Mul4(f.InvProj)} {
			for _, delta := range m.Sub(mgl32.Ident4()) {
				if !(mgl32.Abs(delta) < 1e-5) {
					t.Fatal("unprojection disagrees with jittered camera", frame, m)
				}
			}
		}
		h.encoded = true
		h.finish(frame, submitted)
		return f
	}
	step(1, false, true)
	v.Lens.Origin[0] += .25
	var sum, prev mgl32.Vec2
	for i := uint64(2); i <= 9; i++ {
		f := step(i, true, true)
		if i == 2 {
			point := mgl32.Vec4{0, 0, -4, 1}
			old := f.TemporalClip.Mul4x1(v.Proj.Mul4x1(point))
			point[0] += .25
			if !old.ApproxEqualThreshold(v.Proj.Mul4x1(point), 1e-5) {
				t.Fatal("origin movement", old)
			}
		}
		j := f.TemporalJitter
		if prev != (mgl32.Vec2{j[2], j[3]}) {
			t.Fatal("previous jitter", prev, j)
		}
		prev = mgl32.Vec2{j[0], j[1]}
		sum = sum.Add(prev)
	}
	if sum != (mgl32.Vec2{}) {
		t.Fatal("camera drift", sum)
	}
	step(10, true, false)
	step(11, false, true)
	step(13, false, true)
	v.Lens.Cut = true
	step(14, false, true)
	v.Lens.Cut = false
	step(15, true, true)
	v.Target = gfx.TargetSurface
	step(16, false, true)
	size[0]++
	step(17, false, true)
	v.Proj = gfx.PerspectiveReverseZ(.9, 2, .1)
	step(18, false, true)
	v.Lens.Origin[2] += 100
	step(19, false, true)
	v.View = mgl32.HomogRotate3DZ(2)
	step(20, false, true)
}

func TestTemporalTargets(t *testing.T) {
	if got, err := resolveAA(AATemporal4x, "High", gfx.BackendSoftware); err != nil || got != AATemporal {
		t.Fatal(got, err)
	}
	r, dev := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal, TargetBucket: 32})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Views[0].Width, p.Views[0].Height = 97, 63
	p.Views = append(p.Views, p.Views[0])
	draw := func() {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	h := &r.views[0].taa
	if h.write != 1 || h.frames[0].color == 0 || h.frames[0].color == h.frames[1].color || h.frames[0].color == r.views[1].taa.frames[0].color {
		t.Fatal("missing independent view histories")
	}
	draw()
	draw()
	before := dev.Counts().Creates
	draw()
	draw()
	if dev.Counts().Creates != before || r.frame.TemporalWeight == 0 {
		t.Fatal("unstable warm frames")
	}
	p.Views[1].Width++
	draw()
	if r.frame.TemporalWeight != 0 || h.last.age == 0 {
		t.Fatal("resize did not reset only the resized view")
	}
	if err := r.SetAntiAliasing(AAOff); err != nil {
		t.Fatal(err)
	}
	if *h != (temporalTargets{}) {
		t.Fatal("stale history after disabling temporal AA")
	}
}

func TestTemporalHUD(t *testing.T) {
	r, dev := newRenderer(t, null.Config{SurfaceWidth: 320, SurfaceHeight: 180}, Config{AntiAliasing: AAQuality})
	defer closeAll(t, r, dev)
	p := packet(nil, 0)
	p.Views[0].Target = gfx.TargetSurface
	overlay := image.NewRGBA(image.Rect(0, 0, 48, 24))
	for _, mode := range []AntiAliasing{AAQuality, AATemporal4x, AATemporal} {
		if err := r.SetAntiAliasing(mode); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(dev.SurfaceFormat()); err != nil {
			t.Fatal(err)
		}
		for i, img := range []*image.RGBA{nil, overlay, overlay, nil, nil} {
			if err := r.SetSurfaceHUD(img, 1); err != nil {
				t.Fatal(err)
			}
			p.Frame++
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if (r.frame.TemporalWeight > 0) != (mode != AAQuality && i > 0) {
				t.Fatal("stale or missing history", mode, i)
			}
			if (r.Stats().SceneSamples == 4) != (mode != AATemporal) {
				t.Fatal("sample count", mode, r.Stats().SceneSamples)
			}
		}
		if mode != AAQuality {
			for _, f := range r.views[0].taa.frames {
				if f.plain == 0 || f.hud == 0 || f.plain == f.hud {
					t.Fatal("missing separate HUD bindings", mode)
				}
			}
		}
	}
}

func TestTemporalImage(t *testing.T) {
	sideBySide(t)
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	r, err := New(dev, Config{AntiAliasing: AATemporal, ShadowSize: 64, ProbeSize: 16, TargetBucket: 32, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	desc := defaultMaterialDesc()
	desc.Features = []string{"UNLIT"}
	mat, err := r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	const w, h = 97, 63
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Instances[0].Material = mat
	p.Instances[0].Transform = mgl32.Translate3D(-1.15, -.78, -2).Mul4(mgl32.Scale3D(2.3, 1.55, 1))
	p.Views[0].Width, p.Views[0].Height = w, h
	p.Views[0].Proj = gfx.PerspectiveReverseZ(1, float32(w)/h, .1)
	p.Environment = gfx.Environment{NoAO: true, NoBloom: true, NoContactShadows: true}
	draw := func() []byte {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		img := make([]byte, w*h*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	ids := func() []byte {
		t.Helper()
		b, err := r.ReadIDs(p)
		if err != nil {
			t.Fatal(err)
		}
		return b.Pixels
	}
	first := draw()
	if _, ok, err := r.InterpolateView(0); err != nil || ok {
		t.Fatal("interpolation on first frame", err)
	}
	stable := ids()
	var img []byte
	for range 8 {
		img = draw()
		if !bytes.Equal(stable, ids()) {
			t.Fatal("jittered picking")
		}
	}
	const inside = 4 * (42*w + 29)
	dark, lit := int(first[0]), int(first[inside])
	if lit-dark < 150 || img[inside] != first[inside] || img[0] != first[0] {
		t.Fatal("changed flat interiors", lit, dark, img[inside], img[0])
	}
	partial := 0
	for i := 0; i < len(img); i += 4 {
		if int(img[i]) > dark+3 && int(img[i]) < lit-3 {
			partial++
		}
	}
	t.Log("partial pixels", partial)
	if partial < 45 || bytes.Equal(first, img) {
		t.Fatal("missing accumulated subpixel coverage")
	}
	// A straight edge between pixel centres cannot be located from one
	// binary sample. Compare its reconstructed linear coverage with the
	// projected triangle, away from the corners and the diagonal.
	left := float64(w)*.5 - 1.15*float64(p.Views[0].Proj[0])*w/4
	x := int(left)
	coverage := 1 - (left - float64(x))
	linear := func(v byte) float64 {
		s := float64(v) / 255
		if s <= .04045 {
			return s / 12.92
		}
		return math.Pow((s+.055)/1.055, 2.4)
	}
	edgeError := func(pixels []byte) float64 {
		var total float64
		for y := 20; y < 46; y++ {
			v := linear(pixels[4*(y*w+x)])
			got := (v - linear(first[0])) / (linear(first[inside]) - linear(first[0]))
			total += math.Abs(got - coverage)
		}
		return total / 26
	}
	baseline, filtered := edgeError(first), edgeError(img)
	t.Logf("straight edge mean absolute coverage error %.3f -> %.3f", baseline, filtered)
	if filtered >= baseline*.5 {
		t.Fatal("temporal coverage failed to improve on a centred spatial sample")
	}

	p.Views[0].Lens.Cut = true
	if !bytes.Equal(first, draw()) {
		t.Fatal("camera cut retained history")
	}
	if _, ok, err := r.InterpolateView(0); err != nil || ok {
		t.Fatal("interpolation across camera cut", err)
	}
	p.Views[0].Lens.Cut = false
	draw()
	// Pan the camera by exactly six pixels at the depth of the triangle.
	// The vacated strip must clear even with motion blur disabled.
	p.Views[0].View = mgl32.Translate3D(24/(w*p.Views[0].Proj[0]), 0, 0)
	img = draw()
	if r.frame.TemporalWeight == 0 {
		t.Fatal("camera pan reset history")
	}
	for y := 20; y < 46; y++ {
		for dx := 0; dx < 5; dx++ {
			i := 4 * (y*w + x + dx)
			if !bytes.Equal(img[i:i+4], first[:4]) {
				t.Fatal("pan left a trail", x+dx, y)
			}
		}
	}
	p.Instances[0].Color = mgl32.Vec4{0, 1, 0, 1}
	img = draw()
	if int(img[inside]) > dark+3 || int(img[inside+1]) < lit-3 {
		t.Fatal("stale surface colour", img[inside:inside+4])
	}
	p.Instances[0].Transform = mgl32.Translate3D(8, 0, -2)
	img = draw()
	for i := 0; i < len(img); i += 4 {
		if !bytes.Equal(img[i:i+4], first[:4]) {
			t.Fatal("trail after disocclusion", i, img[i:i+4])
		}
	}

	// A moving part travels 1/8 of the NDC width unit horizontally.
	// Motion is measured independently of camera jitter and packet order.
	if r.views[0].taa.velocity != 0 {
		t.Fatal("allocated motion target for untracked geometry")
	}
	p.Views[0].View = mgl32.Ident4()
	p.Instances[0].MotionID = 13
	p.Instances[0].Transform = mgl32.Translate3D(-1.15, -.78, -2).Mul4(mgl32.Scale3D(2.3, 1.55, 1))
	draw()
	p.Instances[0].Transform[12] += .25 / p.Views[0].Proj[0]
	draw()
	velocity := make([]byte, w*h*8)
	if err := dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, velocity); err != nil {
		t.Fatal(err)
	}
	// Half precision -0.125, 0, 0.05 and 1. Allow rounding and subnormal residuals on the zero axis.
	off := 8 * (42*w + 35)
	dx := binary.LittleEndian.Uint16(velocity[off:])
	dy := binary.LittleEndian.Uint16(velocity[off+2:]) & 0x7fff
	z := binary.LittleEndian.Uint16(velocity[off+4:])
	valid := binary.LittleEndian.Uint16(velocity[off+6:])
	if dx < 0xafff || dx > 0xb001 || dy > 0x0400 || z < 0x2a65 || z > 0x2a67 || valid != 0x3c00 || binary.LittleEndian.Uint64(velocity) != 0 {
		t.Fatalf("motion target %04x %04x %04x %04x", dx, dy, z, valid)
	}

	before := r.Stats().Frames
	id, ok, err := r.InterpolateView(0)
	if err != nil || !ok {
		t.Fatal("interpolation", err)
	}
	mid := make([]byte, w*h*4)
	if err := gfx.ReadPixelsRegion(dev, id, gfx.FormatRGBA8Unorm, w, h, mid); err != nil {
		t.Fatal(err)
	}
	if mid[inside+1] < 150 || mid[0] != first[0] {
		t.Fatal("wrong midpoint colour", mid[inside:inside+4])
	}
	if again, ok, err := r.InterpolateView(0); err != nil || !ok || id != again || r.Stats().Frames != before {
		t.Fatal("interpolation advanced history", err)
	}
}
