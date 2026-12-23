package debugdraw

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// The far corners of a frustum are at the requested distance.
func TestFrustumDistance(t *testing.T) {
	p := new(Pass)
	p.Frustum(mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 1, .1), 2, Style{Width: 1})
	far := float32(0)
	for i := 0; i < len(p.data); i += stride {
		far = min(far, math.Float32frombits(uint32(p.data[i+20])|uint32(p.data[i+21])<<8|uint32(p.data[i+22])<<16|uint32(p.data[i+23])<<24))
	}
	if math.Abs(float64(far)+2) > 1e-3 {
		t.Errorf("frustum ends at z %g, want -2", far)
	}
}
