package debugdraw

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
)

// circleSteps is the number of segments in a full circle.
const circleSteps = 48

// Polyline joins the points in order.
func (p *Pass) Polyline(s Style, points ...mgl32.Vec3) {
	for i := 1; i < len(points); i++ {
		p.Line(points[i-1], points[i], s)
	}
}

// Box draws the edges of an axis-aligned box.
func (p *Pass) Box(lo, hi mgl32.Vec3, s Style) {
	half := hi.Sub(lo).Mul(.5)
	c := lo.Add(half)
	p.OrientedBox(mgl32.Translate3D(c[0], c[1], c[2]), half, s)
}

// OrientedBox draws a box centred at the origin of m, reaching half along
// each of its axes.
func (p *Pass) OrientedBox(m mgl32.Mat4, half mgl32.Vec3, s Style) {
	var corners [8]mgl32.Vec3
	for i := range corners {
		v := half
		for j := range 3 {
			if i>>j&1 == 0 {
				v[j] = -v[j]
			}
		}
		corners[i] = mgl32.TransformCoordinate(v, m)
	}
	p.cage(&corners, s)
}

// cage joins the corners whose indices differ in one bit.
func (p *Pass) cage(c *[8]mgl32.Vec3, s Style) {
	for i := range c {
		for j := range 3 {
			if k := i | 1<<j; k != i {
				p.Line(c[i], c[k], s)
			}
		}
	}
}

// Frustum draws the volume a camera sees, out to a distance in metres. It
// takes the view and the reverse-Z projection of a [gfx.View].
func (p *Pass) Frustum(view, proj mgl32.Mat4, distance float32, s Style) {
	inv := proj.Mul4(view).Inv()
	// The clip depth of a point at that distance on the camera's axis.
	end := proj.Mul4x1(mgl32.Vec4{0, 0, -distance, 1})
	if end[3] == 0 {
		return
	}
	depth := [2]float32{1, end[2] / end[3]}
	var corners [8]mgl32.Vec3
	for i := range corners {
		v := inv.Mul4x1(mgl32.Vec4{float32(i&1)*2 - 1, float32(i>>1&1)*2 - 1, depth[i>>2], 1})
		if v[3] == 0 {
			return
		}
		corners[i] = v.Vec3().Mul(1 / v[3])
	}
	p.cage(&corners, s)
}

// Circle draws a circle around center in the plane facing normal.
func (p *Pass) Circle(center, normal mgl32.Vec3, radius float32, s Style) {
	u, v := basis(normal)
	p.arc(center, u.Mul(radius), v.Mul(radius), circleSteps, s)
}

// arc draws steps segments of a circle from u towards v.
func (p *Pass) arc(center, u, v mgl32.Vec3, steps int, s Style) {
	last := center.Add(u)
	for i := 1; i <= steps; i++ {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / circleSteps)
		next := center.Add(u.Mul(float32(cos))).Add(v.Mul(float32(sin)))
		p.Line(last, next, s)
		last = next
	}
}

// Sphere draws one circle around each world axis.
func (p *Pass) Sphere(center mgl32.Vec3, radius float32, s Style) {
	for i := range 3 {
		var n mgl32.Vec3
		n[i] = 1
		p.Circle(center, n, radius, s)
	}
}

// Capsule draws a capsule whose round ends are centred at a and b.
func (p *Pass) Capsule(a, b mgl32.Vec3, radius float32, s Style) {
	axis := b.Sub(a)
	if axis.Len() < 1e-6 {
		p.Sphere(a, radius, s)
		return
	}
	axis = axis.Normalize()
	u, v := basis(axis)
	u, v, up := u.Mul(radius), v.Mul(radius), axis.Mul(radius)
	p.arc(a, u, v, circleSteps, s)
	p.arc(b, u, v, circleSteps, s)
	for _, side := range []mgl32.Vec3{u, v} {
		p.Line(a.Add(side), b.Add(side), s)
		p.Line(a.Sub(side), b.Sub(side), s)
		p.arc(b, side, up, circleSteps/2, s)
		p.arc(a, side, up.Mul(-1), circleSteps/2, s)
	}
}

// Arrow draws a line from a to b with a four-sided head at b.
func (p *Pass) Arrow(a, b mgl32.Vec3, s Style) {
	p.Line(a, b, s)
	axis := b.Sub(a)
	n := axis.Len()
	if n < 1e-6 {
		return
	}
	axis = axis.Mul(1 / n)
	u, v := basis(axis)
	head := n * .2
	base := b.Sub(axis.Mul(head))
	for _, side := range []mgl32.Vec3{u, v} {
		p.Line(b, base.Add(side.Mul(head*.4)), s)
		p.Line(b, base.Sub(side.Mul(head*.4)), s)
	}
}

// Axes draws the X, Y and Z axes of m in red, green and blue, each size
// long in m's units. It uses only the width and hidden share of s.
func (p *Pass) Axes(m mgl32.Mat4, size float32, s Style) {
	origin := m.Col(3).Vec3()
	for i := range 3 {
		s.Color = mgl32.Vec4{.03, .03, .03, 1}
		s.Color[i] = .8
		p.Line(origin, origin.Add(m.Col(i).Vec3().Mul(size)), s)
	}
}

// Grid draws a square grid on the XZ plane through center, with cells
// squares of the given size on each side of it.
func (p *Pass) Grid(center mgl32.Vec3, size float32, cells int, s Style) {
	reach := size * float32(cells)
	for i := -cells; i <= cells; i++ {
		d := size * float32(i)
		p.Line(center.Add(mgl32.Vec3{d, 0, -reach}), center.Add(mgl32.Vec3{d, 0, reach}), s)
		p.Line(center.Add(mgl32.Vec3{-reach, 0, d}), center.Add(mgl32.Vec3{reach, 0, d}), s)
	}
}

// basis returns two unit vectors perpendicular to n and to each other.
func basis(n mgl32.Vec3) (u, v mgl32.Vec3) {
	if n.Len() < 1e-6 {
		n = mgl32.Vec3{0, 1, 0}
	}
	n = n.Normalize()
	side := mgl32.Vec3{1, 0, 0}
	if n[0] > .9 || n[0] < -.9 {
		side = mgl32.Vec3{0, 1, 0}
	}
	u = side.Cross(n).Normalize()
	return u, n.Cross(u)
}
