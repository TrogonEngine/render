package surfaces

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
)

// StemBend models one rooted plant. Sprays sharing a stem share a bend.
// The zero value is at rest. Keep this state across simulation ticks.
type StemBend struct {
	Lean, Velocity mgl32.Vec2 // XZ load and rate per second, saved together
}

// Step advances a damped spring towards the strongest nearby contact.
// Root and feet are XZ positions in metres on the same surface. Pass no
// feet to let the stem recover. Repeated draws do not require another step.
func (s *StemBend) Step(seconds float32, root mgl32.Vec2, feet []mgl32.Vec2, radius float32) {
	target, _ := footBend(root, feet, radius)
	s.advance(seconds, target)
}

func (s *StemBend) advance(seconds float32, target mgl32.Vec2) {
	if !(seconds > 0 && seconds <= math.MaxFloat32) {
		return
	}
	if s.Lean == target && s.Velocity == (mgl32.Vec2{}) {
		return
	}
	// Exact solution for a constant load over this tick. The first
	// rebound is about 10% of the deflection, after 185 ms.
	const decay, frequency = 12, 17
	dt := float64(seconds)
	sn, cs := math.Sincos(frequency * dt)
	fade := math.Exp(-decay * dt)
	a, b := float32(fade*cs), float32(fade*sn/frequency)
	x := s.Lean.Sub(target)
	s.Lean = target.Add(x.Mul(a + decay*b)).Add(s.Velocity.Mul(b))
	s.Velocity = s.Velocity.Mul(a - decay*b).Sub(x.Mul((decay*decay + frequency*frequency) * b))
	// Return exactly to the authored transform so sleeping plants no
	// longer invalidate cached shadows.
	if s.Lean.Sub(target).LenSqr() < 1e-10 && s.Velocity.LenSqr() < 1e-8 {
		s.Lean, s.Velocity = target, mgl32.Vec2{}
	}
}

// Transform tilts a fresh copy of the authored transform about its root
// in world space. The angle limit is in radians. Scale and yaw are retained.
func (s StemBend) Transform(rest mgl32.Mat4, limit float32) mgl32.Mat4 {
	if s.Lean == (mgl32.Vec2{}) || limit <= 0 {
		return rest
	}
	length := s.Lean.Len()
	axis := mgl32.Vec3{s.Lean[1] / length, 0, -s.Lean[0] / length}
	bent := mgl32.HomogRotate3D(limit*min(1, length), axis).Mul4(rest)
	bent.SetCol(3, rest.Col(3))
	return bent
}
