package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func colorStage(t *testing.T, cfg Config) *stage {
	cfg.AntiAliasing = AAOff
	s := newStage(t, 33, 33, cfg)
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}}
	return s
}

func TestToneCurvePixels(t *testing.T) {
	s := colorStage(t, Config{})
	at := func(c mgl32.Vec4) [3]int {
		s.p.Instances[0].Material = s.unlit(c)
		p := s.draw().NRGBAAt(16, 16)
		return [3]int{int(p.R), int(p.G), int(p.B)}
	}
	blue := mgl32.Vec4{.4, .8, 12, 1}
	before := at(blue)
	if err := s.r.SetToneCurve(ToneAgX); err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, v := range []float32{0, .02, .18, 1, 8, 64} {
		c := at(mgl32.Vec4{v, v, v, 1})
		if max(c[0], c[1], c[2])-min(c[0], c[1], c[2]) > 1 {
			t.Errorf("AgX tints the grey %g: %v", v, c)
		}
		if c[1] <= last {
			t.Errorf("AgX of %g is %d, not above %d", v, c[1], last)
		}
		last = c[1]
	}
	if last < 250 {
		t.Errorf("AgX white is %d", last)
	}
	// Middle grey lands near half of the encoded range.
	if g := at(mgl32.Vec4{.18, .18, .18, 1}); g[1] < 110 || g[1] > 140 {
		t.Errorf("AgX middle grey is %d", g[1])
	}
	after := at(blue)
	if after[2]-after[0] >= before[2]-before[0] {
		t.Errorf("a bright blue is %v with ACES and %v with AgX, want it closer to white", before, after)
	}
	if err := s.r.SetToneCurve(ToneACES); err != nil {
		t.Fatal(err)
	}
	if c := at(blue); c != before {
		t.Errorf("back on ACES: %v, want %v", c, before)
	}
}

func TestToneCurveSettings(t *testing.T) {
	d := null.New(null.Config{})
	defer d.Close()
	if _, err := New(d, Config{ToneCurve: "linear", Logger: quietLogger()}); err == nil {
		t.Fatal("New took an unknown tone curve")
	}
	r, err := New(d, Config{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.ToneCurve() != ToneACES {
		t.Fatalf("default is %q", r.ToneCurve())
	}
	if err := r.SetToneCurve("linear"); err == nil || r.ToneCurve() != ToneACES {
		t.Fatalf("a rejected curve: %v, now %q", err, r.ToneCurve())
	}
}

// singleBounce is the share of light a white metal keeps after one GGX
// bounce, seen from straight above.
func singleBounce(rough float64) float64 {
	n := ibl.BRDFSize
	table := ibl.BRDFTable(n)
	y := min(max(rough*float64(n)-.5, 0), float64(n-1))
	row := func(y int) float64 {
		o := (y*n + n - 1) * 8
		return float64(halfValue(table[o:]) + halfValue(table[o+2:]))
	}
	lo := int(y)
	return row(lo) + (row(min(lo+1, n-1))-row(lo))*(y-float64(lo))
}

func metal(s *stage, rough float32, c mgl32.Vec3) gfx.MaterialID {
	id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "metal", Params: gfx.MaterialParams{BaseColor: c.Vec4(1), Metallic: 1, Roughness: rough}})
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

// A white metal in a uniformly lit room looks like the room, whatever its
// roughness. A tinted one gains saturation from its extra bounces.
func TestSpecularEnergyFurnace(t *testing.T) {
	s := colorStage(t, Config{})
	grey := mgl32.Vec3{.4, .4, .4}
	s.p.Environment.Sky = gfx.Sky{Zenith: grey, Horizon: grey, Ground: grey}
	s.p.Environment.Intensity = 1
	for _, rough := range []float32{.1, .4, .7, 1} {
		s.p.Instances[0].Material = metal(s, rough, mgl32.Vec3{1, 1, 1})
		wantPixel(t, "white metal", s.draw(), 16, 16, grey)
	}
}

func TestSpecularEnergyDirect(t *testing.T) {
	if singleBounce(1) > .8 {
		t.Fatalf("a rough metal keeps %.3f of one bounce, too much to test", singleBounce(1))
	}
	s := colorStage(t, Config{})
	black := mgl32.Vec3{}
	s.p.Environment.Sky = gfx.Sky{Zenith: black, Horizon: black, Ground: black}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{2, 2, 2}}
	tint := mgl32.Vec3{1, .5, .1}
	s.p.Instances[0].Material = metal(s, 1, tint)
	// Facing the light and the eye at roughness 1, D is 1/pi and V 1/4.
	loss := float32(1/singleBounce(1) - 1)
	var want mgl32.Vec3
	for i, f := range tint {
		want[i] = 2 * .25 * f * (1 + f*loss)
	}
	wantPixel(t, "rough metal in the sun", s.draw(), 16, 16, want)
}
