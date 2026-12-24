package render

import (
	"image"
	"math"
	"os"
	"reflect"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/airlight"
	"github.com/trogonengine/render/testscene"
)

// airStage is a stage under a sun at an elevation in front of the camera.
func airStage(t testing.TB, elevation float64) *stage {
	t.Helper()
	if b := os.Getenv("GOD3_GFX_BACKEND"); (b == "" || b == "software") && t.Name() != "TestSkyAirSunDisc" {
		t.Skip("takes minutes on the software backend")
	}
	s := newStage(t, 96, 64, Config{})
	sin, cos := math.Sincos(elevation * math.Pi / 180)
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, float32(-sin), float32(cos)}, Color: mgl32.Vec3{2.5, 2.4, 2.3}}
	s.p.Environment.Air = gfx.Air{Density: 1}
	return s
}

func (s *stage) look(eye, at mgl32.Vec3) {
	up := mgl32.Vec3{0, 1, 0}
	if d := at.Sub(eye).Normalize(); math.Abs(float64(d[1])) > .99 {
		up = mgl32.Vec3{0, 0, -1}
	}
	s.p.Views[0].View = mgl32.LookAtV(eye, at, up)
}

func nearPixel(t *testing.T, what string, img *image.NRGBA, x, y int, want mgl32.Vec3, off int) {
	t.Helper()
	c := img.NRGBAAt(x, y)
	for i, got := range [3]uint8{c.R, c.G, c.B} {
		if d := int(got) - int(shown(want[i])); d < -off || d > off {
			t.Errorf("%s: %v, want %v (%d %d %d)", what, c, want, shown(want[0]), shown(want[1]), shown(want[2]))
			return
		}
	}
}

// The picture of the sky, from its tables near the ground and marched above
// them, is what the package airlight tells a game it is.
func TestSkyAirMatchesAirlight(t *testing.T) {
	for _, c := range []struct {
		name      string
		elevation float64
		height    float32
		exposure  float32
		at        mgl32.Vec3
	}{
		{"noon up", 60, 2, 1, mgl32.Vec3{0, 1, 0}},
		{"noon side", 60, 2, 1, mgl32.Vec3{1, .2, 0}},
		{"sunset", 2, 2, 1, mgl32.Vec3{.3, .1, -1}},
		{"dusk", -4, 2, 20, mgl32.Vec3{0, .15, -1}},
		{"mountain", 30, 3000, 1, mgl32.Vec3{1, .05, .3}},
		{"high", 30, 40000, 2, mgl32.Vec3{1, .02, .3}},
		{"space down", 40, 400000, 1, mgl32.Vec3{.2, -1, .1}},
	} {
		s := airStage(t, c.elevation)
		eye := mgl32.Vec3{0, c.height, 0}
		s.look(eye, eye.Add(c.at))
		s.p.Environment.Exposure = c.exposure
		// Through the middle of the pixel, half of one off the axis.
		h := float32(math.Tan(.5)) / 32
		way := s.p.Views[0].View.Mat3().Transpose().Mul3x1(mgl32.Vec3{.5 * h, -.5 * h, -1})
		want := airlight.New(s.p.Environment.Air).Look(eye, way, s.p.Sun).Mul(c.exposure)
		if luminance(want) < .01 {
			t.Fatalf("%s: nothing to compare: %v", c.name, want)
		}
		nearPixel(t, c.name, s.draw(), 48, 32, want, 4)
	}
}

func TestSkyAirFromSpace(t *testing.T) {
	s := airStage(t, 30)
	eye := mgl32.Vec3{0, 400000, 0}
	s.look(eye, eye.Add(mgl32.Vec3{1, .3, 0}))
	if c := s.draw().NRGBAAt(48, 40); max(c.R, c.G, c.B) > 40 {
		t.Errorf("space is %v", c)
	}
}

func TestSkyAirSunDisc(t *testing.T) {
	sideBySide(t)
	s := airStage(t, 20)
	s.p.Environment.Daylight.SunRadius = .03
	sun := s.p.Sun.Direction.Mul(-1)
	s.look(mgl32.Vec3{0, 2, 0}, mgl32.Vec3{0, 2, 0}.Add(sun))
	img := s.draw()
	if on, off := img.NRGBAAt(48, 32), img.NRGBAAt(56, 32); on.B < 250 || off.B > 245 {
		t.Errorf("sun %v, sky beside it %v", on, off)
	}
}

// Far things fade into the sky behind them and near ones do not, whether
// they are opaque, blended or particles.
func TestSkyAirVeilsDistance(t *testing.T) {
	s := airStage(t, 50)
	s.look(mgl32.Vec3{0, 2, 0}, mgl32.Vec3{0, 2.6, -10})
	sky := s.draw().NRGBAAt(48, 32)
	cube := s.mesh(testscene.CubeMesh())
	red := mgl32.Vec4{.5, .02, .02, 1}
	opaque := s.unlit(red)
	blended, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "pane", Features: []string{"UNLIT"}, Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: red, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	red8 := func(d float32, kind string) int {
		s.p.Instances, s.p.Billboards = nil, nil
		at := mgl32.Vec3{0, 2 + .06*d, -d}
		switch kind {
		case "particle":
			s.p.Billboards = []gfx.Billboard{{Position: at, HalfSize: mgl32.Vec2{d, d}, Color: red}}
		default:
			m := opaque
			if kind == "blended" {
				m = blended
			}
			s.p.Instances = []gfx.Instance{{Mesh: cube, Material: m, Color: mgl32.Vec4{1, 1, 1, 1},
				Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(d/4, d/4, d/100))}}
		}
		c := s.draw().NRGBAAt(48, 32)
		return int(c.R) - int(c.B)
	}
	clear := int(shown(.5)) - int(shown(.02))
	behind := int(sky.R) - int(sky.B)
	for _, kind := range []string{"opaque", "blended", "particle"} {
		near, mid, far := red8(20, kind), red8(20000, kind), red8(400000, kind)
		if near < clear-6 {
			t.Errorf("%s 20 m away has lost its colour: %d of %d", kind, near, clear)
		}
		if mid > near-25 || mid < behind+25 {
			t.Errorf("%s 20 km away: %d between %d and %d", kind, mid, near, behind)
		}
		if far > behind+30 {
			t.Errorf("%s 400 km away still shows: %d, sky %d", kind, far, behind)
		}
	}
}

// What the scene is lit by, and rays see, is the same sky: a mirror shows it.
func TestSkyAirReflections(t *testing.T) {
	s := airStage(t, 25)
	mirror, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "mirror", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Metallic: 1, Roughness: .01}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: mirror, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, -1, 0)}}
	s.look(mgl32.Vec3{0, 3, 3}, mgl32.Vec3{0, 0, 0})
	want := airlight.New(s.p.Environment.Air).Look(mgl32.Vec3{0, 3, 3}, mgl32.Vec3{0, 1, -1}, s.p.Sun)
	nearPixel(t, "mirror", s.draw(), 48, 32, want, 12)
	// A new hour shows in it, and the authored sky comes back.
	s.p.Sun.Direction = mgl32.Vec3{0, -1, .1}
	want = airlight.New(s.p.Environment.Air).Look(mgl32.Vec3{0, 3, 3}, mgl32.Vec3{0, 1, -1}, s.p.Sun)
	nearPixel(t, "mirror at noon", s.draw(), 48, 32, want, 12)
	s.p.Environment.Air = gfx.Air{}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{.3, .3, .3}, Horizon: mgl32.Vec3{.3, .3, .3}, Ground: mgl32.Vec3{.3, .3, .3}}
	nearPixel(t, "mirror under the authored sky", s.draw(), 48, 32, mgl32.Vec3{.3, .3, .3}, 6)
}

// The sun loses its colour to the air, and the packet comes back as it was.
func TestSkyAirLightsTheScene(t *testing.T) {
	s := airStage(t, 3)
	s.p.Environment.Fog = gfx.VolumetricFog{Density: 1e-6, Color: mgl32.Vec3{.9, .9, .9}}
	s.p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{9, 0, 9}}
	before := *s.p
	s.draw()
	if !reflect.DeepEqual(before, *s.p) {
		t.Error("the packet has changed")
	}
	sun := s.r.frame.SunColor
	if sun[0] < 2.5*sun[2] || sun[0] >= 2.5 {
		t.Errorf("sun 3 degrees up is %v", sun)
	}
	if fog := s.r.frame.AirColor; fog[0] <= 0 || fog[0] > 1 || fog[2] <= 0 {
		t.Errorf("fog is not lit by the sky: %v", fog)
	}
	if h := s.r.frame.Horizon; h[1] <= 0 {
		t.Errorf("the authored sky is still in use: %v", h)
	}
}

func TestSkyAirRefresh(t *testing.T) {
	s := airStage(t, 40)
	s.draw()
	n := s.r.stats.ProbeCaptures
	turn := func(degrees float64) {
		sin, cos := math.Sincos(degrees * math.Pi / 180)
		s.p.Sun.Direction = mgl32.Vec3{0, float32(-sin), float32(cos)}
	}
	turn(40.02)
	s.draw()
	if s.r.stats.ProbeCaptures != n {
		t.Error("a sun that has hardly moved captured the sky again")
	}
	turn(41)
	s.draw()
	if s.r.stats.ProbeCaptures != n+1 {
		t.Error("a sun that has moved a degree did not")
	}
	// Air that changes a little at a time is followed without a wait.
	s.p.Environment.Air.Haze = 1.05
	s.draw()
	if s.r.air.making == nil && s.r.air.tables.Air.Haze != 1.05 {
		t.Error("new air is not on its way")
	}
	for range 1000 {
		s.draw()
		if s.r.air.tables.Air.Haze == 1.05 {
			break
		}
	}
	if got := s.r.air.tables.Air.Haze; got != 1.05 {
		t.Errorf("tables are for haze %v", got)
	}
}

func TestSkyAirInvalid(t *testing.T) {
	s := airStage(t, 40)
	s.p.Environment.Air.Radius = -1
	if err := s.r.Render(s.p); err == nil {
		t.Error("a planet of negative size renders")
	}
	s.p.Environment.Air = gfx.Air{}
	s.draw()
	if s.r.views[0].air.uniform != 0 || s.r.air.through != 0 {
		t.Error("a scene without the air pays for it")
	}
}
