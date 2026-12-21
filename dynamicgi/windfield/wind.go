// Package windfield shares the raster wind field with ray geometry and GI.
package windfield

import (
	_ "embed"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

//go:embed wind.wgsl
var WGSL string

func Active(w gfx.Wind) bool {
	if w.Velocity.LenSqr() > 0 {
		return true
	}
	for _, t := range w.Tunnels {
		if t.Speed != 0 && t.Radius > 0 && t.End.Sub(t.Start).LenSqr() > 1e-5 {
			return true
		}
	}
	return false
}

// Pack returns the ten vec4s in the order used by wind.wgsl.
func Pack(w gfx.Wind) (v [10]mgl32.Vec4) {
	paths := 0
	for _, tunnel := range w.Tunnels {
		axis := tunnel.End.Sub(tunnel.Start)
		length2 := axis.LenSqr()
		if !(length2 > 1e-5 && tunnel.Radius > 0) || tunnel.Speed == 0 {
			continue
		}
		flow := axis.Normalize().Mul(tunnel.Speed)
		v[2+paths] = mgl32.Vec4{tunnel.Start[0], tunnel.Start[1], tunnel.End[0], tunnel.End[1]}
		v[6+paths] = mgl32.Vec4{flow[0], flow[1], 1 / length2, 1 / (tunnel.Radius * tunnel.Radius)}
		paths++
	}
	if paths > 0 || w.Velocity.LenSqr() > 0 {
		v[0] = mgl32.Vec4{w.Velocity[0], w.Velocity[1], min(1, max(0, w.Gust)), float32(paths)}
		v[1] = mgl32.Vec4{w.Offset[0], w.Offset[1], w.Seconds, 1}
	}
	return v
}

func unit(x float32) float32 { return min(max(x, 0), 1) }
func sin(x float32) float32  { return float32(math.Sin(float64(x))) }

func Position(w gfx.Wind, bend gfx.WindBend, pos mgl32.Vec3, height, tip float32) mgl32.Vec3 {
	f := Pack(w)
	return Offset(&f, bend, pos, height, tip)
}

// Offset evaluates wind_position at the current world position. Height is
// measured after morphing, before skinning. Tip is the original UV.y.
func Offset(f *[10]mgl32.Vec4, bend gfx.WindBend, pos mgl32.Vec3, height, tip float32) mgl32.Vec3 {
	if f[1][3] == 0 || bend == (gfx.WindBend{}) {
		return pos
	}
	base := mgl32.Vec2{f[0][0], f[0][1]}
	vel := base
	xz := mgl32.Vec2{pos[0], pos[2]}
	for i := 0; i < int(f[0][3]); i++ {
		path, flow := f[2+i], f[6+i]
		start := mgl32.Vec2{path[0], path[1]}
		r := xz.Sub(start)
		axis := mgl32.Vec2{path[2], path[3]}.Sub(start)
		gap := r.Sub(axis.Mul(unit(r.Dot(axis) * flow[2])))
		t := unit(gap.LenSqr() * flow[3])
		vel = vel.Add(mgl32.Vec2{flow[0], flow[1]}.Mul(1 - t*t*(3-2*t)))
	}
	time := f[1][2]
	const k = float32(6.2831853 / 1024)
	p := xz.Add(mgl32.Vec2{f[1][0], f[1][1]}).Mul(k)
	moving := p.Sub(base.Mul(k).Mul(time))
	wave := moving.Dot(mgl32.Vec2{34, 21}) + time*.45
	gust := sin(wave) + .57*sin(p.Dot(mgl32.Vec2{39, 11})-time*2.92)
	h := unit(height)
	sway := (bend.Sway + bend.Bend*h*h) * (.43 + f[0][2]*gust*.36)
	flicker := sin(p.Dot(mgl32.Vec2{124, 73}) + pos[1]*.61 - time*5.7 + gust)
	flutter := bend.Flutter * unit(tip)
	flow := vel.Mul(1 / max(10, vel.Len()))
	shift := flow.Mul(sway + flutter*(.42+.45*flicker))
	return pos.Add(mgl32.Vec3{shift[0], flutter * .45 * flicker * flow.Len(), shift[1]})
}
