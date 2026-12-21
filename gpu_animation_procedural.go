package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// PoseOscillator moves one joint in model space. Rest includes inverse bind.
// A sine wave, offset by Phase cycles, drives rotation by Angle radians
// around Axis through Pivot and then displacement by Translation.
// Use a zero Angle for translation only. Each joint is independent.
type PoseOscillator struct {
	Rest                     mgl32.Mat4
	Axis, Pivot, Translation mgl32.Vec3
	Angle, Phase             float32
}

// NewProceduralPose creates a loop without baking keyframes. The period is
// measured in PoseTrack frames. Each joint needs two fixed GPU records,
// regardless of the period or number of actors.
func NewProceduralPose(period int, joints []PoseOscillator) (*PoseClip, error) {
	if period < 2 || period > 1<<24 || len(joints) == 0 || len(joints) > gfx.MaxPaletteJoints {
		return nil, fmt.Errorf("render: invalid procedural period %d or joint count %d", period, len(joints))
	}
	c := &PoseClip{procedural: true, frames: period, joints: len(joints), samples: make([]mgl32.Mat4, 2*len(joints))}
	for i, joint := range joints {
		axis := joint.Axis
		length := math.Hypot(math.Hypot(float64(axis[0]), float64(axis[1])), float64(axis[2]))
		if !affineShadow(&joint.Rest) || !finite(joint.Rest[:]...) || !finite(axis[0], axis[1], axis[2], joint.Phase, joint.Angle) || (length == 0 && joint.Angle != 0) {
			return nil, fmt.Errorf("render: invalid procedural joint %d", i)
		}
		if length != 0 {
			for j, x := range axis {
				axis[j] = float32(float64(x) / length)
			}
		}
		phase := float32(math.Mod(float64(joint.Phase), 1))
		c.samples[2*i] = joint.Rest
		c.samples[2*i+1] = mgl32.Mat4FromCols(axis.Vec4(joint.Angle), joint.Pivot.Vec4(phase), joint.Translation.Vec4(0), mgl32.Vec4{})
		// Rotation preserves length. The pivot moves by at most twice its
		// distance from the origin. Pad the envelope for float rounding.
		shift := joint.Rest.Col(3).Vec3().Len() + 2*joint.Pivot.Len() + joint.Translation.Len()
		stretch := poseNorm(&joint.Rest, 0)
		c.translation = max(c.translation, shift*1.00001)
		c.stretch = max(c.stretch, stretch*1.00001)
		c.displacement = max(c.displacement, c.stretch+1)
		if !finite(c.translation, c.stretch, c.displacement) {
			return nil, fmt.Errorf("render: procedural bounds overflow at joint %d", i)
		}
	}
	return c, nil
}

// Match cs_oscillate on devices that need a CPU palette.
func (c *PoseClip) oscillate(cycle float32, out []mgl32.Mat4) {
	for i := range c.joints {
		rest, params := c.samples[2*i], c.samples[2*i+1]
		wave := float32(math.Sin(float64(float32(2*math.Pi) * (cycle + params[7]))))
		out[i] = applyPoseTransform(rest, params, wave)
	}
}

func applyPoseTransform(rest, params mgl32.Mat4, wave float32) (out mgl32.Mat4) {
	axis, pivot := params.Col(0).Vec3(), params.Col(1).Vec3()
	s, co := math.Sincos(float64(wave * params[3]))
	for col := range 4 {
		v := rest.Col(col)
		point := v.Vec3().Sub(pivot.Mul(v[3]))
		rotated := point.Mul(float32(co)).Add(axis.Cross(point).Mul(float32(s))).Add(axis.Mul(axis.Dot(point) * (1 - float32(co))))
		moved := rotated.Add(pivot.Add(params.Col(2).Vec3().Mul(wave)).Mul(v[3]))
		out.SetCol(col, moved.Vec4(v[3]))
	}
	return out
}
