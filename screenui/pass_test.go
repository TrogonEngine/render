package screenui

import (
	"image"
	"math"
	"testing"
)

func TestMistakes(t *testing.T) {
	p := &Pass{}
	good := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for name, l := range map[string]Layer{
		"an empty picture":    {Image: image.NewRGBA(image.Rectangle{})},
		"a part of a picture": {Image: good.SubImage(image.Rect(2, 2, 5, 5)).(*image.RGBA)},
		"no shader":           {Image: good, Panes: []Pane{{Uniforms: make([]byte, 32)}}},
	} {
		if p.Show([]Layer{l}) == nil {
			t.Errorf("%s is taken", name)
		}
	}
	p.glass = true
	for _, n := range []int{0, UniformSize + 1} {
		if p.Show([]Layer{{Panes: []Pane{{Uniforms: make([]byte, n)}}}}) == nil {
			t.Errorf("%d bytes of uniforms are taken", n)
		}
	}
}

func TestLevel(t *testing.T) {
	for blur, want := range map[float32]int{0: 0, 1: 0, 2: 0, 4: 1, 8: 2, 15: 3, 60: 5, 1e9: 5, float32(math.NaN()): 0} {
		if got := (&Pane{Blur: blur}).level(); got != want {
			t.Errorf("a blur of %v has level %d instead of %d", blur, got, want)
		}
	}
}
