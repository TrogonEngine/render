package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestRainField(t *testing.T) {
	r := RainField{Min: mgl32.Vec3{-3, 0, -5}, Max: mgl32.Vec3{3, 6, 5}, Seed: 41, Count: 1024}
	var p gfx.FramePacket
	p.Environment.Wind.Velocity = mgl32.Vec2{2, -1}
	p.Environment.Climate.Seconds = -.23
	roof := func(x, z float32) float32 {
		if x < 0 {
			return 2.7
		}
		return 0
	}
	draw := func(rain float32) []gfx.Billboard {
		p.Environment.Climate.Rain = rain
		p.Billboards = nil
		if err := r.Append(&p, roof); err != nil {
			t.Fatal(err)
		}
		return p.Billboards
	}
	if len(draw(0)) != 0 {
		t.Fatal("rain in dry weather")
	}
	light := draw(.2)
	full := draw(1)
	if len(full) <= len(light) || len(light) == 0 || !slices.Equal(light, full[:len(light)]) || !slices.Equal(full, draw(1)) {
		t.Fatal("rain pattern changed when intensity varied or frame was replayed")
	}
	var spray, drops, sheltered bool
	for _, b := range full {
		x, y, z := b.Position[0], b.Position[1], b.Position[2]
		if !(x >= -3 && x < 3 && z >= -5 && z < 5 && y-b.Up[1]*b.HalfSize[1] >= roof(x, z)-1e-5 && mgl32.Abs(b.Up.Len()-1) < 1e-5) {
			t.Fatalf("invalid streak %+v", b)
		}
		sheltered = sheltered || x < 0
		if b.HalfSize[1] == .012 {
			spray = true
		} else {
			drops = true
			if b.Up[0] >= 0 || b.Up[2] <= 0 {
				t.Fatal("wind direction", b.Up)
			}
		}
	}
	if !spray || !drops || !sheltered {
		t.Fatal("missing impact or falling rain", spray, drops, sheltered)
	}
	p.Environment.Climate.Seconds += .02
	if slices.Equal(full, draw(1)) {
		t.Fatal("rain frozen")
	}
	p.Billboards = nil
	if err := r.Append(&p, func(float32, float32) float32 { return 6 }); err != nil || len(p.Billboards) != 0 {
		t.Fatal("indoor drops", err)
	}
	if err := r.Append(&p, nil); err != nil || len(p.Billboards) == 0 {
		t.Fatal("missing rain over flat ground", err)
	}
	n := len(p.Billboards)
	calls := 0
	if err := r.Append(&p, func(float32, float32) float32 {
		calls++
		if calls > 12 {
			return float32(math.NaN())
		}
		return 0
	}); err == nil || len(p.Billboards) != n {
		t.Fatal("invalid surface caused a partial append")
	}
	r.Min = r.Max
	if err := r.Append(&p, nil); err == nil {
		t.Fatal("empty field")
	}
}
