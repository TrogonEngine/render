// Package pathdenoise trains and evaluates the small network that smooths
// traced lighting (gfx.LightTracing.Neural). The network looks at each
// pixel and its neighbours and chooses how far, and across which edges, the
// passes of an edge-stopping filter spread light there. It never makes up
// light itself: every pixel stays an average of traced samples. The idea of
// learned per-pixel features and bandwidths is from Isik et al. 2021,
// Interactive Monte Carlo Denoising using Affinity of Neural Features.
//
// The renderer runs the same arithmetic in shaders/path_neural.wgsl.
package pathdenoise

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
)

const (
	Inputs   = 14
	Hidden   = 16
	Features = 4
	Levels   = 5 // filter passes, 1 to 16 pixels apart
	Params   = Levels * 2 * 3
	Outputs  = Features + Params

	// Floats is the size of a model: a 3x3 convolution and two layers that
	// see one pixel, each with biases.
	Floats = Hidden*(9*Inputs+1) + Hidden*(Hidden+1) + Outputs*(Hidden+1)

	atSecond = Hidden * (9*Inputs + 1)
	atThird  = atSecond + Hidden*(Hidden+1)

	magic = "TPD1"
)

// Model holds the weights, layer after layer. A layer has a row for each of
// its outputs, whose last value is the bias.
type Model [Floats]float32

//go:embed weights.bin
var trained []byte

// Trained is the model that ships with the renderer.
func Trained() (*Model, error) { return Decode(trained) }

// Decode reads what Encode wrote.
func Decode(data []byte) (*Model, error) {
	if len(data) != len(magic)+4*Floats || string(data[:len(magic)]) != magic {
		return nil, errors.New("pathdenoise: not a model of this version")
	}
	m := new(Model)
	for i := range m {
		m[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[len(magic)+4*i:]))
		if m[i]-m[i] != 0 {
			return nil, fmt.Errorf("pathdenoise: weight %d is not finite", i)
		}
	}
	return m, nil
}

// Encode is the model's file. Bytes after the first four are what the
// renderer uploads.
func (m *Model) Encode() []byte {
	out := []byte(magic)
	for _, v := range m {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	return out
}

// NewModel is an untrained model. Its filter is close to the hand-made one.
func NewModel(seed uint64) *Model {
	r := rand.New(rand.NewPCG(seed, 1))
	m := new(Model)
	row := func(at, n int, scale, bias float64) {
		for i := range n {
			m[at+i] = float32(r.NormFloat64() * scale)
		}
		m[at+n] = float32(bias)
	}
	for i := range Hidden {
		row(i*(9*Inputs+1), 9*Inputs, math.Sqrt(2./(9*Inputs)), 0)
		row(atSecond+i*(Hidden+1), Hidden, math.Sqrt(2./Hidden), 0)
	}
	for i := range Outputs {
		bias, scale := 0., .3
		if i >= Features {
			// Edges by light as in the hand-made filter, hardly any by the
			// learned features, almost full reach.
			bias, scale = [3]float64{-.6, -1.7, 2.2}[(i-Features)%3], .05
		}
		row(atThird+i*(Hidden+1), Hidden, scale, bias)
	}
	return m
}

// Image is one traced picture, as the filter receives it, with what it
// should become.
type Image struct {
	W, H     int
	Exposure float32
	Light    []Light
	Surface  []Surface
	// Want is the light without noise, times the surface's colours and
	// without what the surface emits.
	Want [][3]float32
	Skip []bool // left out of the loss
}

// Light is a pixel's accumulated light, without the surface's colours.
type Light struct {
	Diffuse, Specular [3]float32
	Variance          [2]float32
}

// Surface is what a pixel shows.
type Surface struct {
	Z          float32 // 0 without a surface
	Normal     [3]float32
	Position   [3]float32
	Diffuse    float32 // brightness of the lobes' colours
	F0         float32
	Rough      float32
	Glass      bool
	Frames     float32
	Distance   float32 // of what a reflection shows
	Body, Coat [3]float32
}

func luma(c [3]float32) float32 { return .2126*c[0] + .7152*c[1] + .0722*c[2] }

func sqrt(v float32) float32 { return float32(math.Sqrt(float64(v))) }
func exp(v float32) float32  { return float32(math.Exp(float64(v))) }
func pow(a, b float32) float32 {
	return float32(math.Pow(float64(a), float64(b)))
}
func sigmoid(v float32) float32 { return 1 / (1 + exp(-v)) }

// inputs are what the network sees of each pixel. The relative depth is
// left to the convolution, which knows its centre.
func (im *Image) inputs() [][Inputs]float32 {
	out := make([][Inputs]float32, len(im.Light))
	e := max(im.Exposure, 1e-4)
	share := func(l, v float32) float32 {
		s := sqrt(max(v, 0))
		return s / (l + s + .001/e)
	}
	for i := range out {
		s, l := &im.Surface[i], &im.Light[i]
		if s.Z <= 0 {
			continue
		}
		d, g := max(luma(l.Diffuse), 0), max(luma(l.Specular), 0)
		kind := float32(1)
		if s.Glass {
			kind = -1
		}
		out[i] = [Inputs]float32{e * d / (1 + e*d), e * g / (1 + e*g), share(d, l.Variance[0]), share(g, l.Variance[1]), s.Rough,
			s.Normal[0], s.Normal[1], s.Normal[2], 0, kind, s.Diffuse, s.F0, 1 / sqrt(max(s.Frames, 1)), s.Distance / (s.Distance + s.Z)}
	}
	return out
}

const depthInput = 8

func bend(v float32) float32 {
	if v < 0 {
		return .1 * v
	}
	return v
}

// state is what the network computed for one pixel.
type state struct {
	in       [9 * Inputs]float32
	one, two [Hidden]float32 // before the bend
	out      [Outputs]float32
	features [Features]float32 // -1 to 1
	param    [Params]float32   // 0 to 1
	have     bool
	_        [3]byte
}

func (m *Model) pixel(im *Image, in [][Inputs]float32, x, y int, s *state) {
	at := y*im.W + x
	z := im.Surface[at].Z
	s.have = z > 0
	if !s.have {
		return
	}
	for k := range 9 {
		dst := s.in[k*Inputs : (k+1)*Inputs]
		qx, qy := x+k%3-1, y+k/3-1
		if qx < 0 || qy < 0 || qx >= im.W || qy >= im.H || im.Surface[qy*im.W+qx].Z <= 0 {
			clear(dst)
			continue
		}
		q := qy*im.W + qx
		copy(dst, in[q][:])
		dst[depthInput] = max(-1, min(1, 8*(im.Surface[q].Z-z)/z))
	}
	layer(m[:atSecond], s.in[:], s.one[:])
	var h [Hidden]float32
	for i, v := range s.one {
		h[i] = bend(v)
	}
	layer(m[atSecond:atThird], h[:], s.two[:])
	for i, v := range s.two {
		h[i] = bend(v)
	}
	layer(m[atThird:], h[:], s.out[:])
	for i := range s.features {
		s.features[i] = float32(math.Tanh(float64(s.out[i])))
	}
	for i := range s.param {
		s.param[i] = sigmoid(s.out[Features+i])
	}
}

func layer(w, in, out []float32) {
	n := len(in)
	for i := range out {
		row := w[i*(n+1) : (i+1)*(n+1)]
		sum := row[n]
		for j, v := range in {
			sum += row[j] * v
		}
		out[i] = sum
	}
}

// taps are the neighbours of a filter pass.
var taps = [8][2]int{{-1, -1}, {0, -1}, {1, -1}, {-1, 0}, {1, 0}, {-1, 1}, {0, 1}, {1, 1}}

// geometry is how much two pixels belong to one surface, for diffuse light
// and for highlights. The network does not touch it.
func geometry(a, b *Surface, corner bool) (w [2]float32) {
	if b.Z <= 0 || a.Glass != b.Glass {
		return w
	}
	off, facing := float32(0), float32(0)
	for k := range 3 {
		off += a.Normal[k] * (b.Position[k] - a.Position[k])
		facing += a.Normal[k] * b.Normal[k]
	}
	flat := 1 - float32(math.Abs(float64(off)))/(.01*a.Z+.002)
	if flat <= 0 || facing <= 0 {
		return w
	}
	if corner {
		flat *= .25
	} else {
		flat *= .5
	}
	if !a.Glass {
		w[0] = flat * pow(facing, 32)
	}
	w[1] = flat * pow(facing, 256+(32-256)*min(1, 2*a.Rough)) * max(0, 1-8*float32(math.Abs(float64(b.Rough-a.Rough))))
	return w
}

// pass is one filter pass over a whole picture. weights, if not nil,
// receives each tap's weight and the sums, for training.
func (im *Image) pass(level int, net []state, src, dst []Light, weights [][8][2]float32, sums [][2]float32) {
	reach := 1 << level
	for y := range im.H {
		for x := range im.W {
			at := y*im.W + x
			here := &im.Surface[at]
			if here.Z <= 0 {
				dst[at] = src[at]
				continue
			}
			n := &net[at]
			p := n.param[level*6:]
			sum, total := src[at], [2]float32{1, 1}
			l := [2]float32{luma(sum.Diffuse), luma(sum.Specular)}
			var sharp, apart, open, tolerance [2]float32
			for c := range 2 {
				sharp[c], apart[c], open[c] = 8*p[c*3]*p[c*3], 32*p[c*3+1]*p[c*3+1], p[c*3+2]
				tolerance[c] = 3*sqrt(max(sum.Variance[c], 0)) + .002*float32(math.Abs(float64(l[c]))) + .00001
			}
			for k, o := range taps {
				qx, qy := x+o[0]*reach, y+o[1]*reach
				var w [2]float32
				if qx >= 0 && qy >= 0 && qx < im.W && qy < im.H {
					q := qy*im.W + qx
					w = geometry(here, &im.Surface[q], o[0] != 0 && o[1] != 0)
					if w != [2]float32{} {
						other := &src[q]
						unlike := float32(0)
						for i, f := range n.features {
							d := f - net[q].features[i]
							unlike += d * d
						}
						m := [2]float32{luma(other.Diffuse), luma(other.Specular)}
						for c := range 2 {
							w[c] *= open[c] * exp(-sharp[c]*float32(math.Abs(float64(m[c]-l[c])))/tolerance[c]-apart[c]*unlike)
							total[c] += w[c]
							sum.Variance[c] += w[c] * w[c] * other.Variance[c]
						}
						for i := range 3 {
							sum.Diffuse[i] += w[0] * other.Diffuse[i]
							sum.Specular[i] += w[1] * other.Specular[i]
						}
					}
				}
				if weights != nil {
					weights[at][k] = w
				}
			}
			for i := range 3 {
				sum.Diffuse[i] /= total[0]
				sum.Specular[i] /= total[1]
			}
			for c := range 2 {
				sum.Variance[c] /= total[c] * total[c]
			}
			if sums != nil {
				sums[at] = total
			}
			dst[at] = sum
		}
	}
}

// Filter smooths the picture's light.
func (m *Model) Filter(im *Image) []Light {
	in, net := im.inputs(), make([]state, len(im.Light))
	for i := range net {
		m.pixel(im, in, i%im.W, i/im.W, &net[i])
	}
	src, dst := append([]Light(nil), im.Light...), make([]Light, len(im.Light))
	for l := range Levels {
		im.pass(l, net, src, dst, nil, nil)
		src, dst = dst, src
	}
	return src
}

// Shade gives light the surface's colours.
func (s *Surface) Shade(l *Light) (c [3]float32) {
	for i := range c {
		c[i] = l.Diffuse[i]*s.Body[i] + l.Specular[i]*s.Coat[i]
	}
	return c
}
