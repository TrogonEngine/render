package render

import (
	"bytes"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestAirNoise(t *testing.T) {
	data := blueNoise()
	if !bytes.Equal(data, blueNoise()) {
		t.Fatal("nondeterministic ranks")
	}
	var counts [256]int
	for _, v := range data {
		counts[v]++
	}
	for _, n := range counts {
		if n != noiseSize*noiseSize/256 {
			t.Fatal("biased jitter", n)
		}
	}
	// Check that the low-frequency energy of the rank tile is well below
	// the expected white noise level of one unit of power per frequency.
	power := 0.
	for y := -2; y <= 2; y++ {
		for x := -2; x <= 2; x++ {
			var real, imag float64
			for i, b := range data {
				sn, cs := math.Sincos(2 * math.Pi * float64(x*(i%noiseSize)+y*(i/noiseSize)) / noiseSize)
				real += (float64(b) - 127.5) * cs
				imag += (float64(b) - 127.5) * sn
			}
			power += real*real + imag*imag
		}
	}
	if power/(24*float64(len(data))*5461.25) > .1 {
		t.Fatal("excess low frequency energy", power)
	}
}

func TestAirHistoryReprojection(t *testing.T) {
	v := gfx.View{View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 2, .1)}
	v.Lens.Origin[0] = 1e10
	var h airFilter
	f := gpuFrame{InvProj: v.Proj.Inv(), Viewport: mgl32.Vec4{97, 63}}
	step := func(frame uint64, valid, submitted bool) {
		t.Helper()
		h.fill(&f, &v, frame)
		if (f.AirFilter[0] > 0) != valid || f.AirFilter[2] != 1 {
			t.Fatal(frame, f.AirFilter)
		}
		h.encoded = true
		h.finish(submitted)
	}
	step(1, false, true)
	v.Lens.Origin[0] += .25
	step(2, true, true)
	point := mgl32.Vec4{0, 0, -4, 1}
	old := f.PreviousClip.Mul4x1(v.Proj.Mul4x1(point))
	point[0] += .25
	if !old.ApproxEqualThreshold(v.Proj.Mul4x1(point), 1e-5) {
		t.Fatal("lost sub-metre origin movement", old)
	}
	v.Lens.Cut = true
	step(3, false, true)
	v.Lens.Cut = false
	step(4, true, false)
	step(5, false, true)
	step(7, false, true)
	f.Viewport[0]++
	step(8, false, true)
	v.Lens.Origin[2] = 100
	step(9, false, true)
	f.FogColor[3] = .2
	step(10, false, true)
	v.Target = gfx.TargetSurface
	step(11, false, true)
	v.Proj = gfx.PerspectiveReverseZ(.9, 2, .1)
	step(12, false, true)
	step(13, true, true)
}

func TestAirFilterTargets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{TemporalAtmosphere: true})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Environment.HalfResolutionAtmosphere = true
	p.Views[0].Width, p.Views[0].Height = 97, 63
	draw := func() *airFilter {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		return r.views[0].volume.filter
	}
	if draw() != nil {
		t.Fatal("allocated history without atmosphere")
	}
	p.Environment.Fog = gfx.VolumetricFog{Density: .1}
	h := draw()
	if h == nil || h.write != 1 || h.last.camera.frame == 0 || r.frame.AirFilter[0] != 0 {
		t.Fatal("missing first filter pass")
	}
	draw()
	if h.write != 0 || r.frame.AirFilter[0] == 0 || h.frames[0].color == h.frames[1].color || h.frames[0].depth == h.frames[1].depth {
		t.Fatal("missing history buffers")
	}
	before := dev.Counts().Creates
	draw()
	draw()
	if before != dev.Counts().Creates {
		t.Fatal("reallocated filter on warm frames")
	}
	p.Environment.HalfResolutionAtmosphere = false
	draw()
	if h.last.camera.frame != 0 || r.frame.AirFilter[2] != 0 {
		t.Fatal("inline fog retained history")
	}
	p.Environment.HalfResolutionAtmosphere = true
	if draw() != h || r.frame.AirFilter[0] != 0 {
		t.Fatal("failed to reuse after reset")
	}
	p.Views[0].Width = 551
	if draw() == h || r.frame.AirFilter[0] != 0 {
		t.Fatal("old history survived resize")
	}
	p.Views = append(p.Views, p.Views[0])
	if draw() == r.views[1].volume.filter || r.frame.AirFilter[0] != 0 {
		t.Fatal("shared history across views")
	}
}

// With fully opaque blue fog behind a close red triangle, the sky and
// triangle must remain pure when the foreground appears and disappears.
func TestAirFilterImage(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := New(dev, Config{TemporalAtmosphere: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true, ShadowSize: 64, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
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
	p := packet([]gfx.MeshID{mesh}, 1)
	p.Environment = gfx.Environment{HalfResolutionAtmosphere: true, NoBloom: true, NoAO: true, NoContactShadows: true, Fog: gfx.VolumetricFog{Start: 4, Distance: 50, Density: 1, Color: mgl32.Vec3{0, 0, 1}}}
	p.Instances[0].Material = mat
	p.Instances[0].Color = mgl32.Vec4{1, 0, 0, 1}
	p.Views[0].Width, p.Views[0].Height = 65, 33
	p.Views[0].Clear = gfx.Color{G: 1, A: 1}
	for i, x := range []float32{8, -.5, 8, -.5} {
		p.Frame++
		p.Instances[0].Transform = mgl32.Translate3D(x, -.5, -2)
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if i > 0 && r.frame.AirFilter[0] == 0 {
			t.Fatal("history inactive")
		}
		pix := make([]byte, 65*33*4)
		if err := r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		for _, q := range []int{18*65 + 28, 19*65 + 29, 32*65 + 64} {
			rgb := pix[4*q : 4*q+3]
			front := x < 0 && q != 32*65+64
			if rgb[1] > 2 || (front && (rgb[0] < 180 || rgb[2] > 2)) || (!front && (rgb[2] < 180 || rgb[0] > 2)) {
				t.Fatalf("frame %d pixel %d: %v", i, q, rgb)
			}
		}
	}
}
