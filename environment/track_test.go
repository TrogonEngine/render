package environment

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestTrackSeconds(t *testing.T) {
	tr := Track{{Rotation: mgl32.QuatIdent()}, {Seconds: 2, Eye: vec{2, 4, 2}, Rotation: mgl32.QuatRotate(math.Pi/2, vec{0, 1, 0})}, {Seconds: 3, Eye: vec{21, 23, 18}, Rotation: mgl32.QuatIdent(), Cut: true}}
	if err := tr.Validate(); err != nil {
		t.Fatal(err)
	}
	if tr.Sample(-1) != tr[0] || tr.Sample(2.9) != tr[1] || tr.Sample(3) != tr[2] || tr.Sample(10) != tr[2] {
		t.Fatal("cut or clamping")
	}
	sample := tr.Sample(1)
	if sample.Eye != (vec{1, 2, 1}) || sample.View().Mul4x1(sample.Eye.Vec4(1)).Vec3().Len() > 1e-5 || mgl32.Abs(sample.Rotation.W-.92388) > 1e-4 {
		t.Fatal(sample)
	}
	tr[1].Seconds = 0
	if tr.Validate() == nil {
		t.Fatal("duplicate times allowed")
	}
	tr[1].Seconds = 1
	tr[2].Eye[0] = float32(math.NaN())
	if tr.Validate() == nil {
		t.Fatal("nonfinite key")
	}
}

func TestWeatherResponse(t *testing.T) {
	var packet gfx.FramePacket
	w := Weather{Sky: "rain", WindSpeed: 10, WindAngle: math.Pi / 2, FogScale: 1, Exposure: 1}
	if err := w.Validate(); err != nil {
		t.Fatal(err)
	}
	if v := w.Wind(0).Velocity; v.Sub(mgl32.Vec2{0, 10}).Len() > .0001 {
		t.Fatal(v)
	}
	rain := w.Apply(&packet, 12, 0)
	w.Sky = "clear"
	day := w.Apply(&packet, 12, 0)
	if rain.Rain <= 0 || rain.Wet <= 0 || rain.Mist <= day.Mist || day.Key.Color.Len() <= rain.Key.Color.Len() || day.Rain != 0 || day.Wet != 0 {
		t.Fatal(rain, day)
	}
	w.Sky = "cycle"
	if w.Apply(&packet, 12, 0) != At(12) {
		t.Fatal("neutral settings changed lighting")
	}
	w.WindSpeed = -1
	if w.Validate() == nil {
		t.Fatal("invalid wind")
	}
}
