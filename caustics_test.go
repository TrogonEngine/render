package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func (s *stage) focused(frames int) []mgl32.Vec3 {
	s.t.Helper()
	for i := 0; ; i++ {
		s.settle(1)
		if s.r.CausticsActive(0) && s.r.LightTracingActive(0) == s.p.Environment.LightTracing.Mode {
			return s.settle(frames)
		}
		if i > 600 {
			s.t.Fatal("no caustics")
		}
	}
}

func (s *stage) put(mesh *gfx.MeshData, m gfx.MaterialParams, at, size mgl32.Vec3) {
	s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: s.mesh(mesh), Material: s.surface(m), Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))})
}

func causticStage(t *testing.T, w, h int, cfg Config) *stage {
	t.Helper()
	cfg.NoBackgroundPrewarm, cfg.AntiAliasing = true, AAOff
	s := newIndirectStage(t, w, h, cfg)
	s.p.Environment = gfx.Environment{RayTracing: true, Intensity: .00001, Exposure: 1}
	s.p.Lights, s.p.Instances = nil, nil
	return s
}

func matte(v float32) gfx.MaterialParams {
	return gfx.MaterialParams{BaseColor: mgl32.Vec4{v, v, v, 1}, Roughness: 1}
}

// looksDown aims the first view at the floor below from straight above.
func (s *stage) looksDown(height float32) {
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, height, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.8, float32(s.w)/float32(s.h), .05)
}

// floorPixel is where the floor point x, z appears.
func (s *stage) floorPixel(x, z float32) int {
	c := s.p.Views[0].Proj.Mul4(s.p.Views[0].View).Mul4x1(mgl32.Vec4{x, 0, z, 1})
	return int((.5-.5*c[1]/c[3])*float32(s.h))*s.w + int((.5+.5*c[0]/c[3])*float32(s.w))
}

func around(px []mgl32.Vec3, at, w, r int) (c mgl32.Vec3) {
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			c = c.Add(px[at+y*w+x])
		}
	}
	return c.Mul(1 / float32((2*r+1)*(2*r+1)))
}

// A flat mirror sends a lamp's light on to the floor with a brightness that
// follows from the mirror's reflectance and the angle.
func checkMirrorCaustic(t *testing.T, cfg Config) {
	s := causticStage(t, 128, 128, cfg)
	s.looksDown(8)
	s.put(testscene.CubeMesh(), matte(.5), mgl32.Vec3{0, -.1, 0}, mgl32.Vec3{6, .1, 6})
	// An upright mirror at x = 1.5 facing -x.
	s.put(testscene.CubeMesh(), gfx.MaterialParams{BaseColor: mgl32.Vec4{.9, .6, .3, 1}, Metallic: 1, Roughness: .045}, mgl32.Vec3{1.52, .5, 0}, mgl32.Vec3{.02, .5, .8})
	s.p.Environment.Caustics.Photons = 1 << 17
	const c30, s30 = .8660254, .5
	white := mgl32.Vec3{1, 1, 1}
	check := func(name string, want mgl32.Vec3, lit, dark int) {
		t.Helper()
		px := s.focused(60)
		s.p.Environment.Caustics.Photons = 0
		off := s.settle(3)
		s.p.Environment.Caustics.Photons = 1 << 17
		got := around(px, lit, s.w, 2).Sub(around(off, lit, s.w, 2))
		t.Log(name, "added", got, "want", want)
		for k := range 3 {
			if math.Abs(float64(got[k]/want[k]-1)) > .05 {
				t.Errorf("%s: added %v, want %v", name, got, want)
				break
			}
		}
		if d := around(px, dark, s.w, 2).Sub(around(off, dark, s.w, 2)); d.Len() > .002 {
			t.Errorf("%s: %v outside the reflection", name, d)
		}
	}
	// Reflected sunlight reaches the floor from the mirror's foot to
	// 1/tan(30 degrees) in front of it.
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{c30, -s30, 0}, Color: white, Shadows: true}
	tint := func(cos float64) mgl32.Vec3 {
		f := float32(math.Pow(1-cos, 5))
		return mgl32.Vec3{.9 + .1*f, .6 + .4*f, .3 + .7*f}
	}
	check("sun", tint(c30).Mul(.5*.96*s30), s.floorPixel(.7, 0), s.floorPixel(-1.5, 0))

	// The spot's mirror image is at the same height behind the mirror.
	s.p.Sun = gfx.DirectionalLight{}
	from := mgl32.Vec3{-.5, 1.5, 0}
	s.p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: from, Direction: mgl32.Vec3{2, -1, 0}.Normalize(), Inner: .8, Outer: .9,
		Color: white, Intensity: 3, Range: 60, Radius: .001, Shadows: true}}
	image := mgl32.Vec3{3.5, 1.5, 0}
	to := image.Sub(mgl32.Vec3{.9, 0, 0})
	cos := float64(to[0] / to.Len())
	check("spot", tint(cos).Mul(.5*.96*3*(to[1]/to.Len())/to.LenSqr()), s.floorPixel(.9, 0), s.floorPixel(2.5, 0))
}

func TestCausticMirror(t *testing.T) { checkMirrorCaustic(t, Config{}) }

// A glass ball focuses sunlight without adding any.
func TestCausticGlass(t *testing.T) {
	s := causticStage(t, 160, 160, Config{})
	s.looksDown(9)
	s.put(testscene.CubeMesh(), matte(.5), mgl32.Vec3{0, -.1, 0}, mgl32.Vec3{6, .1, 6})
	p := s.p
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-.6, -.8, 0}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true}
	p.Environment.LightTracing = gfx.LightTracing{Mode: gfx.TracedFull, Bounces: 1, History: 256}
	sum := func(px []mgl32.Vec3) (c mgl32.Vec3) {
		for i, v := range px {
			// The floor beside the ball's own picture.
			if x := i % s.w; x < s.w/2-4 {
				c = c.Add(v)
			}
		}
		return c
	}
	floor := sum(s.traced(gfx.TracedFull, 60))
	glass := gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .045, GlassIOR: 1.5, Optics: gfx.MaterialOptics{SolidGlass: true, AbbeNumber: 10}}
	// The focus of a ball is 1.5 radii behind its middle.
	s.put(testscene.SphereMesh(64, 128), glass, mgl32.Vec3{1, 1.2, 0}, mgl32.Vec3{.8, .8, .8})
	straight := s.traced(gfx.TracedFull, 60)
	p.Environment.Caustics = gfx.Caustics{Photons: 1 << 17}
	bent := s.focused(80)
	at := s.floorPixel(1-1.2*.75, 0)
	sun := around(straight, s.floorPixel(-2.5, 2), s.w, 3)[1]
	peak := around(bent, at, s.w, 1)[1]
	t.Log("floor", floor, "straight", sum(straight), "focused", sum(bent), "sunlit floor", sun, "peak", peak)
	if peak < 5*sun {
		t.Errorf("no focus: %.2f, the floor is %.2f", peak, sun)
	}
	// A ball reflects and scatters a few percent of its light elsewhere.
	// What it blocks is a twentieth of what this counts.
	lost := 1 - sum(bent)[1]/floor[1]
	if lost < -.002 || lost > .02 {
		t.Errorf("focusing lost %.2f%% of the light", 100*lost)
	}
	p.Environment.Caustics.Dispersion = true
	split := s.focused(80)
	all := sum(split)
	t.Log("dispersed", all)
	for k := range 3 {
		if math.Abs(float64(all[k]/sum(bent)[k]-1)) > .01 {
			t.Errorf("dispersion changed the total light: %v, %v", all, sum(bent))
			break
		}
	}
	tinted := 0
	for i := range split {
		if c := split[i]; c.Len() > .05 && max(c[0], c[1], c[2]) > 1.15*min(c[0], c[1], c[2]) {
			tinted++
		}
	}
	t.Log(tinted, "coloured pixels")
	if tinted < 20 {
		t.Errorf("%d coloured pixels", tinted)
	}
}

// Off, the picture and the memory are what they were.
func TestCausticToggle(t *testing.T) {
	s := causticStage(t, 96, 64, Config{})
	s.looksDown(8)
	s.put(testscene.CubeMesh(), matte(.5), mgl32.Vec3{0, -.1, 0}, mgl32.Vec3{6, .1, 6})
	s.put(testscene.CubeMesh(), gfx.MaterialParams{BaseColor: mgl32.Vec4{.9, .9, .9, 1}, Metallic: 1, Roughness: .1}, mgl32.Vec3{1, .5, 0}, mgl32.Vec3{.05, .5, .8})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.8, -.6, 0}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true}
	s.settle(5)
	want, bytes := s.read(), s.r.Stats().Device.Memory[gfx.MemRenderTarget]
	s.p.Environment.Caustics = gfx.Caustics{Photons: 5000}
	s.focused(3)
	g := &s.r.views[0].caustics
	if g.photons == 0 || g.photons > 5000 || g.photons%causticGroup != 0 {
		t.Error("photons", g.photons)
	}
	if grown := s.r.Stats().Device.Memory[gfx.MemRenderTarget] - bytes; grown < causticBytes(96, 64, g.budget) {
		t.Error("memory is not counted", grown)
	}
	if slices.Equal(s.read().Pix, want.Pix) {
		t.Error("no caustics")
	}
	for _, c := range []gfx.Caustics{{}, {Photons: 5000, Strength: -1}, {Photons: 5000, Strength: float32(math.NaN())}} {
		s.p.Environment.Caustics = c
		s.settle(3)
		if !slices.Equal(s.read().Pix, want.Pix) || s.r.CausticsActive(0) {
			t.Errorf("%+v leaves a trace", c)
		}
	}
	if now := s.r.Stats().Device.Memory[gfx.MemRenderTarget]; now != bytes {
		t.Error("left", now-bytes, "bytes")
	}
	// Nothing to focus, nothing to pay for.
	s.p.Environment.Caustics = gfx.Caustics{Photons: 5000}
	s.p.Instances = s.p.Instances[:1]
	s.settle(3)
	if s.r.CausticsActive(0) {
		t.Error("active without a caster")
	}
}

func TestCausticWorth(t *testing.T) {
	ball := mgl32.Vec4{0, 0, 0, 1}
	lamp := gfx.Light{Position: mgl32.Vec3{0, 4, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 8, Range: 10}
	if w := causticWorth(&lamp, ball); math.Abs(float64(w)-.5) > 1e-5 {
		t.Error("lamp", w)
	}
	spot := lamp
	spot.Type, spot.Direction, spot.Outer = gfx.LightSpot, mgl32.Vec3{0, -1, 0}, .3
	if w := causticWorth(&spot, ball); w <= 0 {
		t.Error("the spot misses what it points at")
	}
	// Its cone passes beside the ball, or only touches it.
	spot.Direction = mgl32.Vec3{1, -1, 0}
	if w := causticWorth(&spot, ball); w != 0 {
		t.Error("beside", w)
	}
	spot.Outer = .6
	if w := causticWorth(&spot, ball); w <= 0 {
		t.Error("the cone's edge is ignored")
	}
	lamp.Range = 2.9
	if w := causticWorth(&lamp, ball); w != 0 {
		t.Error("out of range", w)
	}
	// A lamp inside an object is no reason to divide by zero.
	lamp.Position = mgl32.Vec3{}
	if w := causticWorth(&lamp, ball); w != 8 {
		t.Error("inside", w)
	}
}
