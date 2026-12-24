package environment

import (
	"reflect"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestStorm(t *testing.T) {
	s := Storm{Seed: 7, PerMinute: 20, Center: mgl32.Vec3{1000, 1200, 0}, Radius: 3000, InCloud: .5, Ground: func(x, z float32) float32 { return 12 }}
	n, inside := 0, 0
	var times []float64
	s.Between(0, 600, func(at float64, k gfx.Strike) {
		n++
		times = append(times, at)
		if k.NoBolt {
			inside++
		} else if k.To[1] != 12 {
			t.Errorf("it hits %v", k.To)
		}
		if !k.Valid() || k.From.Sub(mgl32.Vec3{1000, k.From[1], 0}).Len() > 3000 {
			t.Errorf("%+v", k)
		}
	})
	if n != 200 || inside < 70 || inside > 130 {
		t.Errorf("%d strikes in ten minutes, %d in the clouds", n, inside)
	}
	// Cut up, the time gives the same strikes, and those seen at a time
	// have the age that they should.
	var again []float64
	for i := range 6000 {
		s.Between(float64(i)/10, float64(i+1)/10, func(at float64, _ gfx.Strike) { again = append(again, at) })
	}
	if !reflect.DeepEqual(times, again) {
		t.Error("frames of a tenth of a second give other strikes")
	}
	if got := s.Append(nil, times[3]+.1); len(got) == 0 {
		t.Error("nothing to see")
	} else if a := got[0].Age; a < .09 || a > .11 {
		t.Errorf("age %v", a)
	}
	dry := gfx.CloudCover{Map: gfx.NewCloudMap(4, 4)}
	s.Clouds = &dry
	s.Between(0, 600, func(float64, gfx.Strike) { t.Fatal("lightning without rain") })
}
