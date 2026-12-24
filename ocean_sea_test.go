package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func testSea(t testing.TB, cfg SeaConfig) *Sea {
	t.Helper()
	s, err := NewSea(cfg, .4)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSeaConfig(t *testing.T) {
	for _, c := range []SeaConfig{{Wind: .5}, {Wind: 60}, {Fetch: 10}, {Peak: .2}, {Swell: 2}, {Depth: .1}, {Chop: 2},
		{Wind: float32(math.NaN())}, {FoamSeconds: 90}, {Foam: float32(math.Inf(1))}} {
		if _, err := NewSea(c, 0); err == nil {
			t.Error("accepted", c)
		}
	}
	if _, err := NewSea(SeaConfig{}, float32(math.NaN())); err == nil {
		t.Error("accepted a wind without direction")
	}
}

// The waves have the height that the JONSWAP spectrum gives for the wind.
func TestSeaHeightFollowsWind(t *testing.T) {
	last := float32(0)
	for _, c := range []struct{ wind, fetch float32 }{{5, 20e3}, {10, 100e3}, {15, 200e3}, {20, 300e3}} {
		s := testSea(t, SeaConfig{Wind: c.wind, Fetch: c.fetch})
		h := s.SignificantHeight()
		t.Logf("wind %g fetch %g: %.2f m high, %.0f m long", c.wind, c.fetch, h, s.PeakLength())
		// The integral of the spectrum is 0.305*alpha*g^2/top^4 for a peak
		// of 3.3 (Goda 2010, Random Seas and Design of Maritime Structures).
		u, f := float64(c.wind), float64(c.fetch)
		top := 22 * math.Cbrt(seaGravity*seaGravity/(u*f))
		want := 4 * seaGravity / (top * top) * math.Sqrt(.305*.076*math.Pow(u*u/(f*seaGravity), .22))
		if math.Abs(float64(h)/want-1) > .04 || h <= last {
			t.Errorf("wind %g: waves of %g m, want %g", c.wind, h, want)
		}
		last = h
		var sum float64
		const n = 200
		for i := range n * n {
			y := float64(s.Height(float64(i%n)*23.7, float64(i/n)*19.1, 50))
			sum += y * y
		}
		if got := 4 * math.Sqrt(sum/(n*n)); math.Abs(got/float64(h)-1) > .12 {
			t.Errorf("wind %g: the surface is %g m high, its spectrum %g", c.wind, got, h)
		}
	}
	shallow := testSea(t, SeaConfig{Wind: 15, Fetch: 200e3, Depth: 6})
	if h := shallow.SignificantHeight(); h > 3 {
		t.Error("6 m of water carries waves of", h)
	}
}

// The fast transform is the sum of waves that the spectrum lists.
func TestSeaTransform(t *testing.T) {
	s := testSea(t, SeaConfig{Seed: 3})
	const seconds = 4000.25
	g := s.at(seconds)
	for i := range g.grids {
		c, n := &s.cascades[i], seaQuerySide(i)
		for _, at := range [][2]int{{0, 0}, {5, 17}, {n - 1, n / 2}} {
			var want mgl32.Vec3
			sum := [3]float64{}
			reach := min(c.reach, n/2-1)
			for mz := -reach; mz <= reach; mz++ {
				for mx := -reach; mx <= reach; mx++ {
					m := c.modes[(mz+seaSize)%seaSize*seaSize+(mx+seaSize)%seaSize]
					if m.turns == 0 {
						continue
					}
					p := 2 * math.Pi * (float64(mx*at[0]+mz*at[1])/float64(n) - math.Mod(float64(m.turns)*seconds/seaPeriod, 1))
					sin, cos := math.Sincos(p)
					// h0*e^(ip) and its mirror wave's conjugate.
					re, im := 2*(float64(m.re)*cos-float64(m.im)*sin), 2*(float64(m.re)*sin+float64(m.im)*cos)
					x, z := c.cos*float64(mx)-c.sin*float64(mz), c.sin*float64(mx)+c.cos*float64(mz)
					k := math.Hypot(x, z)
					sum[1] += re
					sum[0] -= im * x / k
					sum[2] -= im * z / k
				}
			}
			want = mgl32.Vec3{float32(sum[0]), float32(sum[1]), float32(sum[2])}
			if got := g.grids[i][at[1]*n+at[0]]; got.Sub(want).Len() > 2e-4 {
				t.Fatalf("cascade %d at %v: %v, want %v", i, at, got, want)
			}
		}
	}
}

// A sea repeats for a time and a seed, runs with the wind and does not tile.
func TestSeaDeterminism(t *testing.T) {
	sideBySide(t)
	a, b, c := testSea(t, SeaConfig{Seed: 7}), testSea(t, SeaConfig{Seed: 7}), testSea(t, SeaConfig{Seed: 8})
	differs, repeated, all := 0., 0., 0.
	with, against := 0., 0.
	sin, cos := math.Sincos(.4)
	const dt = .5
	speed := math.Sqrt(seaGravity * float64(a.PeakLength()) / (2 * math.Pi))
	for i := range 400 {
		x, z := float64(i)*31.7, float64(i%20)*57.3
		_ = b.Height(x, z, 3) // another time first
		y := a.Height(x, z, 12)
		if y != b.Height(x, z, 12) {
			t.Fatal("the same sea differs")
		}
		other := float64(c.Height(x, z, 12) - y)
		differs += other * other
		tile := float64(a.Height(x+a.cascades[0].cos*a.cascades[0].length, z+a.cascades[0].sin*a.cascades[0].length, 12) - y)
		repeated += tile * tile
		all += float64(y * y)
		d := speed * dt
		w, l := float64(a.Height(x+cos*d, z+sin*d, 12+dt)-y), float64(a.Height(x-cos*d, z-sin*d, 12+dt)-y)
		with, against = with+w*w, against+l*l
	}
	if differs < all {
		t.Error("the seed changes little", differs, all)
	}
	if repeated < .5*all {
		t.Error("the sea repeats after one tile", repeated, all)
	}
	if with > .4*against {
		t.Error("the waves do not follow the wind", with, against)
	}
}

// A wave that passes over the camera puts it under water.
func TestOceanImmerse(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	o, err := r.NewOcean(OceanConfig{Amplitude: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	under, over := 0, 0
	for i := range 20 {
		var p gfx.FramePacket
		f := OceanFrame{Seconds: float64(i) * .7}
		if err := o.Append(&p, f); err != nil {
			t.Fatal(err)
		}
		y, _ := o.HeightAt(3, 4)
		eye := mgl32.Vec3{3, .4, 4}
		o.Immerse(&p, f, eye)
		c := p.Environment.Climate
		if c.WaterLevel != y || (y > .6) && c.Submerged != 1 || (y < .2) && c.Submerged != 0 {
			t.Fatal(y, c.WaterLevel, c.Submerged)
		}
		if c.Submerged > .5 {
			under++
		} else {
			over++
		}
	}
	if under == 0 || over == 0 {
		t.Error("the waves never cross the eye", under, over)
	}
}

func BenchmarkSeaQuery(b *testing.B) {
	s := testSea(b, SeaConfig{})
	for i := range b.N {
		s.Height(0, 0, float64(i)/60)
	}
}
