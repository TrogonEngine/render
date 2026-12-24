package dynamicgi

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestProbeSpotCone(t *testing.T) {
	// A 90° cone with zero inner angle falls off across the hemisphere.
	_, lights, err := prepare(nil, []gfx.Light{{Type: gfx.LightSpot, Outer: math.Pi / 2, Color: mgl32.Vec3{.5, 1, .2}, Intensity: 4}})
	if err != nil {
		t.Fatal(err)
	}
	l := lights[0]
	if l.outerCos != 0 || l.invSpan != 1 || l.range2 != 400 {
		t.Fatalf("spot cutoff %g, inverse span %g, squared range %g", l.outerCos, l.invSpan, l.range2)
	}
}
