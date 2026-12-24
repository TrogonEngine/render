package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Caustics returns the beam irradiance relative to a flat, unattenuated
// bed. Sun points along light travel. Pass a reusable slice to avoid
// allocations. Each column refracts its share of incident sunlight into
// the water and deposits the transmitted power at the receiver.
func (h *Catchment) Caustics(dst []float32, sun mgl32.Vec3) []float32 {
	if cap(dst) < len(h.cells) {
		dst = make([]float32, len(h.cells))
	}
	dst = dst[:len(h.cells)]
	clear(dst)
	if !(sun[1] < 0 && sun.LenSqr() > 1e-12 && sun.LenSqr() < 1e20) {
		return dst
	}
	sun = sun.Normalize()
	n := h.n
	const eta = 1 / 1.333
	for i, c := range h.cells {
		if c.Depth <= .001 {
			continue
		}
		x, z := i%n, i/n
		level := c.Bed + c.Depth
		height := func(j int) float32 {
			b := h.cells[j]
			if b.Depth <= .001 {
				return level
			}
			return b.Bed + b.Depth
		}
		normal := mgl32.Vec3{height(max(i-1, z*n)) - height(min(i+1, z*n+n-1)), 2 * h.spacing, height(max(0, z-1)*n+x) - height(min(n-1, z+1)*n+x)}.Normalize()
		cosI := -normal.Dot(sun)
		if cosI <= 0 {
			continue
		}
		cosT := float32(math.Sqrt(1 - eta*eta*(1-float64(cosI*cosI))))
		ray := sun.Mul(eta).Add(normal.Mul(eta*cosI - cosT))
		if ray[1] >= -.001 {
			continue
		}
		// Clip to the patch and march no further than half a grid cell
		// per step. For a vertical ray the column depth is already exact.
		dx, dz := ray[0]/h.spacing, ray[2]/h.spacing
		speed := max(mgl32.Abs(dx), mgl32.Abs(dz))
		b := c.Depth / (-ray[1])
		if speed > 1e-7 {
			var a float32
			limit := float32(80)
			for k, rate := range [2]float32{dx, dz} {
				coord := float32(x)
				if k == 1 {
					coord = float32(z)
				}
				if rate > 0 {
					limit = min(limit, (float32(n-1)-coord)/rate)
				}
				if rate < 0 {
					limit = min(limit, -coord/rate)
				}
			}
			gap := func(t float32) float32 {
				return level - h.bedAt(float32(x)+t*dx, float32(z)+t*dz) + t*ray[1]
			}
			stride := .5 / speed
			b = min(stride, limit)
			for b < limit && gap(b) > 0 {
				a = b
				b = min(limit, a+stride)
			}
			if gap(b) > 0 {
				continue
			}
			for range 10 {
				mid := (a + b) * .5
				if gap(mid) > 0 {
					a = mid
				} else {
					b = mid
				}
			}
			// Interpolate the bracket for shallow water at near-normal incidence.
			lo, hi := gap(a), gap(b)
			if lo > hi {
				b = a + (b-a)*lo/(lo-hi)
			}
		}
		if b > 80 {
			continue
		}
		// Fresnel transmission for unpolarized light and Beer extinction.
		rs := (eta*cosI - cosT) / (eta*cosI + cosT)
		rp := (cosI - eta*cosT) / (cosI + eta*cosT)
		power := (1 - (rs*rs+rp*rp)*.5) * cosI / max(.01, -sun[1]*normal[1]) * float32(math.Exp(-.18*float64(b)))
		u, v := float32(x)+ray[0]*b/h.spacing, float32(z)+ray[2]*b/h.spacing
		col, row := int(math.Floor(float64(u))), int(math.Floor(float64(v)))
		u -= float32(col)
		v -= float32(row)
		for k, weight := range [4]float32{(1 - u) * (1 - v), u * (1 - v), (1 - u) * v, u * v} {
			xx, zz := col+k%2, row+k/2
			if min(xx, zz) >= 0 && max(xx, zz) < n {
				dst[zz*n+xx] += power * weight
			}
		}
	}
	return dst
}

type groundField struct {
	offset        uint32 // first vec4 after the static lighting tables
	data          []byte
	flux          []float32
	patch         mgl32.Vec4
	cells         [4]mgl32.Vec4
	precipitation [4]mgl32.Vec4
}

func (g *groundField) init(r *Renderer, tableBytes int) error {
	g.offset = uint32(tableBytes / 16)
	n := r.cfg.GroundGrid
	if n == 0 {
		return nil
	}
	if n < 2 || n > 512 {
		return errors.New("render: GroundGrid must be 2..512")
	}
	size := uint64(n * n * 16)
	if uint64(tableBytes)+size > r.cullLimit() {
		return fmt.Errorf("render: catchment storage: %w", gfx.ErrUnsupported)
	}
	g.data = make([]byte, size)
	return nil
}

// SetLocalWeather publishes an optional catchment and up to four local
// storms between frames. Reapply after a step or origin shift. A nil
// catchment and no storms restore the packet's global weather.
func (r *Renderer) SetLocalWeather(h *Catchment, storms []Storm, sun mgl32.Vec3) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame || !finite(sun[:]...) {
		return errors.New("render: invalid weather update")
	}
	if err := checkStorms(storms); err != nil {
		return err
	}
	g := &r.shared.ground
	var patch mgl32.Vec4
	if h != nil {
		if h.n < 2 || h.n > r.cfg.GroundGrid || !finite(h.Min[:]...) {
			return errors.New("render: invalid catchment or insufficient GroundGrid")
		}
		g.flux = h.Caustics(g.flux, sun)
		for i, c := range h.cells {
			b := g.data[i*16:]
			putF32(b, c.Bed)
			putF32(b[4:], c.Depth)
			putF32(b[8:], g.flux[i])
			b[12] = byte(c.Wetness*255 + .5)
			b[13] = byte(min(1, c.Snow*100)*255 + .5)
			b[14] = byte(c.Foam*255 + .5)
			b[15] = byte(c.Exposure*255 + .5)
		}
		if err := r.dev.WriteBuffer(r.shared.ltc, uint64(g.offset)*16, g.data[:len(h.cells)*16]); err != nil {
			return err
		}
		patch = mgl32.Vec4{h.Min[0], h.Min[1], 1 / h.spacing, float32(h.n)}
	}
	g.patch = patch
	clear(g.cells[:])
	clear(g.precipitation[:])
	for i, s := range storms {
		g.cells[i] = mgl32.Vec4{s.Center[0], s.Center[1], 1 / s.Radius, s.Cover}
		g.precipitation[i] = mgl32.Vec4{s.Rain, s.Snow}
	}
	return nil
}
