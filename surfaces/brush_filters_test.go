package surfaces

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestPlantSpacingAndSlope(t *testing.T) {
	b := Brush{Radius: 4, MinScale: 1, MaxScale: 1, MinSpacing: 1, MinUp: .92, Count: 200}
	out, err := b.Scatter(gfx.Instance{Transform: mgl32.Ident4()}, func(x, z float32) (float32, bool) { return max(0, x*2), true })
	if err != nil || len(out) < 5 {
		t.Fatal(err, len(out))
	}
	for i, inst := range out {
		a := inst.Transform
		if a[12] >= 0 {
			t.Fatal("tree on cliff")
		}
		for _, other := range out[:i] {
			c := other.Transform
			if (mgl32.Vec2{a[12] - c[12], a[14] - c[14]}).Len() < 1 {
				t.Fatal("overlap")
			}
		}
	}
}
