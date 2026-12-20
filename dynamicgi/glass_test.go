package dynamicgi

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Viewed down -Z, the ray crosses one unit of outer glass, one unit of
// inner glass, one of outer glass again, then air and a white emitter.
func nestedGlass() (gfx.FramePacket, Sources) {
	p, src := sheetScene()
	src.Specular = true
	src.Absorption = map[gfx.MaterialID]vec{1: {math.Ln2, 0, 0}, 3: {0, math.Ln2, 0}}
	for id, ior := range map[gfx.MaterialID]float32{1: 1.5, 3: 1.25} {
		src.Materials[id] = &gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{GlassIOR: ior, BaseColor: mgl32.Vec4{1, 1, 1, 1}}}
	}
	p.Instances = nil
	for i, id := range []gfx.MaterialID{1, 3, 3, 1, 2} {
		in := probeSheet(id, 0)
		x := float32(24)
		if i == 2 || i == 3 {
			x = -x
		} // reverse winding on the exit planes
		in.Transform = mgl32.Translate3D(-x/2, -12, -.5-float32(i)).Mul4(mgl32.Scale3D(x, 24, 1))
		p.Instances = append(p.Instances, in)
	}
	return p, src
}

func TestNestedGlass(t *testing.T) {
	p, src := nestedGlass()
	s := sceneForTest(t, 5)
	if err := s.prepare(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	check := func(dir, want vec) {
		t.Helper()
		// Seed 1 transmits on all four interfaces.
		got := s.trace(vec{}, dir, 1)
		if !got.ApproxEqualThreshold(want, 1e-5) {
			t.Fatalf("ray %v got %v, want %v", dir, got, want)
		}
	}
	check(vec{0, 0, -1}, vec{.25, .5, 1})
	// In parallel slabs Snell's law keeps n*sin(theta) constant. An
	// incorrect air assumption on either inner face changes these lengths.
	outer := 2 / math.Sqrt(1-math.Pow(.6/1.5, 2))
	inner := 1 / math.Sqrt(1-math.Pow(.6/1.25, 2))
	check(vec{.6, 0, -.8}, vec{float32(math.Exp2(-outer)), float32(math.Exp2(-inner)), 1})
	// Move the back of the outer slab half a unit. Absorption follows
	// actual geometry even when material identities and handles are fixed.
	p.Instances[3].Transform[14] -= .5
	if err := s.prepare(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	check(vec{0, 0, -1}, vec{float32(math.Exp2(-2.5)), .5, 1})
}

func TestInsideGlassReflection(t *testing.T) {
	p, src := nestedGlass()
	p.Instances = []gfx.Instance{p.Instances[0], p.Instances[4]}
	s := sceneForTest(t, 2)
	if err := s.prepare(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	// First hit is an exit from glass. Internal reflection must preserve
	// absorption over the return path as well as the incident segment.
	dir := vec{.8, 0, .6}
	got := s.trace(vec{0, 0, -.65}, dir, 1)
	want := vec{float32(math.Exp2(-(.15 + 4) / .6)), 1, 1}
	if !got.ApproxEqualThreshold(want, 1e-5) {
		t.Fatalf("internal reflection got %v, want %v", got, want)
	}
	// The same incident angle permits transmission into a denser
	// surrounding liquid despite being beyond the critical angle for air.
	glass := surfaceHit{ior: 1.5}
	_, bounce := glass.scatter(dir, vec{0, 0, -1}, 1.5, 1.4, 1)
	if !bounce.transmits || math.Abs(float64(bounce.axis[0])-.8*1.5/1.4) > 1e-6 {
		t.Fatal(bounce)
	}
}

func TestGlassAbsorptionValidation(t *testing.T) {
	p, src := nestedGlass()
	s := sceneForTest(t, 5)
	if err := s.prepare(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	for _, v := range []vec{{-1, 0, 0}, {0, float32(math.Inf(1)), 0}, {0, 0, float32(math.NaN())}} {
		src.Absorption[1] = v
		if err := s.prepare(&p, src, 3); err == nil {
			t.Fatal("accepted absorption", v)
		}
	}
	delete(src.Absorption, 1)
	src.Absorption[2] = vec{1, 0, 0}
	if err := s.prepare(&p, src, 3); err == nil {
		t.Fatal("accepted absorption for opaque emitter")
	}
}

func TestVulkanNestedGlass(t *testing.T) {
	p, src := nestedGlass()
	cpu, gpu := sceneForTest(t, 5), sceneForTest(t, 5)
	dev, out := probeTreeTarget(t, gpu)
	check := func(stage string, wantDispatch bool) vec {
		t.Helper()
		if left, err := cpu.Update(&p, src, 3); err != nil || left != 0 {
			t.Fatal(stage, left, err)
		}
		if left, idx, err := gpu.Compute(dev, out, &p, src, 3, false); err != nil || left != 0 || (idx != 0) != wantDispatch {
			t.Fatal(stage, left, idx, err)
		}
		checkProbeTreeSH(t, stage, dev, out, cpu.Volume().SH)
		return cpu.Volume().SH[0][0]
	}
	before := check("nested", true)
	check("stable", false)
	src.Absorption[1] = vec{0, 0, math.Ln2}
	after := check("changed absorption", true)
	if !(before[0] < before[1] && before[1] < before[2] && after[0] > after[1] && after[1] > after[2]) {
		t.Fatal("channel attenuation", before, after)
	}
	check("stable again", false)
}
