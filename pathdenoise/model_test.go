package pathdenoise

import (
	"math"
	"math/rand/v2"
	"testing"
)

// noisy is a wall with an edge in its light and one in its direction.
func noisy(seed uint64, w, h int) *Image {
	r := rand.New(rand.NewPCG(seed, 3))
	im := &Image{W: w, H: h, Exposure: 1, Light: make([]Light, w*h), Surface: make([]Surface, w*h), Want: make([][3]float32, w*h), Skip: make([]bool, w*h)}
	for i := range im.Light {
		x, y := float32(i%w)/float32(w), float32(i/w)/float32(h)
		s := &im.Surface[i]
		*s = Surface{Z: 4, Normal: [3]float32{0, 0, 1}, Position: [3]float32{4 * x, 4 * y, 0}, Diffuse: .5, F0: .04, Rough: .4, Frames: 2, Distance: 3,
			Body: [3]float32{.5, .4, .3}, Coat: [3]float32{.1, .1, .1}}
		if y > .7 {
			s.Normal, s.Position = [3]float32{0, 1, 0}, [3]float32{4 * x, 2.8, 4 * (y - .7)}
		}
		level := float32(.3)
		if x > .5 {
			level = 1.5
		}
		for k := range 3 {
			im.Light[i].Diffuse[k] = level * float32(r.ExpFloat64())
			im.Light[i].Specular[k] = .4 * float32(r.ExpFloat64())
			im.Want[i][k] = level*s.Body[k] + .4*s.Coat[k]
		}
		im.Light[i].Variance = [2]float32{level * level, .16}
	}
	im.Surface[3] = Surface{}
	im.Skip[7] = true
	return im
}

func TestModelFile(t *testing.T) {
	m := NewModel(4)
	got, err := Decode(m.Encode())
	if err != nil || *got != *m {
		t.Fatal("round trip", err)
	}
	if _, err := Decode(m.Encode()[:40]); err == nil {
		t.Error("a short file is accepted")
	}
	m[9] = float32(math.NaN())
	if _, err := Decode(m.Encode()); err == nil {
		t.Error("a broken weight is accepted")
	}
	if _, err := Trained(); err != nil {
		t.Error(err)
	}
}

// The slopes are those of the loss, as far as they are not left out on
// purpose: the last pass has no later pass whose edges depend on it.
func TestGradient(t *testing.T) {
	im := noisy(1, 20, 16)
	m := NewModel(3)
	var grad Model
	m.Loss(im, &grad)
	checked := 0
	for _, i := range []int{atThird + (Features+24)*(Hidden+1) + 3, atThird + (Features+25)*(Hidden+1) + 5, atThird + (Features+26)*(Hidden+1) + Hidden, atThird + (Features+29)*(Hidden+1) + 1} {
		keep, step := m[i], float32(.02)
		m[i] = keep + step
		up := m.Loss(im, nil)
		m[i] = keep - step
		down := m.Loss(im, nil)
		m[i] = keep
		want := (up - down) / float64(2*step)
		t.Log(i, grad[i], want)
		if math.Abs(want) < 1e-6 {
			continue
		}
		checked++
		if math.Abs(float64(grad[i])/want-1) > .1 {
			t.Errorf("weight %d: slope %g, want %g", i, grad[i], want)
		}
	}
	if checked < 2 {
		t.Error("nothing to check")
	}
}

func TestTrain(t *testing.T) {
	images := []*Image{noisy(1, 32, 24), noisy(2, 32, 24)}
	held := noisy(9, 32, 24)
	m := NewModel(3)
	before := m.Loss(held, nil)
	Train(m, images, 300, 2, 32, .01, 1, nil)
	after := m.Loss(held, nil)
	t.Log(before, after)
	if after > .8*before {
		t.Errorf("loss went from %.4f to %.4f", before, after)
	}
	// Averages neither add nor lose light on an even surface.
	even := noisy(1, 16, 16)
	for i := range even.Light {
		even.Light[i].Diffuse = [3]float32{2, 2, 2}
	}
	for i, l := range m.Filter(even) {
		if math.Abs(float64(l.Diffuse[0]-2)) > 1e-4 {
			t.Fatal("pixel", i, l)
		}
	}
}
