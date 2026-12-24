package pathdenoise

import (
	"math"
	"math/rand/v2"
	"slices"
	"sync"
)

// crop cuts a random square out of a picture and mirrors it at random.
func (im *Image) crop(r *rand.Rand, side int) *Image {
	w, h := min(side, im.W), min(side, im.H)
	x0, y0 := r.IntN(im.W-w+1), r.IntN(im.H-h+1)
	n := w * h
	c := &Image{W: w, H: h, Exposure: im.Exposure, Light: make([]Light, n), Surface: make([]Surface, n), Want: make([][3]float32, n), Skip: make([]bool, n)}
	mirror := r.IntN(2) == 1
	for y := range h {
		for x := range w {
			from, to := (y0+y)*im.W+x0+x, y*w+x
			if mirror {
				from = (y0+y)*im.W + x0 + w - 1 - x
			}
			c.Light[to], c.Surface[to], c.Want[to], c.Skip[to] = im.Light[from], im.Surface[from], im.Want[from], im.Skip[from]
		}
	}
	return c
}

// Error compares the picture's light with the wanted one: the peak
// signal-to-noise ratio in decibels on the tone curve, the mean squared
// error relative to the brightness without the worst thousandth of the
// pixels (a few reflections of lamps would decide it), and the structural similarity (Wang et
// al. 2004) of the brightness on the tone curve, in windows of 8 pixels.
func (im *Image) Error() (psnr, relative, similar float64) {
	n := 0
	var worst []float64
	a, b := make([]float64, len(im.Light)), make([]float64, len(im.Light))
	for i := range im.Light {
		if im.Surface[i].Z <= 0 || im.Skip[i] {
			continue
		}
		n++
		worst = append(worst, 0)
		c := im.Surface[i].Shade(&im.Light[i])
		for k := range 3 {
			x, _ := im.tone(c[k])
			y, _ := im.tone(im.Want[i][k])
			psnr += float64((x - y) * (x - y))
			e := max(im.Exposure, 1e-4)
			d, w := float64(e*(c[k]-im.Want[i][k])), float64(e*im.Want[i][k])
			worst[n-1] += d * d / (w*w + .01)
		}
		x, _ := im.tone(luma(c))
		y, _ := im.tone(luma(im.Want[i]))
		a[i], b[i] = float64(x), float64(y)
	}
	if n == 0 {
		return 0, 0, 0
	}
	slices.Sort(worst)
	worst = worst[:n-n/1000]
	for _, v := range worst {
		relative += v / float64(3*len(worst))
	}
	windows := 0
	for y := 0; y+8 <= im.H; y += 4 {
	next:
		for x := 0; x+8 <= im.W; x += 4 {
			var ma, mb, aa, bb, ab float64
			for j := range 64 {
				i := (y+j/8)*im.W + x + j%8
				if im.Surface[i].Z <= 0 || im.Skip[i] {
					continue next
				}
				ma, mb, aa, bb, ab = ma+a[i], mb+b[i], aa+a[i]*a[i], bb+b[i]*b[i], ab+a[i]*b[i]
			}
			ma, mb = ma/64, mb/64
			aa, bb, ab = aa/64-ma*ma, bb/64-mb*mb, ab/64-ma*mb
			similar += (2*ma*mb + 1e-4) * (2*ab + 9e-4) / ((ma*ma + mb*mb + 1e-4) * (aa + bb + 9e-4))
			windows++
		}
	}
	return -10 * math.Log10(max(psnr/float64(3*n), 1e-12)), relative, similar / float64(max(windows, 1))
}

// tone is the curve the loss compares light on: errors count about as much
// as they show.
func (im *Image) tone(v float32) (y, slope float32) {
	e := max(im.Exposure, 1e-4)
	if v < 0 {
		return 0, 0
	}
	d := 1 / (1 + e*v)
	return e * v * d, e * d * d
}

// Loss is the mean difference to the wanted picture on the tone curve, and
// adds its gradient to grad if that is not nil.
func (m *Model) Loss(im *Image, grad *Model) float64 {
	n := len(im.Light)
	in, net := im.inputs(), make([]state, n)
	for i := range net {
		m.pixel(im, in, i%im.W, i/im.W, &net[i])
	}
	var light [Levels + 1][]Light
	var weights [Levels][][8][2]float32
	var sums [Levels][][2]float32
	light[0] = im.Light
	for l := range Levels {
		light[l+1] = make([]Light, n)
		if grad != nil {
			weights[l], sums[l] = make([][8][2]float32, n), make([][2]float32, n)
		}
		im.pass(l, net, light[l], light[l+1], weights[l], sums[l])
	}
	count := 0
	for i := range im.Surface {
		if im.Surface[i].Z > 0 && !im.Skip[i] {
			count++
		}
	}
	if count == 0 {
		return 0
	}
	// back is the loss's slope by each pixel's light at one level.
	back := make([]Light, n)
	total, share := 0., 1/float32(3*count)
	for i := range im.Surface {
		s := &im.Surface[i]
		if s.Z <= 0 || im.Skip[i] {
			continue
		}
		c := s.Shade(&light[Levels][i])
		for k := range 3 {
			y, slope := im.tone(c[k])
			want, _ := im.tone(im.Want[i][k])
			d := y - want
			// An absolute error, rounded off near zero.
			r := sqrt(d*d + 1e-6)
			total += float64(r * share)
			g := d / r * share * slope
			back[i].Diffuse[k], back[i].Specular[k] = g*s.Body[k], g*s.Coat[k]
		}
	}
	if grad == nil {
		return total
	}
	// Slopes of the network's results. The variance and the brightness that
	// the edges depend on count as given.
	var slopes = make([][Outputs]float32, n)
	for l := Levels - 1; l >= 0; l-- {
		reach := 1 << l
		next := make([]Light, n)
		for at := range back {
			a := &back[at]
			if im.Surface[at].Z <= 0 {
				continue
			}
			tot := sums[l][at]
			out, src, st := &light[l+1][at], light[l], &net[at]
			p := st.param[l*6:]
			own := &src[at]
			var level, tolerance [2]float32
			level[0], level[1] = luma(own.Diffuse), luma(own.Specular)
			for c := range 2 {
				tolerance[c] = 3*sqrt(max(own.Variance[c], 0)) + .002*float32(math.Abs(float64(level[c]))) + .00001
			}
			for i := range 3 {
				next[at].Diffuse[i] += a.Diffuse[i] / tot[0]
				next[at].Specular[i] += a.Specular[i] / tot[1]
			}
			x, y := at%im.W, at/im.W
			for k, o := range taps {
				w := weights[l][at][k]
				if w == [2]float32{} {
					continue
				}
				q := (y+o[1]*reach)*im.W + x + o[0]*reach
				other := &src[q]
				var by [2]float32 // slope by the tap's weight, times the weight
				for i := range 3 {
					next[q].Diffuse[i] += a.Diffuse[i] * w[0] / tot[0]
					next[q].Specular[i] += a.Specular[i] * w[1] / tot[1]
					by[0] += a.Diffuse[i] * (other.Diffuse[i] - out.Diffuse[i])
					by[1] += a.Specular[i] * (other.Specular[i] - out.Specular[i])
				}
				unlike := float32(0)
				for i, f := range st.features {
					d := f - net[q].features[i]
					unlike += d * d
				}
				m := [2]float32{luma(other.Diffuse), luma(other.Specular)}
				for c := range 2 {
					by[c] *= w[c] / tot[c]
					if by[c] == 0 {
						continue
					}
					u := p[c*3 : c*3+3]
					gap := float32(math.Abs(float64(m[c]-level[c]))) / tolerance[c]
					s := slopes[at][Features+l*6+c*3:]
					s[0] -= by[c] * gap * 16 * u[0]
					s[1] -= by[c] * unlike * 64 * u[1]
					s[2] += by[c] / u[2]
					pull := -by[c] * 64 * u[1] * u[1]
					for i, f := range st.features {
						d := pull * (f - net[q].features[i])
						slopes[at][i] += d
						slopes[q][i] -= d
					}
				}
			}
		}
		back = next
	}
	for at := range slopes {
		if s := &net[at]; s.have {
			g := &slopes[at]
			for i, v := range s.features {
				g[i] *= 1 - v*v
			}
			for i, v := range s.param {
				g[Features+i] *= v * (1 - v)
			}
			m.back(s, g, grad)
		}
	}
	return total
}

// back carries one pixel's slopes through the layers.
func (m *Model) back(s *state, g *[Outputs]float32, grad *Model) {
	var h, one [Hidden]float32
	down := func(at int, slopes, in, below []float32) {
		n := len(in)
		for i, v := range slopes {
			if v == 0 {
				continue
			}
			w, d := m[at+i*(n+1):at+(i+1)*(n+1)], grad[at+i*(n+1):at+(i+1)*(n+1)]
			for j, x := range in {
				d[j] += v * x
			}
			d[n] += v
			if below != nil {
				for j := range in {
					below[j] += v * w[j]
				}
			}
		}
	}
	unbend := func(v []float32, by *[Hidden]float32) {
		for i := range v {
			if by[i] < 0 {
				v[i] *= .1
			}
		}
	}
	for i, v := range s.two {
		h[i] = bend(v)
	}
	for i, v := range s.one {
		one[i] = bend(v)
	}
	var two, first [Hidden]float32
	down(atThird, g[:], h[:], two[:])
	unbend(two[:], &s.two)
	down(atSecond, two[:], one[:], first[:])
	unbend(first[:], &s.one)
	down(0, first[:], s.in[:], nil)
}

// Train fits a model to random crops of pictures with Adam (Kingma and Ba 2015). The same
// seed and pictures give the same model on one kind of processor. report is
// called every hundred steps with the mean loss since the last call, as a
// share of the untrained filter's.
func Train(m *Model, images []*Image, steps, batch, crop int, rate float64, seed uint64, report func(step int, loss float64)) {
	r := rand.New(rand.NewPCG(seed, 2))
	var first, second [Floats]float64
	// Pictures of one frame are far noisier than those of many. Count each
	// in proportion to what the untrained filter leaves, or the noisiest
	// would decide everything.
	weight := make([]float64, len(images))
	var group sync.WaitGroup
	slots := make(chan struct{}, batch)
	for i, im := range images {
		group.Go(func() {
			slots <- struct{}{}
			weight[i] = 1 / (m.Loss(im, nil) + 1e-3)
			<-slots
		})
	}
	group.Wait()
	grads, losses, scales := make([]Model, batch), make([]float64, batch), make([]float64, batch)
	sum := 0.
	var order []int
	for step := 1; step <= steps; step++ {
		var wg sync.WaitGroup
		for b := range batch {
			if len(order) == 0 {
				order = r.Perm(len(images))
			}
			im := images[order[0]].crop(r, crop)
			scales[b] = weight[order[0]]
			order = order[1:]
			wg.Go(func() {
				grads[b] = Model{}
				losses[b] = m.Loss(im, &grads[b]) * scales[b]
			})
		}
		wg.Wait()
		for _, l := range losses {
			sum += l / float64(batch)
		}
		// Warm up, then follow half a cosine down.
		now := rate * min(1, float64(step)/100) * (.02 + .98*(.5+.5*math.Cos(math.Pi*float64(step)/float64(steps))))
		a, c := 1-math.Pow(.9, float64(step)), 1-math.Pow(.999, float64(step))
		for i := range m {
			g := 0.
			for b := range grads {
				g += float64(grads[b][i]) * scales[b] / float64(batch)
			}
			first[i] = .9*first[i] + .1*g
			second[i] = .999*second[i] + .001*g*g
			m[i] -= float32(now * first[i] / a / (math.Sqrt(second[i]/c) + 1e-9))
		}
		if step%100 == 0 && report != nil {
			report(step, sum/100)
			sum = 0
		}
	}
}

// Counted is how many pixels the loss and the error count.
func (im *Image) Counted() (n int) {
	for i := range im.Skip {
		if im.Surface[i].Z > 0 && !im.Skip[i] {
			n++
		}
	}
	return n
}
