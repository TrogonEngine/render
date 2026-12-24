package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// tubeForm is the share of a floor point's cosine-weighted sky that a tube
// along X covers, by casting a fixed fan of rays at the capsule.
func tubeForm(at mgl32.Vec3, l *gfx.Light) float32 {
	r := l.Height / 2
	half := l.Width/2 - r
	hits, n := 0, 0
	for i := range 512 {
		for j := range 512 {
			u, a := (float64(i)+.5)/512, 2*math.Pi*(float64(j)+.5)/512
			sin := math.Sqrt(u)
			d := mgl32.Vec3{float32(sin * math.Cos(a)), float32(math.Sqrt(1 - u)), float32(sin * math.Sin(a))}
			n++
			// The nearest the ray comes to the axis segment.
			w := at.Sub(l.Position)
			along := float32(0)
			for range 24 {
				t := max(0, -w.Sub(mgl32.Vec3{along, 0, 0}).Dot(d))
				along = min(half, max(-half, w[0]+d[0]*t))
			}
			t := max(0, -w.Sub(mgl32.Vec3{along, 0, 0}).Dot(d))
			if w.Add(d.Mul(t)).Sub(mgl32.Vec3{along, 0, 0}).Len() < r {
				hits++
			}
		}
	}
	return float32(hits) / float32(n)
}

// A rough floor under a tube is as bright as the tube's true outline makes
// it: beside it, near its ends and past them. A bare point light straight
// above gives the brightness to compare with.
func TestTubeLight(t *testing.T) {
	s := newLightStage(t, false)
	rough, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.add(0, 0, 0, 8, 8).Material = rough
	tube := gfx.Light{Type: gfx.LightTube, Position: mgl32.Vec3{0, .8, 0}, Direction: mgl32.Vec3{0, -1, 0}, Up: mgl32.Vec3{0, 0, 1},
		Width: 3, Height: .2, Color: mgl32.Vec3{1, 1, 1}, Intensity: 1.2, Range: 100}
	r := tube.Height / 2
	area := 4*(tube.Width/2-r)*r + math.Pi*r*r
	for _, px := range [][2]int{{32, 32}, {32, 42}, {43, 34}, {52, 32}, {12, 40}} {
		x, z := (float32(px[0])+.5-32)*6*float32(math.Tan(.6))/32, (float32(px[1])+.5-32)*6*float32(math.Tan(.6))/32
		s.p.Lights = []gfx.Light{tube}
		got := s.draw(t)(px[0], px[1])
		// Irradiance over pi of the outline's radiance I/area.
		e := tubeForm(mgl32.Vec3{x, 0, z}, &tube) * math.Pi * tube.Intensity / area
		s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{x, 2, z}, Color: mgl32.Vec3{1, 1, 1}, Intensity: e * 4, Range: 100, Radius: -1}}
		want := s.draw(t)(px[0], px[1])
		t.Logf("%.2f %.2f: %v, reference %v", x, z, got, want)
		if d := int(got[0]) - int(want[0]); want[0] < 20 || d < -8 || d > 8 {
			t.Errorf("at %.2f, %.2f the tube gives %v, its outline %v", x, z, got, want)
		}
	}
	// The frame uses the extra lighting only while the tube is there.
	if s.r.lightExtras.on {
		t.Error("a point light draws with the extra lighting")
	}
}

// A polished floor shows the tube's length, not a round highlight.
func TestTubeHighlight(t *testing.T) {
	s := newLightStage(t, false)
	black, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Metallic: 1, Roughness: .15}})
	if err != nil {
		t.Fatal(err)
	}
	s.add(0, 0, 0, 8, 8).Material = black
	s.p.Lights = []gfx.Light{{Type: gfx.LightTube, Position: mgl32.Vec3{0, 1.5, 0}, Direction: mgl32.Vec3{0, -1, 0}, Up: mgl32.Vec3{0, 0, 1},
		Width: 3, Height: .1, Color: mgl32.Vec3{1, 1, 1}, Intensity: 3, Range: 100}}
	at := s.draw(t)
	if along, across, past := at(39, 32), at(32, 39), at(52, 32); along[0] < 100 || across[0] > along[0]/3 || past[0] > along[0]/3 {
		t.Errorf("highlight along the tube %v, across it %v, past its end %v", along, across, past)
	}
}

// A tube casts shadows all around, softer than a thin one's of its length.
func TestTubeShadow(t *testing.T) {
	sideBySide(t)
	for _, paged := range []bool{false, true} {
		s := newLightStage(t, paged)
		s.add(0, 0, 0, 8, 8)
		s.p.Lights = []gfx.Light{{Type: gfx.LightTube, Position: mgl32.Vec3{2, 3, 0}, Up: mgl32.Vec3{0, 0, 1},
			Width: .4, Height: .1, Color: mgl32.Vec3{1, 1, 1}, Intensity: 8, Range: 20, Shadows: true}}
		open := s.draw(t)(16, 32)
		s.add(0, 1.5, 0, 1, 1)
		at := s.draw(t)
		if shaded, beside := at(16, 32), at(16, 50); luma(open) < 60 || luma(shaded) > luma(open)/3 || luma(beside) < 40 {
			t.Errorf("paged %v: open floor %v, in the shadow %v, beside it %v", paged, open, shaded, beside)
		}
	}
}

// The clusters hold a tube as far as its ends reach, on every side, and as
// one-sided area lights do not.
func TestTubeClusters(t *testing.T) {
	view := mgl32.LookAtV(mgl32.Vec3{0, 3, 6}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	proj := gfx.PerspectiveReverseZ(1, 16.0/9, 0.1)
	tube := gfx.Light{Type: gfx.LightTube, Position: mgl32.Vec3{0, 1, 0}, Direction: mgl32.Vec3{0, -1, 0},
		Width: 6, Height: .2, Range: 1, Intensity: 1, Color: mgl32.Vec3{1, 1, 1}}
	v := lightVolume(&tube, view)
	if v.spot {
		t.Error("a tube is culled by the half-space of a one-sided light")
	}
	// Every point within the range of the axis is within the volume.
	_, right, _ := areaFrame(&tube)
	for i := -8; i <= 8; i++ {
		for _, d := range []mgl32.Vec3{{0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {1, 0, 0}, {-1, 0, 0}} {
			at := tube.Position.Add(right.Mul(float32(i) / 8)).Add(d.Mul(.999))
			if view.Mul4x1(at.Vec4(1)).Vec3().Sub(v.pos).Len() > v.reach {
				t.Fatalf("%v is lit but outside the volume", at)
			}
		}
	}
	var lb lightBuffers
	lb.reset()
	lb.setView(view, proj)
	lb.add(&tube, -1, lightSpan(&tube, view, proj, .1))
	if lb.bins[0].hitCount() == 0 {
		t.Error("no cluster holds the tube")
	}
}
