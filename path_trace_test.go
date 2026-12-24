package render

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// traced settles a view until its lighting is traced and accumulated.
func (s *stage) traced(mode gfx.TracedLight, frames int) []mgl32.Vec3 {
	s.t.Helper()
	for i := 0; ; i++ {
		s.settle(1)
		if s.r.LightTracingActive(0) == mode {
			break
		}
		if i > 600 {
			s.t.Fatalf("lighting is %v, want %v", s.r.LightTracingActive(0), mode)
		}
	}
	return s.settle(frames)
}

// blockError compares two pictures over blocks of pixels, relative to the
// second: the reference is noisy too.
func blockError(a, b []mgl32.Vec3, w, h, block int) (relative float64, sumA, sumB mgl32.Vec3) {
	var gap, sum float64
	for y := 0; y+block <= h; y += block {
		for x := 0; x+block <= w; x += block {
			var p, q mgl32.Vec3
			for j := range block * block {
				i := (y+j/block)*w + x + j%block
				p, q = p.Add(a[i]), q.Add(b[i])
			}
			for c := range 3 {
				gap += math.Abs(float64(p[c] - q[c]))
				sum += math.Abs(float64(q[c]))
			}
			sumA, sumB = sumA.Add(p), sumB.Add(q)
		}
	}
	return gap / sum, sumA, sumB
}

func beauty(t *testing.T, s *stage, c ReferenceSettings) []mgl32.Vec3 {
	t.Helper()
	keep := s.p.Environment.LightTracing
	s.p.Environment.LightTracing = gfx.LightTracing{}
	defer func() { s.p.Environment.LightTracing = keep }()
	c.Scene, c.Centred = true, true
	f, err := s.r.TraceReference(t.Context(), s.p, c)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]mgl32.Vec3, len(f.Pixels))
	for i := range out {
		out[i] = f.Pixels[i].Beauty()
	}
	return out
}

func pathRoom(s *stage) {
	indirectRoom(s)
	p := s.p
	glow := s.surface(gfx.MaterialParams{BaseColor: mgl32.Vec4{.5, .5, .5, 1}, Roughness: .8, Emissive: mgl32.Vec3{1.2, .9, .3}})
	metal := s.surface(gfx.MaterialParams{BaseColor: mgl32.Vec4{.9, .7, .4, 1}, Metallic: 1, Roughness: .3})
	cube := p.Instances[0].Mesh
	p.Instances = append(p.Instances,
		gfx.Instance{Mesh: cube, Material: glow, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(-1.2, .8, -5.5).Mul4(mgl32.Scale3D(.5, .5, .5))},
		gfx.Instance{Mesh: s.mesh(testscene.SphereMesh(48, 24)), Material: metal, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(1, -1.2, -4.6).Mul4(mgl32.Scale3D(.75, .75, .75))})
}

func checkPathReference(t *testing.T, s *stage, native bool) {
	t.Helper()
	p := s.p
	p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Bounces: 5, History: 1024}
	got := s.traced(gfx.TracedFull, 500)
	if s.r.HardwareRayQueriesActive() != native {
		t.Fatal("native rays", s.r.HardwareRayQueriesActive())
	}
	// Bounces counts the visible surface in a reference.
	want := beauty(t, s, ReferenceSettings{Samples: 512, Bounces: 6, Seed: 3})
	gap, a, b := blockError(got, want, s.w, s.h, 5)
	t.Logf("sum %v, reference %v, relative error %.4f", a, b, gap)
	for c := range 3 {
		if math.Abs(float64(a[c]/b[c]-1)) > .02 {
			t.Errorf("channel %d: %.1f, reference %.1f", c, a[c], b[c])
		}
	}
	if gap > .05 {
		t.Errorf("relative error %.4f", gap)
	}
}

// The mode converges to the reference: lamp light, bounces, an emissive
// block and a metal sphere.
func TestPathReference(t *testing.T) {
	s := newIndirectStage(t, 120, 90, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	pathRoom(s)
	checkPathReference(t, s, false)
}

// manyLamps puts small lamps of several kinds, sizes and strengths between
// blocks that hide most of them from any one place.
func manyLamps(s *stage, n int) {
	p := s.p
	cube := s.mesh(testscene.CubeMesh())
	rough := s.surface(gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .85})
	box := func(center, half mgl32.Vec3, shade float32) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Material: rough, Color: mgl32.Vec4{shade, shade, shade, 1},
			Transform: mgl32.Translate3D(center[0], center[1], center[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	}
	box(mgl32.Vec3{0, -2.1, -6}, mgl32.Vec3{6, .1, 6}, .7)
	box(mgl32.Vec3{0, 0, -11}, mgl32.Vec3{6, 3, .1}, .6)
	for i := range 7 {
		x := float32(i-3) * 1.4
		box(mgl32.Vec3{x, -1.3, -5.5 + .8*float32(i%3)}, mgl32.Vec3{.12, .8, .5}, .5)
	}
	p.Environment.RayTracing = true
	p.Environment.Intensity = .00001
	p.Environment.Exposure = 1
	for i := range n {
		f := float32(i)
		frac := func(k float32) float32 { return f*k - float32(math.Floor(float64(f*k))) }
		l := gfx.Light{Position: mgl32.Vec3{-5 + 10*frac(.618034), -1.2 + 1.5*frac(.754878), -9 + 7*frac(.569840)},
			Color: mgl32.Vec3{.4 + .6*frac(.31), .4 + .6*frac(.47), .4 + .6*frac(.83)}, Intensity: .02 + .25*frac(.137)*frac(.137), Range: 3 + 3*frac(.21), Shadows: i%9 != 0}
		switch i % 5 {
		case 1:
			l.Type, l.Direction, l.Inner, l.Outer = gfx.LightSpot, mgl32.Vec3{frac(.71) - .5, -1, frac(.37) - .5}.Normalize(), .4, .7
		case 3:
			l.Type, l.Direction, l.Width, l.Height = gfx.LightRect, mgl32.Vec3{frac(.71) - .5, -.4, 1}.Normalize(), .4, .2
		}
		p.Lights = append(p.Lights, l)
	}
}

func checkReservoirs(t *testing.T, s *stage) {
	t.Helper()
	const lamps = 160
	manyLamps(s, lamps)
	// Every lamp and its shadow at each pixel, without bounces.
	want := beauty(t, s, ReferenceSettings{Samples: 128, Bounces: 1, Seed: 9})
	noise := map[bool]float64{}
	for _, reuse := range []bool{false, true} {
		// Averaged here: the renderer's own history reacts to changes, which
		// a few bright samples can look like. The mean takes long to settle:
		// reused samples stay alike for many frames.
		s.p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedDirect, NoReuse: !reuse, NoFilter: true, History: 1}
		s.traced(gfx.TracedDirect, 30)
		const frames = 3000
		got := make([]mgl32.Vec3, s.w*s.h)
		for i := range frames {
			one := s.settle(1)
			for k := range got {
				got[k] = got[k].Add(one[k].Mul(1. / frames))
			}
			if i%100 == 0 {
				gap, _, _ := blockError(one, want, s.w, s.h, 1)
				noise[reuse] += gap / (frames / 100)
			}
		}
		gap, a, b := blockError(got, want, s.w, s.h, 4)
		t.Logf("reuse %v: sum %v, all lamps %v, relative error %.4f", reuse, a, b, gap)
		for k := range 3 {
			if math.Abs(float64(a[k]/b[k]-1)) > .015 {
				t.Errorf("reuse %v, channel %d: %.1f, all lamps %.1f", reuse, k, a[k], b[k])
			}
		}
		if gap > .04 {
			t.Errorf("reuse %v: relative error %.4f", reuse, gap)
		}
	}
	t.Logf("error of single frames: %.3f with reuse, %.3f without", noise[true], noise[false])
	if noise[true] > .6*noise[false] {
		t.Error("reuse does not reduce noise")
	}
	if n := s.r.path.lights.count; n != lamps {
		t.Errorf("%d lights", n)
	}
}

// Resampled lights add up to all of them, shadows included, and reuse
// makes single frames less noisy without changing that sum.
func TestReservoirMean(t *testing.T) {
	checkReservoirs(t, newIndirectStage(t, 120, 90, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff}))
}

// The alias table draws each light as often as its power asks.
func TestPathAliasTable(t *testing.T) {
	l := pathLights{power: []float64{.05, .4, 0, .3, .25}}
	n := len(l.power)
	l.table = make([]byte, n*pathLightWords*4)
	l.alias(n)
	chance := make([]float64, n)
	for i := range n {
		at := l.table[i*pathLightWords*4:]
		keep := min(1, float64(math.Float32frombits(binary.LittleEndian.Uint32(at))))
		chance[i] += keep / float64(n)
		chance[binary.LittleEndian.Uint32(at[4:])] += (1 - keep) / float64(n)
	}
	for i, p := range l.power {
		if math.Abs(chance[i]-p) > 1e-6 {
			t.Errorf("light %d: %v, want %v", i, chance[i], p)
		}
	}
}

// Glass, the sun and the sky: a ball that bends the light behind it.
func checkPathGlass(t *testing.T, s *stage) {
	t.Helper()
	p := s.p
	p.Environment.RayTracing, p.Environment.Exposure = true, 1
	p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.3, .5, .9}, Horizon: mgl32.Vec3{.7, .8, .9}, Ground: mgl32.Vec3{.2, .2, .2}}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-.5, -1, -.4}.Normalize(), Color: mgl32.Vec3{2, 1.8, 1.5}, Shadows: true}
	cube := s.mesh(testscene.CubeMesh())
	add := func(mesh gfx.MeshID, m gfx.MaterialParams, at, size mgl32.Vec3) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: s.surface(m), Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))})
	}
	add(cube, gfx.MaterialParams{BaseColor: mgl32.Vec4{.7, .6, .5, 1}, Roughness: .8}, mgl32.Vec3{0, -1.6, -6}, mgl32.Vec3{6, .1, 6})
	add(cube, gfx.MaterialParams{BaseColor: mgl32.Vec4{.8, .2, .1, 1}, Roughness: .7}, mgl32.Vec3{1.6, -.7, -7}, mgl32.Vec3{.6, .8, .6})
	add(s.mesh(testscene.SphereMesh(48, 96)), gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .045, GlassIOR: 1.5,
		Absorption: mgl32.Vec3{.1, .02, .05}, Optics: gfx.MaterialOptics{SolidGlass: true}}, mgl32.Vec3{-.3, -.4, -4.5}, mgl32.Vec3{1, 1, 1})
	p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Bounces: 7, History: 1024, NoFilter: true}
	got := s.traced(gfx.TracedFull, 500)
	want := beauty(t, s, ReferenceSettings{Samples: 512, Bounces: 12, Seed: 3})
	gap, a, b := blockError(got, want, s.w, s.h, 5)
	t.Logf("sum %v, reference %v, relative error %.4f", a, b, gap)
	for c := range 3 {
		if math.Abs(float64(a[c]/b[c]-1)) > .02 {
			t.Errorf("channel %d: %.1f, reference %.1f", c, a[c], b[c])
		}
	}
	if gap > .05 {
		t.Errorf("relative error %.4f", gap)
	}
}

func TestPathGlass(t *testing.T) {
	s := newIndirectStage(t, 120, 90, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	s.p.Lights = nil
	checkPathGlass(t, s)
}

// Turning the mode off gives back the raster picture and its memory.
func TestPathToggle(t *testing.T) {
	s := newIndirectStage(t, 96, 64, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	pathRoom(s)
	s.settle(40)
	before, bytes := s.read(), s.r.Stats().Device.Memory[gfx.MemRenderTarget]
	for _, mode := range []gfx.TracedLight{gfx.TracedDirect, gfx.TracedFull} {
		s.p.Environment.LightTracing.Mode = mode
		s.traced(mode, 4)
		if grown := s.r.Stats().Device.Memory[gfx.MemRenderTarget] - bytes; grown < pathBytes(96, 64) {
			t.Errorf("mode %d counts %d bytes, its buffer has %d", mode, grown, pathBytes(96, 64))
		}
		traced := s.read()
		if slices.Equal(traced.Pix, before.Pix) {
			t.Errorf("mode %d changed nothing", mode)
		}
		s.p.Environment.LightTracing.Mode = gfx.TracedLightOff
		s.settle(40)
		if s.r.LightTracingActive(0) != gfx.TracedLightOff {
			t.Error("still active")
		}
		if now := s.r.Stats().Device.Memory[gfx.MemRenderTarget]; now != bytes {
			t.Errorf("mode %d left %d bytes", mode, now-bytes)
		}
		if after := s.read(); !slices.Equal(after.Pix, before.Pix) {
			t.Errorf("mode %d left the raster picture different", mode)
		}
	}
}

// A lamp that goes out must not live on in the history.
func TestPathFollowsLight(t *testing.T) {
	s := newIndirectStage(t, 96, 64, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	pathRoom(s)
	s.p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, History: 256}
	sum := func(px []mgl32.Vec3) (n float64) {
		for _, c := range px {
			n += float64(c[0] + c[1] + c[2])
		}
		return n
	}
	lit := sum(s.traced(gfx.TracedFull, 60))
	for i := range s.p.Lights {
		s.p.Lights[i].Intensity = 0
	}
	soon, end := sum(s.settle(12)), 0.0
	s.p.Views[0].Lens.Cut = true
	s.settle(1)
	s.p.Views[0].Lens.Cut = false
	end = sum(s.settle(120))
	t.Logf("lit %.1f, 12 frames after the lamp %.1f, settled %.1f", lit, soon, end)
	if lit < 1.5*end {
		t.Fatal("the lamp hardly matters here")
	}
	if soon > end+.12*(lit-end) {
		t.Error("the lamp's light lingers")
	}
}

// Views keep their own history and modes the device cannot run stay off.
func TestPathViews(t *testing.T) {
	s := newIndirectStage(t, 96, 64, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	pathRoom(s)
	second := s.p.Views[0]
	second.Width, second.Height = 64, 48
	second.Proj = gfx.PerspectiveReverseZ(1, 64./48, .05)
	flat := second
	flat.Proj = mgl32.Ident4()
	flat.Proj[0], flat.Proj[5], flat.Proj[10], flat.Proj[14] = .3, .3, .01, 1
	s.p.Views = append(s.p.Views, second, flat)
	s.p.Environment.LightTracing.Mode = gfx.TracedFull
	s.traced(gfx.TracedFull, 5)
	if s.r.LightTracingActive(1) != gfx.TracedFull {
		t.Error("the second view is not traced")
	}
	if s.r.LightTracingActive(2) != gfx.TracedLightOff {
		t.Error("an orthographic view is traced")
	}
	if a, b := s.r.views[0].path.buf, s.r.views[1].path.buf; a == b || a == 0 || b == 0 {
		t.Error("views share a history", a, b)
	}
	if s.r.LightTracingActive(9) != gfx.TracedLightOff {
		t.Error("a missing view is active")
	}
}

// Backends without compute keep their raster lighting.
func TestPathUnsupported(t *testing.T) {
	s := newStage(t, 48, 32, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	if s.r.Caps().Backend.DesktopCompute() {
		t.Skip("this backend traces")
	}
	want := s.draw()
	s.p.Environment.LightTracing.Mode, s.p.Environment.RayTracing = gfx.TracedFull, false
	if got := s.draw(); !slices.Equal(got.Pix, want.Pix) || s.r.LightTracingActive(0) != gfx.TracedLightOff {
		t.Error("the mode changed a view that cannot trace")
	}
}

// checkPathDispersion looks at a bright strip through a prism.
func checkPathDispersion(t *testing.T, s *stage) {
	t.Helper()
	p := s.p
	p.Environment.RayTracing, p.Environment.Exposure = true, 1
	p.Environment.Intensity = .00001
	p.Lights = nil
	add := func(mesh gfx.MeshID, m gfx.MaterialParams, at, size mgl32.Vec3, turn float32) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: s.surface(m), Color: mgl32.Vec4{1, 1, 1, 1},
			Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.HomogRotate3DY(turn)).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))})
	}
	cube := s.mesh(testscene.CubeMesh())
	for i := range 9 {
		add(cube, gfx.MaterialParams{Emissive: mgl32.Vec3{2, 2, 2}, Roughness: 1}, mgl32.Vec3{float32(i-4) * 1.6, 0, -9}, mgl32.Vec3{.25, 4, .05}, 0)
	}
	add(s.mesh(testscene.PrismMesh()), gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .045, GlassIOR: 1.55,
		Optics: gfx.MaterialOptics{SolidGlass: true, AbbeNumber: 8}}, mgl32.Vec3{0, 0, -4}, mgl32.Vec3{1.1, 1.6, 1.1}, .3)
	p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Bounces: 2, History: 2048, NoFilter: true}
	plain := s.traced(gfx.TracedFull, 400)
	p.Environment.GlassDispersion = true
	got := s.settle(1200)
	want := beauty(t, s, ReferenceSettings{Samples: 1024, Bounces: 10, Seed: 3, Spectral: true})
	gap, a, b := blockError(got, want, s.w, s.h, 5)
	fixed, _, _ := blockError(plain, want, s.w, s.h, 5)
	t.Logf("sum %v, spectral reference %v, relative error %.4f, without dispersion %.4f", a, b, gap, fixed)
	if gap > .04 {
		t.Errorf("relative error %.4f", gap)
	}
	if fixed < 3*gap {
		t.Error("dispersion makes no difference here")
	}
}

func TestPathDispersion(t *testing.T) {
	checkPathDispersion(t, newIndirectStage(t, 120, 90, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff}))
}

// Temporal anti-aliasing moves the picture by a part of a pixel in every
// frame. A mirror must stay as sharp as without it.
func TestPathJitter(t *testing.T) {
	contrast := func(aa AntiAliasing) float64 {
		s := newIndirectStage(t, 160, 120, Config{NoBackgroundPrewarm: true, AntiAliasing: aa})
		s.p.Environment = gfx.Environment{RayTracing: true, Exposure: 1, LightTracing: gfx.LightTracing{Mode: gfx.TracedFull, NoFilter: true}}
		s.p.Lights, s.p.Instances, s.p.Sun = nil, nil, gfx.DirectionalLight{}
		s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 0, 4}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
		s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.8, 4./3, .05)
		// Bright bars behind the camera, seen in a mirror.
		s.put(testscene.CubeMesh(), gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Metallic: 1, Roughness: .01}, mgl32.Vec3{}, mgl32.Vec3{2.4, 1.8, .02})
		for i := range 15 {
			s.put(testscene.CubeMesh(), gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: mgl32.Vec3{1, 1, 1}},
				mgl32.Vec3{float32(i-7) * .5, 0, 6}, mgl32.Vec3{.12, 3, .02})
		}
		s.traced(gfx.TracedFull, 40)
		if err := s.r.Render(s.p); err != nil {
			t.Fatal(err)
		}
		im, err := s.r.CaptureTracedLight(s.p, false)
		if err != nil {
			t.Fatal(err)
		}
		sum, square := 0., 0.
		for x := 20; x < 140; x++ {
			v := float64(im.Light[60*160+x].Specular[1])
			sum += v / 120
			square += v * v / 120
		}
		return math.Sqrt(square-sum*sum) / sum
	}
	still, moving := contrast(AAOff), contrast(AATemporal)
	t.Logf("contrast %.3f without jitter, %.3f with", still, moving)
	if still < .5 || moving < .85*still {
		t.Error("the history blurs the mirror")
	}
}

// A bulb around a lamp must not swallow its light, if the material says that
// it casts no shadows.
func TestPathShadowless(t *testing.T) {
	s := causticStage(t, 64, 64, Config{})
	s.looksDown(6)
	s.put(testscene.CubeMesh(), matte(.5), mgl32.Vec3{0, -.1, 0}, mgl32.Vec3{6, .1, 6})
	s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{1, 1, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 3, Range: 20, Radius: .01, Shadows: true}}
	s.p.Environment.LightTracing.NoFilter = true
	at := s.floorPixel(-.6, 0)
	for _, mode := range []gfx.TracedLight{gfx.TracedDirect, gfx.TracedFull} {
		s.p.Environment.LightTracing.Mode = mode
		s.p.Instances = s.p.Instances[:1]
		open := around(s.traced(mode, 48), at, s.w, 2)[1]
		bulb := gfx.MaterialDesc{Params: matte(.5)}
		light := func(shadowless bool) float32 {
			s.p.Instances = s.p.Instances[:1]
			bulb.NoCastShadows = shadowless
			m, err := s.r.CreateMaterial(&bulb)
			if err != nil {
				t.Fatal(err)
			}
			s.put(testscene.SphereMesh(16, 24), matte(.5), mgl32.Vec3{1, 1, 0}, mgl32.Vec3{.1, .1, .1})
			s.p.Instances[1].Material = m
			return around(s.traced(mode, 48), at, s.w, 2)[1]
		}
		through, blocked := light(true), light(false)
		t.Logf("mode %d: open %.4f, in a bulb %.4f, in a ball %.4f", mode, open, through, blocked)
		if open < .01 || math.Abs(float64(through/open-1)) > .03 || blocked > .1*open {
			t.Errorf("mode %d: open %.4f, in a bulb %.4f, in a ball %.4f", mode, open, through, blocked)
		}
	}
	// The mark must go with the mode: raster shadows take the short way then.
	s.p.Environment.LightTracing.Mode = gfx.TracedLightOff
	s.p.Instances[1].Material = s.p.Instances[0].Material
	s.settle(2)
	for k := range s.r.rt.coverage.headers {
		if k.shadowless {
			t.Error("the ray scene still marks materials")
		}
	}
}
