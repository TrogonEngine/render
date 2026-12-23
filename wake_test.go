package render

import (
	"bytes"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestWakeRowBounds(t *testing.T) {
	f := OceanFrame{Wakes: wakeSequence(), Center: mgl32.Vec3{0, .3, 0}}
	f.Channel = []WaterNode{{Center: mgl32.Vec2{-5, -1}, Width: 5, Level: 1}, {Center: mgl32.Vec2{7, 1}, Width: 5, Level: .3}}
	for i := len(f.Wakes); i < maxWakes; i++ {
		s, c := math.Sincos(float64(i) * 2.4)
		f.Wakes = append(f.Wakes, Wake{Position: mgl32.Vec2{float32(i) - 25, -3}, Velocity: mgl32.Vec2{float32(c), float32(s)}.Mul(2), Age: 2, Amplitude: -.1, Radius: .5})
	}
	if err := f.validate(); err != nil {
		t.Fatal(err)
	}
	var extents [maxWakes]float32
	for i, w := range f.Wakes {
		extents[i] = wakeExtent(w)
	}
	var row wakeRow
	for j := -36; j <= 36; j++ {
		z := float32(j) * .47
		row.selectWakes(f.Wakes, &extents, z)
		for i := -45; i <= 45; i++ {
			x := float32(i) * .49
			local := f
			local.Wakes = nil
			if x >= row.left && x <= row.right {
				local.Wakes = row.items[:row.count]
			}
			for _, d := range [...]mgl32.Vec2{{}, {surfaceStep, 0}, {-surfaceStep, 0}, {0, surfaceStep}, {0, -surfaceStep}} {
				h, foam := local.surface(x+d[0], z+d[1])
				wantH, wantFoam := f.surface(x+d[0], z+d[1])
				if h != wantH || foam != wantFoam {
					t.Fatalf("row filter changed water at (%v, %v) offset %v", x, z, d)
				}
			}
		}
	}
}

func TestWakeFoamAndParallelUpload(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	o, err := r.NewOcean(OceanConfig{Grid: 64, Radius: 70, Amplitude: .12, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	var p gfx.FramePacket
	f := OceanFrame{Seconds: 7.3}
	upload := func() []byte {
		p.Reset()
		if err := o.Append(&p, f); err != nil {
			t.Fatal(err)
		}
		return bytes.Clone(o.data)
	}
	before := upload()
	w := Wake{Radius: .7, Amplitude: .08}
	f.Wakes = []Wake{w, w}
	f.Wakes[1].Amplitude = -w.Amplitude
	after := upload()
	k := (len(o.axis) * len(o.axis) / 2) * meshVertexStride
	if readStreamVec(before[k:]) != readStreamVec(after[k:]) ||
		readStreamFloat(after[k+32:]) <= readStreamFloat(before[k+32:])+.3 {
		t.Fatal("opposing heights should cancel without losing the foam")
	}
	if !bytes.Equal(before[:meshVertexStride], after[:meshVertexStride]) {
		t.Fatal("distant water changed")
	}
	f.Wakes = wakeSequence()
	serial := upload()
	o.workers = 4
	if !bytes.Equal(serial, upload()) {
		t.Fatal("wake upload depends on worker count")
	}
}

func wakeSequence() []Wake {
	wakes := []Wake{{Position: mgl32.Vec2{4, 5}, Velocity: mgl32.Vec2{1.6, 1.2}, Age: .45, Amplitude: .07, Radius: .67}}
	for i := range 16 {
		t := float32(i+1) / 4
		wakes = append(wakes, Wake{Position: mgl32.Vec2{4 - 1.6*t, 5 - 1.2*t + .25*t*t}, Age: t, Amplitude: .025, Radius: .79})
	}
	return wakes
}

func BenchmarkOceanWakes(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, dev)
	o, err := r.NewOcean(OceanConfig{Grid: 136, Radius: 180, Amplitude: .151, Workers: 1})
	if err != nil {
		b.Fatal(err)
	}
	defer o.Close()
	wakes := wakeSequence()
	for _, tc := range []struct {
		name string
		n    int
	}{{"open", 0}, {"stern", 1}, {"trail", len(wakes)}} {
		b.Run(tc.name, func(b *testing.B) {
			f := OceanFrame{Wakes: wakes[:tc.n]}
			var p gfx.FramePacket
			b.ReportAllocs()
			for b.Loop() {
				p.Reset()
				f.Seconds += 1.0 / 60
				if err := o.Append(&p, f); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
