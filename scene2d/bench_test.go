package scene2d

import (
	"image/color"
	"testing"
)

// BenchmarkShow hands a scene of 1,000 sprites to the pass, as a game does
// every frame.
func BenchmarkShow(b *testing.B) {
	r := newRenderer(b)
	p, err := Register(r)
	if err != nil {
		b.Fatal(err)
	}
	defer p.Close()
	s := Scene{Width: 320, Height: 180, Camera: Camera{Scale: 6}}
	for i := range 1000 {
		s.Sprites = append(s.Sprites, Sprite{Rect: Rect{float32(i % 40 * 8), float32(i / 40 * 7), 6, 5}, Layer: int32(i % 3),
			Color: color.NRGBA{uint8(i), 90, 200, 255}})
	}
	p.Show(&s, nil)
	b.ReportAllocs()
	for b.Loop() {
		p.Show(&s, nil)
	}
}
