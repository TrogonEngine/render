package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func brightest(o *opticsTable, channel int, from, to float64) float64 {
	best, at := float32(-1), 0
	for i := range o {
		if a := opticsAngle(i); a >= from && a <= to && o[i][channel] > best {
			best, at = o[i][channel], i
		}
	}
	return opticsAngle(at)
}

func opticsAngle(i int) float64 {
	return (float64(i) + .5) * opticsReach / opticsWidth * 180 / math.Pi
}

func (o *opticsTable) at(deg float64) mgl32.Vec3 {
	return o[int(deg*math.Pi/180/opticsReach*opticsWidth)]
}

// The bows stand where Descartes and Newton found them, in the right order
// of colours, with a dark band between them.
func TestRainbowTable(t *testing.T) {
	o := rainbowTable()
	red, blue := brightest(o, 0, 30, 46), brightest(o, 2, 30, 46)
	if red < 41.7 || red > 42.6 || blue < 40 || blue > 41.4 {
		t.Errorf("the first bow has red at %.1f and blue at %.1f degrees", red, blue)
	}
	red2, blue2 := brightest(o, 0, 47, 60), brightest(o, 2, 47, 60)
	if red2 < 50 || red2 > 51.5 || blue2 < 52 || blue2 > 54.5 {
		t.Errorf("the second bow has red at %.1f and blue at %.1f degrees", red2, blue2)
	}
	first, second := luminance(o.at(red)), luminance(o.at(red2))
	inside, band, outside := luminance(o.at(32)), luminance(o.at(46.5)), luminance(o.at(58))
	if band > .1*inside || band > .2*outside || second > .6*first || second < .05*first || first < 2*inside {
		t.Errorf("first %.2f second %.2f inside %.2f band %.3f outside %.3f", first, second, inside, band, outside)
	}
	t.Logf("first %.2f second %.2f inside %.2f band %.3f outside %.3f", first, second, inside, band, outside)
}

func TestHaloTable(t *testing.T) {
	o := haloTable()
	if red, blue := brightest(o, 0, 10, 40), brightest(o, 2, 10, 40); red < 21.4 || red > 22.6 || blue < red {
		t.Errorf("the halo has red at %.1f and blue at %.1f degrees", red, blue)
	}
	if in, on, out := luminance(o.at(18)), luminance(o.at(22.3)), luminance(o.at(32)); in > .02*on || out > .5*on || out <= 0 {
		t.Errorf("inside %.3f on it %.3f outside %.3f", in, on, out)
	}
	t.Logf("on it %.2f, 32 deg %.2f, 46 deg %.2f", luminance(o.at(22.3)), luminance(o.at(32)), luminance(o.at(46.5)))
	// Sun dogs leave the halo outward as the sun climbs, and go at 61 degrees.
	last := 0.
	for _, e := range []float64{0, 20, 40, 50} {
		d := sunDogTable(e * math.Pi / 180)
		at := brightest(d, 1, 0, 64)
		// In the sky they are nearer than around the vertical.
		if at <= last || e == 0 && (at < 21.5 || at > 22.8) {
			t.Errorf("at %v degrees the sun dog stands at %.1f after %.1f", e, at, last)
		}
		t.Logf("elevation %v: %.1f deg, %.1f", e, at, luminance(d.at(at)))
		last = at
	}
	if d := sunDogTable(65 * math.Pi / 180); luminance(d.at(brightest(d, 1, 0, 64))) > 0 {
		t.Error("a sun dog of a high sun")
	}
}

func BenchmarkOpticsTables(b *testing.B) {
	for b.Loop() {
		rainbowTable()
		haloTable()
	}
}

func BenchmarkSunDogTable(b *testing.B) {
	for b.Loop() {
		sunDogTable(.3)
	}
}
