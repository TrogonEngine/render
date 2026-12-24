package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
)

// The light that round drops and six-sided ice crystals send each way, by
// tracing rays of 31 colours through them. Fresnel's equations say how much
// is reflected at each face. The dark band between the rainbows and the
// sharp inner edge of the halo come out by themselves.

const (
	opticsWidth = 512                     // angles in a table
	opticsReach = 64 * math.Pi / 180      // the largest one
	sunBlur     = .53 * math.Pi / 180 / 2 // half the sun's disc
	// Small and flawed crystals blur what they show.
	iceBlur    = sunBlur + .45*math.Pi/180
	opticsRows = 4 // rainbow, halo, dogs of the sun and of the moon
)

type opticsTable [opticsWidth]mgl32.Vec3

// eachColor calls f with wavelengths in nanometres and the linear colour
// each adds. They sum to white. The curves are those of C. Wyman et al.,
// "Simple Analytic Approximations to the CIE XYZ Color Matching Functions",
// JCGT 2013.
func eachColor(f func(nm float64, color mgl32.Vec3)) {
	lobe := func(x, mean, low, high float64) float64 {
		t := (x - mean) * high
		if x < mean {
			t = (x - mean) * low
		}
		return math.Exp(-.5 * t * t)
	}
	var colors [31]mgl32.Vec3
	var sum mgl32.Vec3
	for i := range colors {
		l := 400 + 10*float64(i)
		x := 1.056*lobe(l, 599.8, .0264, .0323) + .362*lobe(l, 442, .0624, .0374) - .065*lobe(l, 501.1, .049, .0382)
		y := .821*lobe(l, 568.8, .0213, .0247) + .286*lobe(l, 530.9, .0613, .0322)
		z := 1.217*lobe(l, 437, .0845, .0278) + .681*lobe(l, 459, .0385, .0725)
		colors[i] = mgl32.Vec3{float32(3.2406*x - 1.5372*y - .4986*z), float32(-.9689*x + 1.8758*y + .0415*z), float32(.0557*x - .204*y + 1.057*z)}
		sum = sum.Add(colors[i])
	}
	for i, c := range colors {
		f(400+10*float64(i), mgl32.Vec3{c[0] / sum[0], c[1] / sum[1], c[2] / sum[2]})
	}
}

// fresnel returns the shares of light reflected in the two polarisations
// where it goes from index 1 to n under the angles i and r.
func fresnel(i, r, n float64) (s, p float64) {
	ci, cr := math.Cos(i), math.Cos(r)
	s, p = (ci-n*cr)/(ci+n*cr), (n*ci-cr)/(n*ci+cr)
	return s * s, p * p
}

func waterIndex(nm float64) float64 { return 1.3244 + 3046/(nm*nm) }
func iceIndex(nm float64) float64   { return 1.3015 + 2900/(nm*nm) }

// spread is a histogram over angles, one for each channel.
type spread [opticsWidth][3]float64

func (h *spread) add(angle, energy float64, c mgl32.Vec3) {
	x := angle/opticsReach*opticsWidth - .5
	i := int(math.Floor(x))
	f := x - float64(i)
	for k, w := range [2]float64{1 - f, f} {
		if j := i + k; j >= 0 && j < opticsWidth {
			for ch := range 3 {
				h[j][ch] += w * energy * float64(c[ch])
			}
		}
	}
}

// table blurs the energies by a disc, the sun's or a wider one, and divides them by the solid
// angle, or whatever size gives, of their bins.
func (h *spread) table(blur float64, size func(angle float64) float64) *opticsTable {
	const bin = opticsReach / opticsWidth
	reach := int(math.Ceil(blur / bin))
	out := new(opticsTable)
	for i := range out {
		var sum [3]float64
		var weight float64
		for d := -reach; d <= reach; d++ {
			t := float64(d) * bin / blur
			if t*t >= 1 {
				continue
			}
			w := math.Sqrt(1 - t*t)
			weight += w
			if j := i + d; j >= 0 && j < opticsWidth {
				for ch := range 3 {
					sum[ch] += w * h[j][ch]
				}
			}
		}
		at := (float64(i) + .5) * bin
		for ch := range 3 {
			// Pure colours lie outside what a screen shows.
			out[i][ch] = float32(max(0, sum[ch]/weight/size(at)))
		}
	}
	return out
}

func ringSize(angle float64) float64 {
	// Relative to the sphere, so that even scattering is 1.
	return math.Sin(angle) * opticsReach / opticsWidth / 2
}

// rainbowTable is the phase function of rain around the point opposite the
// light, for rays reflected once and twice inside a drop.
func rainbowTable() *opticsTable {
	var h spread
	const rays = 6000
	eachColor(func(nm float64, c mgl32.Vec3) {
		n := waterIndex(nm)
		for k := range rays {
			b := (float64(k) + .5) / rays
			i, r := math.Asin(b), math.Asin(b/n)
			s, p := fresnel(i, r, n)
			for inside := 1; inside <= 2; inside++ {
				turn := 2*(i-r) + float64(inside)*(math.Pi-2*r)
				turn = math.Abs(math.Remainder(turn, 2*math.Pi))
				through := .5 * ((1-s)*(1-s)*math.Pow(s, float64(inside)) + (1-p)*(1-p)*math.Pow(p, float64(inside)))
				h.add(math.Pi-turn, 2*b/rays*through, c)
			}
		}
	})
	return h.table(sunBlur, ringSize)
}

// refractIn bends a unit ray d at a face with the unit normal m against it.
// It reports false for a ray that is reflected whole.
func refractIn(d, m [3]float64, n float64) (out [3]float64, cosIn, cosOut float64, ok bool) {
	cosIn = -(d[0]*m[0] + d[1]*m[1] + d[2]*m[2])
	k := 1 - (1-cosIn*cosIn)/(n*n)
	if cosIn <= 0 || k <= 0 {
		return out, 0, 0, false
	}
	cosOut = math.Sqrt(k)
	for i := range out {
		out[i] = d[i]/n + (cosIn/n-cosOut)*m[i]
	}
	return out, cosIn, cosOut, true
}

// prism follows a ray through two faces of ice with outward normals a and
// b. It returns its share of the light that falls on a face held square to
// it, and the way it leaves.
func prism(d, a, b [3]float64, n float64) (out [3]float64, energy float64) {
	in, c0, c1, ok := refractIn(d, a, n)
	if !ok {
		return out, 0
	}
	s0, p0 := fresnel(math.Acos(c0), math.Acos(c1), n)
	back := [3]float64{-b[0], -b[1], -b[2]}
	out, c2, c3, ok := refractIn(in, back, 1/n)
	if !ok {
		return out, 0
	}
	s1, p1 := fresnel(math.Acos(c2), math.Acos(c3), 1/n)
	// The second face takes in a narrower beam at a slant.
	return out, c0 * min(1, c2/c1) * .5 * ((1-s0)*(1-s1) + (1-p0)*(1-p1))
}

// haloTable is the phase function of ice crystals that tumble, around the
// light: rays through faces 60 degrees apart make the ring of 22 degrees,
// and those through a side and an end that of 46.
func haloTable() *opticsTable {
	var h spread
	const turns, tilts = 96, 160
	type pair struct {
		a, b   [3]float64
		weight float64
	}
	sin60 := math.Sqrt(3) / 2
	pairs := []pair{{[3]float64{0, 0, 1}, [3]float64{sin60, 0, -.5}, 1}, {[3]float64{0, 0, 1}, [3]float64{1, 0, 0}, .25}}
	eachColor(func(nm float64, c mgl32.Vec3) {
		n := iceIndex(nm)
		for t := range tilts {
			// Seen from the crystal the light comes from everywhere.
			z := -1 + 2*(float64(t)+.5)/tilts
			for u := range turns {
				at := 2 * math.Pi * (float64(u) + float64(t%7)/7) / turns
				r := math.Sqrt(1 - z*z)
				d := [3]float64{r * math.Cos(at), r * math.Sin(at), z}
				for _, q := range pairs {
					if out, e := prism(d, q.a, q.b, n); e > 0 {
						turn := math.Acos(min(1, d[0]*out[0]+d[1]*out[1]+d[2]*out[2]))
						h.add(turn, 6*q.weight*e/(turns*tilts), c)
					}
				}
			}
		}
	})
	return h.table(iceBlur, ringSize)
}

// sunDogTable is the light of flat crystals that float level, by the angle
// around the vertical from the light, for a light at an elevation. They
// send it out at the elevation it came from.
func sunDogTable(elevation float64) *opticsTable {
	var h spread
	const turns = 3000
	ch, sh := math.Cos(elevation), math.Sin(elevation)
	if ch > .02 {
		sin60 := math.Sqrt(3) / 2
		eachColor(func(nm float64, c mgl32.Vec3) {
			n := iceIndex(nm)
			for u := range turns {
				at := 2 * math.Pi * (float64(u) + .5) / turns
				d := [3]float64{ch * math.Cos(at), -sh, ch * math.Sin(at)}
				out, e := prism(d, [3]float64{0, 0, 1}, [3]float64{sin60, 0, -.5}, n)
				if e <= 0 {
					continue
				}
				flat := (d[0]*out[0] + d[2]*out[2]) / math.Max(math.Hypot(d[0], d[2])*math.Hypot(out[0], out[2]), 1e-9)
				h.add(math.Acos(min(1, flat)), 6*e/turns, c)
			}
		})
	}
	return h.table(iceBlur, func(float64) float64 { return opticsReach / opticsWidth })
}
