package render

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/go-gl/mathgl/mgl32"
)

// SeaConfig describes waves raised by wind. The waves follow the TMA
// spectrum (Bouws et al. 1985, Similarity of the wind wave spectrum in
// finite depth water): JONSWAP, corrected for the depth. They spread around
// the wind as Hasselmann et al. measured (1980). Zero fields take defaults.
type SeaConfig struct {
	Wind  float32 // speed 10 m above the water, in metres per second: 1 to 40, 9 by default
	Fetch float32 // metres of open water upwind: 1 km to 5000 km, 150 km by default
	Depth float32 // mean depth of the open water in metres, 0 for deep. Shores are separate: see OceanFrame.Bed
	Peak  float32 // how far the strongest waves stand out: 1 for an old sea to 7, 3.3 by default
	// Swell lines the longest waves up into parallel crests, from 0 to 1.
	Swell float32
	// Chop sharpens crests by moving the water sideways: 1 is physical, and
	// the default, 1.5 the most. A negative value leaves round waves.
	Chop float32
	// Foam scales how much of the sea breaks, 1 by default. A negative
	// value leaves the open sea without foam.
	Foam float32
	// FoamSeconds is how long foam takes to dissolve: 0.5 to 20, 6 by default.
	FoamSeconds float32
	Seed        uint64
}

const (
	seaSize     = 256  // side of a cascade, as in shaders/sea_data.wgsl
	seaCascades = 5    // likewise
	seaLevels   = 6    // likewise
	seaPeriod   = 1024 // seconds after which the sea repeats
	seaTicks    = 8    // foam steps in a second
	seaGravity  = 9.81
	seaCapacity = seaSize * seaSize

	// The CPU's surface leaves out waves shorter than about a metre: the
	// finest cascade, and all but this many modes of the two before it.
	seaCoarse  = 64
	seaQueried = 4
)

// Turns of the cascades' lattices. No two share an axis or a period, so the
// sum of their tiles does not repeat.
var seaTurns = [seaCascades]float64{.31, -.84, 1.17, -.29, .73}

// Sea is a wind sea over an endless plane. It needs no renderer, so a server
// can float boats on the waves its players see. The same configuration,
// angle and time always give the same surface. Its methods may be called
// from several goroutines.
type Sea struct {
	cfg      SeaConfig
	wind     float64
	height   float64 // significant wave height
	peak     float64 // length of the strongest waves
	cascades [seaCascades]seaCascade
	state    atomic.Pointer[seaState]
	evaluate sync.Mutex
}

type seaCascade struct {
	length   float64
	cos, sin float64
	// modes holds h0 of every wave, row by row, and the whole number of
	// turns it makes in seaPeriod.
	modes   []seaMode
	reach   int     // no mode beyond this index has energy
	squeeze float64 // RMS of the horizontal compression
	pace    float64 // turns in a second of the waves that compress it
	lost    [seaLevels + 1]float64
}

type seaMode struct{ re, im, turns float32 }

func (c *SeaConfig) normalize() error {
	for _, f := range []struct {
		name       string
		v          *float32
		def, lo, h float32
	}{
		{"Wind", &c.Wind, 9, 1, 40}, {"Fetch", &c.Fetch, 150e3, 1e3, 5e6}, {"Peak", &c.Peak, 3.3, 1, 7},
		{"FoamSeconds", &c.FoamSeconds, 6, .5, 20},
	} {
		*f.v = cmp.Or(*f.v, f.def)
		if !(*f.v >= f.lo && *f.v <= f.h) {
			return fmt.Errorf("render: sea %s must be between %g and %g", f.name, f.lo, f.h)
		}
	}
	if c.Depth != 0 && !(c.Depth >= .5 && c.Depth <= 12000) || !(c.Swell >= 0 && c.Swell <= 1) || !(c.Chop <= 1.5) || !(c.Foam <= 10) {
		return fmt.Errorf("render: invalid sea depth, swell, chop or foam")
	}
	c.Chop, c.Foam = max(0, cmp.Or(c.Chop, 1)), max(0, cmp.Or(c.Foam, 1))
	return nil
}

// NewSea makes a sea whose wind blows along angle, in radians in XZ.
func NewSea(cfg SeaConfig, angle float32) (*Sea, error) { return newSea(cfg, angle, 1) }

func newSea(cfg SeaConfig, angle, amplitude float32) (*Sea, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if !(math.Abs(float64(angle)) < 1e6) || !(amplitude >= 0 && amplitude <= 10) {
		return nil, fmt.Errorf("render: invalid sea angle or amplitude")
	}
	s := &Sea{cfg: cfg, wind: float64(angle)}
	u, depth := float64(cfg.Wind), cmp.Or(float64(cfg.Depth), 12000)
	// Waves stop growing once they outrun the wind (Pierson and Moskowitz 1964).
	grown := math.Pow(22, 3) * seaGravity * seaGravity / (u * math.Pow(.855*seaGravity/u, 3))
	fetch := min(float64(cfg.Fetch), grown)
	top := 22 * math.Cbrt(seaGravity*seaGravity/(u*fetch))
	alpha := .076 * math.Pow(u*u/(fetch*seaGravity), .22)
	s.peak = 2 * math.Pi / wavenumber(top, depth)

	length := min(max(14*s.peak, 180), 2800)
	for i, share := range [seaCascades]float64{1, .382, .382 / 7, .382 * .618 / 7, .382 * .618 / 37} {
		c := &s.cascades[i]
		c.length = length * share
		c.sin, c.cos = math.Sincos(seaTurns[i])
	}
	// Each cascade carries a band of waves. Where bands overlap they share
	// the energy, so that every wave runs on two lattices.
	band := func(i int, k float64) float64 {
		m := k * s.cascades[i].length / (2 * math.Pi)
		lo, hi := [2]float64{5, 9}, [2]float64{45, 70}
		switch i {
		case 0:
			lo = [2]float64{.4, .9}
		case 1:
			lo = [2]float64{4, 8}
		case seaCascades - 1:
			hi = [2]float64{85, 120}
		}
		return ramp(math.Log(lo[0]), math.Log(lo[1]), math.Log(m)) * (1 - ramp(hi[0], hi[1], m))
	}
	var variance float64
	for i := range s.cascades {
		c := &s.cascades[i]
		c.modes = make([]seaMode, seaCapacity)
		rng := rand.New(rand.NewPCG(cfg.Seed, uint64(i)+0x5ea))
		step := 2 * math.Pi / c.length
		var slope, kept [seaLevels + 1]float64
		for z := range seaSize {
			for x := range seaSize {
				re, im := rng.NormFloat64(), rng.NormFloat64()
				mx, mz := seaIndex(x), seaIndex(z)
				if mx == 0 && mz == 0 {
					continue
				}
				kx, kz := step*(c.cos*float64(mx)-c.sin*float64(mz)), step*(c.sin*float64(mx)+c.cos*float64(mz))
				k := math.Hypot(kx, kz)
				mine := band(i, k)
				if mine <= 0 {
					continue
				}
				var all float64
				for j := range s.cascades {
					w := band(j, k)
					all += w * w
				}
				energy := s.spectrum(kx, kz, k, top, alpha, depth) * step * step * mine * mine / all
				energy *= float64(amplitude) * float64(amplitude)
				a := math.Sqrt(energy) / 2
				turns := max(1, math.Round(waveSpeed(k, depth)*seaPeriod/(2*math.Pi)))
				c.modes[z*seaSize+x] = seaMode{float32(re * a), float32(im * a), float32(turns)}
				c.reach = max(c.reach, mx, -mx, mz, -mz)
				variance += energy
				c.squeeze += energy * k * k
				c.pace += energy * k * k * turns * turns
				// What averaging texels in pairs leaves of this wave.
				left := 1.
				for l := range kept {
					slope[l] += energy * k * k
					kept[l] += energy * k * k * left * left
					w := math.Pi / seaSize * float64(int(1)<<l)
					left *= math.Cos(w*float64(mx)) * math.Cos(w*float64(mz))
				}
			}
		}
		c.pace = math.Sqrt(c.pace/max(1e-30, c.squeeze)) / seaPeriod
		c.squeeze = math.Sqrt(c.squeeze) * float64(cfg.Chop)
		for l := range c.lost {
			c.lost[l] = max(0, slope[l]-kept[l]) / 2
		}
		c.lost[seaLevels] = slope[0] / 2 // levels end here, and the waves with them
	}
	s.height = 4 * math.Sqrt(variance)
	return s, nil
}

func seaIndex(i int) int {
	if i >= seaSize/2 {
		return i - seaSize
	}
	return i
}

func ramp(a, b, x float64) float64 {
	t := min(1, max(0, (x-a)/(b-a)))
	return t * t * (3 - 2*t)
}

// waveSpeed is the angular frequency of waves of wavenumber k, with the
// surface tension that drives the shortest ones.
func waveSpeed(k, depth float64) float64 {
	return math.Sqrt((seaGravity*k + 7.4e-5*k*k*k) * math.Tanh(k*depth))
}

// wavenumber inverts the dispersion of gravity waves.
func wavenumber(w, depth float64) float64 {
	k := w * w / seaGravity
	for range 40 {
		k = (k + w*w/(seaGravity*math.Tanh(k*depth))) / 2
	}
	return k
}

// spectrum is the variance of the height per unit of wavenumber area
// (Horvath 2015, Empirical directional wave spectra for computer graphics).
func (s *Sea) spectrum(kx, kz, k, top, alpha, depth float64) float64 {
	th := math.Tanh(k * depth)
	w := math.Sqrt(seaGravity * k * th)
	slope := seaGravity * (th + k*depth*(1-th*th)) / (2 * w)
	width := .07
	if w > top {
		width = .09
	}
	d := (w - top) / (width * top)
	energy := alpha * seaGravity * seaGravity / math.Pow(w, 5) * math.Exp(-1.25*math.Pow(top/w, 4)) *
		math.Pow(float64(s.cfg.Peak), math.Exp(-d*d/2))
	switch h := w * math.Sqrt(depth/seaGravity); {
	case h <= 1:
		energy *= h * h / 2
	case h < 2:
		energy *= 1 - (2-h)*(2-h)/2
	}
	spread := 6.97 * math.Pow(w/top, 4.06)
	if w > top {
		spread = 9.77 * math.Pow(w/top, -2.33-1.45*(float64(s.cfg.Wind)*top/seaGravity-1.17))
	}
	swell := float64(s.cfg.Swell)
	spread = min(200, spread+16*math.Tanh(top/w)*swell*swell)
	a, _ := math.Lgamma(spread + 1)
	b, _ := math.Lgamma(2*spread + 1)
	norm := math.Exp((2*spread-1)*math.Ln2+2*a-b) / math.Pi
	turn := math.Atan2(kz, kx) - s.wind
	return energy * slope / k * norm * math.Pow(math.Abs(math.Cos(turn/2)), 2*spread)
}

// SignificantHeight is the mean height, from trough to crest, of the highest
// third of the waves, in metres. PeakLength is the length of the strongest.
func (s *Sea) SignificantHeight() float32 { return float32(s.height) }

// PeakLength is the length in metres of the waves with the most energy.
func (s *Sea) PeakLength() float32 { return float32(s.peak) }

// seaState is the surface at one time, as the CPU knows it.
type seaState struct {
	seconds float64
	grids   [seaQueried][]mgl32.Vec3 // displacement
}

func seaQuerySide(i int) int {
	if i >= 2 {
		return seaCoarse
	}
	return seaSize
}

// at returns the surface at a time, which it keeps until asked for another.
func (s *Sea) at(seconds float64) *seaState {
	if g := s.state.Load(); g != nil && g.seconds == seconds {
		return g
	}
	s.evaluate.Lock()
	defer s.evaluate.Unlock()
	if g := s.state.Load(); g != nil && g.seconds == seconds {
		return g
	}
	g := &seaState{seconds: seconds}
	for i := range g.grids {
		s.surface(g, i)
	}
	s.state.Store(g)
	return g
}

// seaPhase is how far into its period the sea is, from 0 to 1.
func seaPhase(seconds float64) float64 {
	t := math.Mod(seconds, seaPeriod) / seaPeriod
	if t < 0 {
		t++
	}
	return t
}

func (s *Sea) surface(g *seaState, i int) {
	c, n := &s.cascades[i], seaQuerySide(i)
	reach := min(c.reach, n/2-1)
	a, b := make([]complex64, n*n), make([]complex64, n*n)
	phase, chop := seaPhase(g.seconds), float32(s.cfg.Chop)
	seaRows(2*reach+1, func(j int) {
		mz := j - reach
		row := (mz + n) % n * n
		for mx := -reach; mx <= reach; mx++ {
			m := &c.modes[(mz+seaSize)%seaSize*seaSize+(mx+seaSize)%seaSize]
			o := &c.modes[(seaSize-mz)%seaSize*seaSize+(seaSize-mx)%seaSize]
			if m.turns == 0 {
				continue
			}
			sin, cos := math.Sincos(2 * math.Pi * math.Mod(float64(m.turns)*phase, 1))
			turn := complex(float32(cos), -float32(sin))
			h := complex(m.re, m.im)*turn + complex(o.re, -o.im)*complex(real(turn), -imag(turn))
			x, z := float32(c.cos*float64(mx)-c.sin*float64(mz)), float32(c.sin*float64(mx)+c.cos*float64(mz))
			inv := chop / float32(math.Hypot(float64(x), float64(z)))
			// The sideways parts are i*k/|k|*h. i times the first goes into
			// the imaginary part of the height's transform.
			at := row + (mx+n)%n
			a[at] = h - h*complex(x*inv, 0)
			b[at] = h * complex(0, z*inv)
		}
		seaFFT(a[row:row+n], n, 1)
		seaFFT(b[row:row+n], n, 1)
	})
	out := make([]mgl32.Vec3, n*n)
	seaRows(n, func(x int) {
		seaFFT(a[x:], n, n)
		seaFFT(b[x:], n, n)
		for z := range n {
			k := z*n + x
			out[k] = mgl32.Vec3{imag(a[k]), real(a[k]), real(b[k])}
		}
	})
	g.grids[i] = out
}

func seaRows(n int, f func(int)) {
	workers := min(4, runtime.GOMAXPROCS(0))
	var group sync.WaitGroup
	for w := range workers {
		group.Go(func() {
			for i := w * n / workers; i < (w+1)*n/workers; i++ {
				f(i)
			}
		})
	}
	group.Wait()
}

var seaTwiddles = func() (t [seaSize / 2]complex64) {
	for i := range t {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / seaSize)
		t[i] = complex(float32(cos), float32(sin))
	}
	return
}()

// seaFFT sums v[m]*exp(2*pi*i*m*x/n) in place over every stride-th element.
func seaFFT(v []complex64, n, stride int) {
	var line [seaSize]complex64
	d := line[:n]
	for i := range d {
		d[i] = v[i*stride]
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			d[i], d[j] = d[j], d[i]
		}
	}
	for half := 1; half < n; half *= 2 {
		step := seaSize / (2 * half)
		for start := 0; start < n; start += 2 * half {
			lo, hi := d[start:start+half], d[start+half:start+2*half]
			for i := range lo {
				w, b := seaTwiddles[i*step], hi[i]
				b = complex(real(b)*real(w)-imag(b)*imag(w), real(b)*imag(w)+imag(b)*real(w))
				lo[i], hi[i] = lo[i]+b, lo[i]-b
			}
		}
	}
	for i := range d {
		v[i*stride] = d[i]
	}
}

// sample returns how far the waves move the water that rests at x, z.
// amount scales the long and the short cascades.
func (g *seaState) sample(s *Sea, x, z float64, amount [2]float32) (d mgl32.Vec3) {
	for i := range g.grids {
		c, n := &s.cascades[i], seaQuerySide(i)
		u, v := (c.cos*x+c.sin*z)/c.length, (c.cos*z-c.sin*x)/c.length
		u, v = (u-math.Floor(u))*float64(n), (v-math.Floor(v))*float64(n)
		x0, z0 := int(u), int(v)
		fx, fz := float32(u-float64(x0)), float32(v-float64(z0))
		x0, z0 = x0%n, z0%n
		x1, z1 := (x0+1)%n, (z0+1)%n
		t := g.grids[i]
		w := amount[min(1, i/2)]
		d = d.Add(t[z0*n+x0].Mul(w * (1 - fx) * (1 - fz))).Add(t[z0*n+x1].Mul(w * fx * (1 - fz))).
			Add(t[z1*n+x0].Mul(w * (1 - fx) * fz)).Add(t[z1*n+x1].Mul(w * fx * fz))
	}
	return d
}

// seaShoal is how much of the long and the short waves water of a depth
// carries (as sea_shoal in shaders/sea_data.wgsl).
func (s *Sea) shoal(depth float32) [2]float32 {
	return [2]float32{min(1, max(.02, .05+depth/(1.4*max(.5, float32(s.height))))), min(1, max(.05, .2+.8*depth))}
}

// Height returns the height of open water above its rest level at absolute
// coordinates, for a time in seconds. It leaves out waves shorter than about
// a metre: see Ocean.HeightAt for how far that is from the drawn surface.
func (s *Sea) Height(x, z, seconds float64) float32 {
	_, y := s.at(seconds).find(s, x, z, func(float64, float64) [2]float32 { return [2]float32{1, 1} })
	return y
}

// find looks for the water that the waves moved over x, z, and returns where
// it came from and its height.
func (g *seaState) find(s *Sea, x, z float64, amount func(x, z float64) [2]float32) ([2]float64, float32) {
	at := [2]float64{x, z}
	var d mgl32.Vec3
	for range 8 {
		d = g.sample(s, at[0], at[1], amount(at[0], at[1]))
		next := [2]float64{x - float64(d[0]), z - float64(d[2])}
		if math.Abs(next[0]-at[0])+math.Abs(next[1]-at[1]) < 1e-3 {
			break
		}
		// Half steps settle where a crest is about to fold.
		at[0], at[1] = (at[0]+next[0])/2, (at[1]+next[1])/2
	}
	return at, d[1]
}
