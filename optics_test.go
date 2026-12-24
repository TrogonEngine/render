package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// aim is a direction by its angle around the vertical, from -z towards +x,
// and its elevation, in degrees.
func aim(around, up float64) mgl32.Vec3 {
	a, e := around*math.Pi/180, up*math.Pi/180
	return mgl32.Vec3{float32(math.Sin(a) * math.Cos(e)), float32(math.Sin(e)), float32(-math.Cos(a) * math.Cos(e))}
}

func (s *stage) toward(dir mgl32.Vec3) mgl32.Vec3 {
	eye := mgl32.Vec3{0, 2, 0}
	s.look(eye, eye.Add(dir))
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.1, 1, .05)
	s.p.Views[0].Lens.Cut = true
	s.draw()
	return s.middle()
}

// opticsStage has a dark sky and one light 30 degrees up, behind who looks
// to -z.
func opticsStage(t *testing.T) *stage {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, DisableRayTracing: true})
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.001, .001, .001}, Horizon: mgl32.Vec3{.001, .001, .001}, Ground: mgl32.Vec3{.001, .001, .001}}
	s.p.Environment.Daylight = gfx.Daylight{}
	s.p.Sun = gfx.DirectionalLight{Direction: aim(180, 30).Mul(-1), Color: mgl32.Vec3{2, 2, 2}}
	return s
}

func TestRainbow(t *testing.T) {
	s := opticsStage(t)
	s.p.Environment.Optics = gfx.SkyOptics{Rainbow: 1, Halo: 1, Rain: 1}
	s.settle(3)
	// The point opposite the sun is 30 degrees below the horizon.
	at := func(angle float64) mgl32.Vec3 { return s.toward(aim(0, angle-30)) }
	red, blue, band, second := at(42.3), at(40.8), at(46.5), at(50.6)
	if red[0] < .05 || red[0] < 3*red[2] || blue[2] < .02 || blue[2] < 1.2*blue[0] {
		t.Errorf("the bow has %v outside and %v inside", red, blue)
	}
	if luminance(band) > .1*luminance(red) || second[0] < 4*band[0] || second[0] > red[0] {
		t.Errorf("the second bow is %v and the band %v", second, band)
	}
	// It is in the air in front of things too, less so close by.
	mesh, dark := s.mesh(testscene.CubeMesh()), s.unlit(mgl32.Vec4{0, 0, 0, 1})
	wall := func(away float32) mgl32.Vec3 {
		s.p.Instances = []gfx.Instance{{Mesh: mesh, Material: dark, Transform: placed(mgl32.Vec3{0, 0, -away - .5}, mgl32.Vec3{4 * away, 4 * away, 1})}}
		return at(42.3)
	}
	far, close := wall(800), wall(10)
	if far[0] < .1*red[0] || far[0] > .9*red[0] || close[0] > .05*red[0] {
		t.Errorf("in front of a wall 800 m away the bow is %v, 10 m away %v", far, close)
	}
	s.p.Instances = nil
	s.p.Environment.Optics.Rain = 0
	if c := at(42.3); c[0] > .01 {
		t.Errorf("without rain there is %v", c)
	}
	s.p.Environment.Optics.Rain = 1
	s.p.Sun.Direction = aim(180, -10).Mul(-1)
	if c := s.toward(aim(0, 52)); c[0] > .01 {
		t.Errorf("after sunset there is %v", c)
	}
	s.p.Environment.Optics.Rain = float32(math.NaN())
	if err := s.r.Render(s.p); err == nil {
		t.Error("rain that is no number")
	}
}

func TestHalo(t *testing.T) {
	sideBySide(t)
	s := opticsStage(t)
	s.p.Environment.Optics = gfx.SkyOptics{Rainbow: 1, Halo: 1, Ice: .5}
	s.settle(3)
	in, on, out := s.toward(aim(180, 30+17)), s.toward(aim(180, 30+22.5)), s.toward(aim(180, 30+30))
	if luminance(on) < .1 || luminance(in) > .1*luminance(on) || luminance(out) > .6*luminance(on) {
		t.Errorf("inside the halo %v, on it %v, outside %v", in, on, out)
	}
	// A sun dog stands at the height of the sun, a little outside.
	var dog mgl32.Vec3
	for a := 24.; a < 32; a++ {
		if c := s.toward(aim(180+a, 30)); luminance(c) > luminance(dog) {
			dog = c
		}
	}
	if luminance(dog) < 1.5*luminance(on) {
		t.Errorf("the sun dog is %v, the halo %v", dog, on)
	}
	// The moon has them too, and rays that miss the scene see them.
	s.p.Moon, s.p.Sun = s.p.Sun, gfx.DirectionalLight{}
	s.toward(aim(180, 40))
	s.settle(3)
	if c := s.toward(aim(180, 30+22.5)); luminance(c) < .8*luminance(on) {
		t.Errorf("around the moon there is %v", c)
	}
	mirror, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "mirror", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Metallic: 1, Roughness: .02}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: mirror, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: placed(mgl32.Vec3{0, -1, 0}, mgl32.Vec3{100, 1, 100})}}
	if in, on := s.toward(aim(180, -30-15)), s.toward(aim(180, -30-23)); luminance(on) < 2*luminance(in) || luminance(on) < .05 {
		t.Errorf("a mirror shows %v on the halo and %v inside", on, in)
	}
}

// Painted clouds say where the rain and the ice are.
func TestOpticsOfClouds(t *testing.T) {
	s := cloudStage(t)
	m := gfx.NewCloudMap(32, 32)
	c := &s.p.Environment.CloudCover
	*c = gfx.CloudCover{Map: m, Size: mgl32.Vec2{20000, 20000}, Base: 1000, Thickness: 2000}
	s.p.Sun = gfx.DirectionalLight{Direction: aim(180, 10).Mul(-1), Color: mgl32.Vec3{3, 3, 3}}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.001, .001, .001}, Horizon: mgl32.Vec3{.001, .001, .001}, Ground: mgl32.Vec3{.001, .001, .001}}
	added := func(dir mgl32.Vec3) mgl32.Vec3 {
		s.p.Environment.Optics = gfx.SkyOptics{}
		s.settle(4)
		without := s.toward(dir)
		s.p.Environment.Optics = gfx.SkyOptics{Rainbow: 1, Halo: 1}
		s.settle(4)
		return s.toward(dir).Sub(without)
	}
	bow, ring := aim(40, 3), aim(180, 32.5)
	if c := added(bow); luminance(c) > .002 {
		t.Errorf("a clear sky has a rainbow %v", c)
	}
	// Rain some 4 km away under a small cloud.
	x, z := float32(math.Sin(40*math.Pi/180)*4000/20000+.5), float32(-math.Cos(40*math.Pi/180)*4000/20000+.5)
	m.Paint(x, z, .12, gfx.CloudTexel{Coverage: .3, Type: gfx.CloudCumulus, Height: .3, Rain: 1}, 1)
	if c := added(bow); luminance(c) < .03 {
		t.Errorf("sunlit rain has a rainbow %v", c)
	}
	if c := added(aim(-40, 3)); luminance(c) > .002 {
		t.Errorf("there is a rainbow %v beside the rain", c)
	}
	if c := added(ring); luminance(c) > .002 {
		t.Errorf("a sky without ice has a halo %v", c)
	}
	m.Paint(.5, .5, 2, gfx.CloudTexel{Coverage: .7, Type: 1, Height: .6}, 1)
	if c := added(ring); luminance(c) < .02 {
		t.Errorf("ice has a halo %v", c)
	}
}
