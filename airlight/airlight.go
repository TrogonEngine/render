// Package airlight computes how a [gfx.Air] filters and scatters sunlight.
// It makes the two tables the renderer draws the sky from, and answers on
// the CPU what a game or the renderer needs to know: the colour of the sun
// at a height, and the light of the sky.
//
// The method is that of S. Hillaire, "A Scalable and Production Ready Sky
// and Atmosphere Rendering Technique", EGSR 2020, with the transmittance
// table's mapping by E. Bruneton and F. Neyret, "Precomputed Atmospheric
// Scattering", EGSR 2008. Lengths are in kilometres.
package airlight

import (
	"math"
	"runtime"
	"sync"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Sizes of the tables, which shaders/air.wgsl knows too.
const (
	ThroughWidth, ThroughHeight = 256, 64
	SpreadSize                  = 32
)

type vec = [3]float64

// Tables are what light does in one kind of air. They do not depend on the
// sun, so a game keeps them for as long as the air stays the same. They are
// safe for concurrent use.
type Tables struct {
	Air gfx.Air // resolved
	// Through is the share of light that crosses the air from a height
	// (rows) in a direction (columns) to space.
	Through []mgl32.Vec3
	// Spread is the light scattered more than once, for a sun of irradiance
	// 1, by the height of the sun (columns) and of the point (rows).
	Spread []mgl32.Vec3

	radius, top                float64
	rayleigh, haze, hazeLoss   vec
	ozone, ground              vec
	airFall, hazeFall, hazeDir float64
}

// New makes the tables of a, in some 20 ms of processor time spread over the
// processors.
func New(a gfx.Air) *Tables {
	a = a.Resolved()
	t := &Tables{Air: a, radius: float64(a.Radius), top: float64(a.Thickness),
		airFall: 1 / float64(a.AirHeight), hazeFall: 1 / float64(a.HazeDeep), hazeDir: float64(a.Anisotropy)}
	d := float64(a.Density)
	for i := range 3 {
		t.rayleigh[i] = d * float64(a.Rayleigh[i])
		t.haze[i] = d * float64(a.Haze) * float64(a.HazeScatter[i])
		t.hazeLoss[i] = t.haze[i] + d*float64(a.Haze)*float64(a.HazeAbsorb[i])
		t.ozone[i] = d * float64(a.Ozone[i])
		t.ground[i] = float64(a.Ground[i])
	}
	t.Through = make([]mgl32.Vec3, ThroughWidth*ThroughHeight)
	rows(ThroughHeight, func(y int) {
		for x := range ThroughWidth {
			h, mu := t.throughAt((float64(x)+.5)/ThroughWidth, (float64(y)+.5)/ThroughHeight)
			t.Through[y*ThroughWidth+x] = narrow(t.cross(h, mu))
		}
	})
	t.Spread = make([]mgl32.Vec3, SpreadSize*SpreadSize)
	rows(SpreadSize, func(y int) {
		for x := range SpreadSize {
			mu := (float64(x)/(SpreadSize-1))*2 - 1
			h := t.top * math.Pow(float64(y)/(SpreadSize-1), 2)
			t.Spread[y*SpreadSize+x] = narrow(t.scatterAgain(min(max(h, 1e-3), t.top-1e-3), mu))
		}
	})
	return t
}

// rows runs f over n rows on all processors.
func rows(n int, f func(int)) {
	var wg sync.WaitGroup
	workers := min(n, runtime.GOMAXPROCS(0))
	for w := range workers {
		wg.Go(func() {
			for i := w; i < n; i += workers {
				f(i)
			}
		})
	}
	wg.Wait()
}

func narrow(v vec) mgl32.Vec3 { return mgl32.Vec3{float32(v[0]), float32(v[1]), float32(v[2])} }

// medium is what the air at height h scatters and takes away.
func (t *Tables) medium(h float64) (rayleigh, haze, loss vec) {
	a, m := math.Exp(-h*t.airFall), math.Exp(-h*t.hazeFall)
	o := max(0, 1-math.Abs(h-25)/15)
	for i := range 3 {
		rayleigh[i] = t.rayleigh[i] * a
		haze[i] = t.haze[i] * m
		loss[i] = rayleigh[i] + t.hazeLoss[i]*m + t.ozone[i]*o
	}
	return
}

// reach is how far a ray from height h goes before it leaves the air, and
// whether it meets the planet first. mu is the cosine to the zenith. The
// differences of squares are factored, which keeps heights of a metre.
func (t *Tables) reach(h, mu float64) (d float64, ground bool) {
	r := t.radius + h
	if mu < 0 {
		if disc := r*r*mu*mu - h*(2*t.radius+h); disc >= 0 {
			return max(0, -r*mu-math.Sqrt(disc)), true
		}
	}
	return max(0, -r*mu+math.Sqrt(max(0, r*r*mu*mu+(t.top-h)*(2*t.radius+t.top+h)))), false
}

// along is the height at distance d on a ray, and the cosine there to the
// zenith of a second direction whose cosine is nu to the ray and mus to the
// zenith of the start.
func (t *Tables) along(h, mu, d, mus, nu float64) (height, cos float64) {
	r := t.radius + h
	q := math.Sqrt(max(0, r*r+d*d+2*r*mu*d))
	return (d*d + 2*r*mu*d + h*(2*t.radius+h)) / (q + t.radius), (r*mus + d*nu) / q
}

// cross integrates the share of light that gets through from h to space.
func (t *Tables) cross(h, mu float64) vec {
	d, _ := t.reach(h, mu)
	const steps = 40
	var depth vec
	for i := range steps {
		at, _ := t.along(h, mu, d*(float64(i)+.5)/steps, 0, 0)
		_, _, loss := t.medium(at)
		for c := range 3 {
			depth[c] += loss[c] * d / steps
		}
	}
	return vec{math.Exp(-depth[0]), math.Exp(-depth[1]), math.Exp(-depth[2])}
}

// throughAt and throughUV map the transmittance table: columns by the
// distance to the top of the air, rows by that to the horizon.
func (t *Tables) throughAt(u, v float64) (h, mu float64) {
	whole := math.Sqrt(t.top * (2*t.radius + t.top))
	rho := whole * v
	r := math.Sqrt(rho*rho + t.radius*t.radius)
	h = r - t.radius
	least, most := t.top-h, rho+whole
	d := least + u*(most-least)
	if d <= 0 {
		return h, 1
	}
	return h, min(1, max(-1, (whole*whole-rho*rho-d*d)/(2*r*d)))
}

func (t *Tables) throughUV(h, mu float64) (u, v float64) {
	r := t.radius + h
	whole := math.Sqrt(t.top * (2*t.radius + t.top))
	rho := math.Sqrt(max(0, h*(2*t.radius+h)))
	d := max(0, -r*mu+math.Sqrt(max(0, r*r*mu*mu+(t.top-h)*(2*t.radius+t.top+h))))
	least, most := t.top-h, rho+whole
	return (d - least) / (most - least), rho / whole
}

func sample(tab []mgl32.Vec3, w, h int, x, y float64) vec {
	x, y = min(max(x, 0), float64(w-1)), min(max(y, 0), float64(h-1))
	x0, y0 := int(x), int(y)
	x1, y1 := min(x0+1, w-1), min(y0+1, h-1)
	fx, fy := x-float64(x0), y-float64(y0)
	var out vec
	for c := range 3 {
		a := float64(tab[y0*w+x0][c])*(1-fx) + float64(tab[y0*w+x1][c])*fx
		b := float64(tab[y1*w+x0][c])*(1-fx) + float64(tab[y1*w+x1][c])*fx
		out[c] = a*(1-fy) + b*fy
	}
	return out
}

// sunlight is the share of a light's rays that reach height h, zero behind
// the planet. size is the light's angular radius: its disc sets bit by bit.
func (t *Tables) sunlight(h, mus, size float64) vec {
	h = min(max(h, 0), t.top)
	r := t.radius + h
	horizon := -math.Sqrt(max(0, 1-(t.radius/r)*(t.radius/r)))
	shown := min(1, max(0, (mus-horizon)/max(2*size, 1e-5)+.5))
	shown *= shown * (3 - 2*shown)
	if shown == 0 {
		return vec{}
	}
	u, v := t.throughUV(h, max(mus, horizon))
	out := sample(t.Through, ThroughWidth, ThroughHeight, u*ThroughWidth-.5, v*ThroughHeight-.5)
	for c := range 3 {
		out[c] *= shown
	}
	return out
}

// spread looks the light of many scatterings up.
func (t *Tables) spread(h, mus float64) vec {
	return sample(t.Spread, SpreadSize, SpreadSize, (mus*.5+.5)*(SpreadSize-1), math.Sqrt(min(1, max(0, h/t.top)))*(SpreadSize-1))
}

const uniformPhase = 1 / (4 * math.Pi)

// scatterAgain sums the second and all later scatterings at height h by
// Hillaire's geometric series.
func (t *Tables) scatterAgain(h, mus float64) vec {
	const side, steps = 8, 20
	var light, again vec
	sinS := math.Sqrt(max(0, 1-mus*mus))
	for i := range side * side {
		mu := 1 - 2*(float64(i%side)+.5)/side
		phi := 2 * math.Pi * (float64(i/side) + .5) / side
		nu := mu*mus + math.Sqrt(1-mu*mu)*sinS*math.Cos(phi)
		d, ground := t.reach(h, mu)
		through := vec{1, 1, 1}
		for s := range steps {
			dt := d / steps
			at, cos := t.along(h, mu, (float64(s)+.3)*dt, mus, nu)
			ray, haze, loss := t.medium(at)
			sun := t.sunlight(at, cos, 0)
			for c := range 3 {
				sc := ray[c] + haze[c]
				step := math.Exp(-loss[c] * dt)
				part := through[c] * dt
				if loss[c] > 1e-12 {
					part = through[c] * (1 - step) / loss[c]
				}
				light[c] += part * sc * sun[c] * uniformPhase
				again[c] += part * sc
				through[c] *= step
			}
		}
		if ground {
			at, cos := t.along(h, mu, d, mus, nu)
			sun := t.sunlight(max(at, 0), cos, 0)
			for c := range 3 {
				light[c] += through[c] * sun[c] * max(cos, 0) * t.ground[c] / math.Pi
			}
		}
	}
	var out vec
	for c := range 3 {
		out[c] = light[c] / (side * side) / max(1e-3, 1-again[c]/(side*side))
	}
	return out
}

func (t *Tables) hazePhase(nu float64) float64 {
	g := t.hazeDir
	// Cornette and Shanks.
	return 3 / (8 * math.Pi) * (1 - g*g) * (1 + nu*nu) / ((2 + g*g) * math.Pow(max(1e-4, 1+g*g-2*g*nu), 1.5))
}

// Place returns which way is up at a point of the packet, and the height
// there over the planet's surface in kilometres.
func (t *Tables) Place(at mgl32.Vec3) (up mgl32.Vec3, height float64) {
	km := float64(t.Air.Scale) / 1000
	if !t.Air.Round {
		return mgl32.Vec3{0, 1, 0}, float64(at[1]-t.Air.SeaLevel) * km
	}
	var d vec
	for i := range d {
		d[i] = float64(at[i]) - float64(t.Air.Center[i])
	}
	r := math.Sqrt(d[0]*d[0] + d[1]*d[1] + d[2]*d[2])
	if r == 0 {
		return mgl32.Vec3{0, 1, 0}, -t.radius
	}
	return mgl32.Vec3{float32(d[0] / r), float32(d[1] / r), float32(d[2] / r)}, r*km - t.radius
}

// Sunlight is the colour of a sun or a moon whose light crosses the air to
// a point of the packet: white high in the sky, red as it sets, and nothing
// behind the planet. Its Color is that above the air.
func (t *Tables) Sunlight(at mgl32.Vec3, l gfx.DirectionalLight) mgl32.Vec3 {
	length := l.Direction.Len()
	if length == 0 {
		return mgl32.Vec3{}
	}
	angle := l.Angle
	if angle == 0 {
		angle = gfx.DefaultSunAngle
	}
	up, h := t.Place(at)
	through := t.sunlight(h, -float64(l.Direction.Dot(up)/length), float64(max(angle, 0))/2)
	for i := range 3 {
		l.Color[i] *= float32(through[i])
	}
	return l.Color
}

// Look is the light that comes to a point of the packet from a direction,
// without the sun's own disc, under a light above the air. Colours are
// those of [gfx.DirectionalLight]: what a white surface facing the light
// shows.
func (t *Tables) Look(from, toward mgl32.Vec3, light gfx.DirectionalLight) mgl32.Vec3 {
	if light.Direction.Len() == 0 || toward.Len() == 0 {
		return mgl32.Vec3{}
	}
	d, s := toward.Normalize(), light.Direction.Normalize().Mul(-1)
	up, h := t.Place(from)
	h = max(0, h)
	mu, mus, nu := float64(d.Dot(up)), float64(s.Dot(up)), float64(d.Dot(s))
	skip := 0.
	if h >= t.top {
		// From space the ray first has to meet the air.
		r := t.radius + h
		disc := r*r*mu*mu - (h-t.top)*(2*t.radius+t.top+h)
		if mu >= 0 || disc < 0 {
			return mgl32.Vec3{}
		}
		skip = -r*mu - math.Sqrt(disc)
		r1 := t.radius + t.top
		h, mu, mus = t.top-1e-6, (r*mu+skip)/r1, (r*mus+skip*nu)/r1
	}
	reach, ground := t.reach(h, mu)
	const steps = 32
	through, out := vec{1, 1, 1}, vec{}
	ray, haze := 3/(16*math.Pi)*(1+nu*nu), t.hazePhase(nu)
	last := 0.
	for i := range steps {
		// More steps near the eye, where the air is thickest.
		f := float64(i+1) / steps
		next := reach * f * f
		dt := next - last
		at, cos := t.along(h, mu, last+.3*dt, mus, nu)
		last = next
		sr, sm, loss := t.medium(at)
		sun, more := t.sunlight(at, cos, 0), t.spread(at, cos)
		for c := range 3 {
			step := math.Exp(-loss[c] * dt)
			part := through[c] * dt
			if loss[c] > 1e-12 {
				part = through[c] * (1 - step) / loss[c]
			}
			out[c] += part * ((sr[c]*ray+sm[c]*haze)*sun[c] + (sr[c]+sm[c])*more[c])
			through[c] *= step
		}
	}
	if ground {
		at, cos := t.along(h, mu, reach, mus, nu)
		sun, more := t.sunlight(max(at, 0), cos, 0), t.spread(max(at, 0), cos)
		for c := range 3 {
			out[c] += through[c] * t.ground[c] * (sun[c]*max(cos, 0)/math.Pi + more[c])
		}
	}
	for c := range 3 {
		out[c] *= math.Pi * float64(light.Color[c])
	}
	return narrow(out)
}

// Sky sums the sky up in the three colours of a [gfx.Sky], for what cannot
// use the whole picture: light probes on the CPU, clouds and fog.
func (t *Tables) Sky(at mgl32.Vec3, lights ...gfx.DirectionalLight) gfx.Sky {
	var out gfx.Sky
	up, h := t.Place(at)
	h = max(0, min(h, t.top))
	side := up.Cross(mgl32.Vec3{0, 0, 1})
	if side.Len() < .1 {
		side = up.Cross(mgl32.Vec3{1, 0, 0})
	}
	side = side.Normalize()
	front := side.Cross(up)
	for _, l := range lights {
		if l.Color == (mgl32.Vec3{}) || l.Direction.Len() == 0 {
			continue
		}
		out.Zenith = out.Zenith.Add(t.Look(at, up, l))
		for i := range 8 {
			s, c := math.Sincos(float64(i) * math.Pi / 4)
			way := side.Mul(float32(c)).Add(front.Mul(float32(s))).Add(up.Mul(.08))
			out.Horizon = out.Horizon.Add(t.Look(at, way, l).Mul(.125))
		}
		mus := -float64(l.Direction.Dot(up) / l.Direction.Len())
		sun, more := t.sunlight(h, mus, 0), t.spread(h, mus)
		for c := range 3 {
			out.Ground[c] += float32(t.ground[c]*(sun[c]*max(mus, 0)+math.Pi*more[c])) * l.Color[c]
		}
	}
	return out
}

// Ambient is the mean light of a sky from all round.
func Ambient(s gfx.Sky) mgl32.Vec3 {
	return s.Zenith.Mul(.3).Add(s.Horizon.Mul(.4)).Add(s.Ground.Mul(.3))
}
