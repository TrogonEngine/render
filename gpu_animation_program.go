package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// PoseControls holds signed per-actor inputs in [-1,1]. Examples include
// foot contact, aim yaw, stride length and the run-to-walk blend.
type PoseControls [8]float32

// PoseJoint describes a bone in parent-first order. Parent is one-based,
// with zero for a root. Rest is a local transform. InverseBind maps a
// model-space vertex to this joint's bind space. Layers run in slice order
// before the parent transform and inverse bind are applied.
type PoseJoint struct {
	Parent            uint32
	Rest, InverseBind mgl32.Mat4
	Layers            []PoseLayer
}

// PoseLayer applies an actor-controlled local animation. Its weight is
// Weight plus the dot product of Factors and the actor's PoseControls.
// Phase is in cycles and Cycles is the signed number of loops per period.
// A zero Cycles value holds the layer at a fixed phase.
//
// With Samples, interpolate cyclic local keyframes and blend into the
// preceding local matrix with a weight clamped to [0,1]. Without Samples,
// clamp to [-1,1] and rotate around Axis through Pivot by Angle radians,
// then translate. The weight scales both angle and translation. Nonzero
// Cycles on such a layer also multiplies the weight by a sine wave.
type PoseLayer struct {
	Weight                   float32
	Factors                  PoseControls
	Cycles                   int
	Phase                    float32
	Samples                  []mgl32.Mat4
	Axis, Pivot, Translation mgl32.Vec3
	Angle                    float32
}

// NewPoseProgram copies a hierarchy and its animation layers into a shared
// immutable GPU program. The period uses PoseTrack frames. All actors share
// these records and have independent playback rates, offsets and controls.
func NewPoseProgram(period int, joints []PoseJoint) (*PoseClip, error) {
	if period < 1 || period > 1<<24 || len(joints) == 0 || len(joints) > gfx.MaxPaletteJoints {
		return nil, fmt.Errorf("render: invalid pose program period %d or joint count %d", period, len(joints))
	}
	// Per joint: rest, inverse bind, metadata. Each metadata record stores
	// the instruction range and ancestors at distances 1, 2, 4, ... .
	c := &PoseClip{program: true, frames: period, joints: len(joints), samples: make([]mgl32.Mat4, 3*len(joints))}
	var bounds [gfx.MaxPaletteJoints]poseExtent
	rounds := 0
	for i, j := range joints {
		if int64(j.Parent) > int64(i) || !validPoseMatrix(&j.Rest) || !validPoseMatrix(&j.InverseBind) {
			return nil, fmt.Errorf("render: invalid pose program joint %d", i)
		}
		meta := mgl32.Mat4{float32(j.Parent), float32(len(c.samples)), float32(len(j.Layers))}
		for ancestor, d := j.Parent, 0; ancestor != 0; d++ {
			meta[4+d] = float32(ancestor)
			rounds = max(rounds, d+1)
			ancestor = uint32(c.samples[3*(ancestor-1)+2][4+d])
		}
		c.samples[3*i], c.samples[3*i+1], c.samples[3*i+2] = j.Rest, j.InverseBind, meta
		local := poseExtentOf(&j.Rest)
		for k, l := range j.Layers {
			if err := c.appendLayer(l, &local); err != nil {
				return nil, fmt.Errorf("render: joint %d layer %d: %w", i, k, err)
			}
		}
		if j.Parent != 0 {
			local = bounds[j.Parent-1].chain(local)
		}
		bounds[i] = local
		final := local.chain(poseExtentOf(&j.InverseBind))
		c.translation = max(c.translation, final.shift)
		c.stretch = max(c.stretch, final.scale)
		if !finite(local.shift, local.scale, c.translation, c.stretch) {
			return nil, fmt.Errorf("render: program bounds overflow at joint %d", i)
		}
	}
	c.samples[2][3] = float32(rounds)
	c.displacement = c.stretch + 1
	return c, nil
}

func validPoseMatrix(m *mgl32.Mat4) bool { return affineShadow(m) && finite(m[:]...) }

// Bound ||A|| by sqrt(||AᵀA||∞). Orthogonal rest rotations then cost
// approximately one, even for deep chains. Pad for float roundoff.
type poseExtent struct{ shift, scale float32 }

func poseExtentOf(m *mgl32.Mat4) poseExtent {
	var norm float32
	for i := range 3 {
		var row float32
		for j := range 3 {
			row += abs32(m.Col(i).Vec3().Dot(m.Col(j).Vec3()))
		}
		norm = max(norm, row)
	}
	return poseExtent{m.Col(3).Vec3().Len() * 1.00001, float32(math.Sqrt(float64(norm))) * 1.00001}
}
func (p poseExtent) chain(child poseExtent) poseExtent {
	return poseExtent{(p.shift + p.scale*child.shift) * 1.00001, p.scale * child.scale * 1.00001}
}

func (c *PoseClip) appendLayer(l PoseLayer, bound *poseExtent) error {
	// GPU metadata uses exactly representable f32 integer offsets.
	if len(l.Samples) > 1<<24-len(c.samples)-2 || l.Cycles < -1<<16 || l.Cycles > 1<<16 ||
		!finite(l.Weight, l.Phase, l.Angle) || !finite(l.Factors[:]...) || !finite(l.Axis[:]...) || !finite(l.Pivot[:]...) || !finite(l.Translation[:]...) {
		return errors.New("invalid layer parameters or oversized program")
	}
	total := abs32(l.Weight)
	for _, v := range l.Factors {
		total += abs32(v)
	}
	if !finite(total) {
		return errors.New("control range overflow")
	}
	c.timed = c.timed || l.Cycles != 0 && len(l.Samples) != 1
	axis := l.Axis
	if len(l.Samples) != 0 {
		if l.Angle != 0 || axis != (mgl32.Vec3{}) || l.Translation != (mgl32.Vec3{}) || l.Pivot != (mgl32.Vec3{}) {
			return errors.New("sample layer cannot also transform")
		}
		for i := range l.Samples {
			m := &l.Samples[i]
			if !validPoseMatrix(m) {
				return fmt.Errorf("invalid sample %d", i)
			}
			v := poseExtentOf(m)
			bound.shift = max(bound.shift, v.shift)
			bound.scale = max(bound.scale, v.scale)
		}
	} else {
		if l.Angle != 0 {
			n := axis.Len()
			if n == 0 || !finite(n) {
				return errors.New("invalid rotation axis")
			}
			axis = axis.Mul(1 / n)
		} else {
			axis = mgl32.Vec3{}
		}
		bound.shift = (bound.shift + 2*l.Pivot.Len() + l.Translation.Len()) * 1.00001
		bound.scale *= 1.00001
	}
	params := mgl32.Mat4FromCols(axis.Vec4(l.Angle), l.Pivot.Vec4(float32(math.Mod(float64(l.Phase), 1))), l.Translation.Vec4(float32(l.Cycles)), mgl32.Vec4{l.Weight, float32(len(l.Samples))})
	var factors mgl32.Mat4
	copy(factors[:], l.Factors[:])
	c.samples = append(c.samples, params, factors)
	c.samples = append(c.samples, l.Samples...)
	return nil
}

// Run the same layers as cs_program on devices that need a CPU pose.
func (c *PoseClip) evaluate(cycle float32, inputs PoseControls, out []mgl32.Mat4) {
	for i := range c.joints {
		local, meta := c.samples[3*i], c.samples[3*i+2]
		at := int(meta[1])
		for range int(meta[2]) {
			params, factors := c.samples[at], c.samples[at+1]
			at += 2
			weight := params[12]
			for k, x := range inputs {
				weight += x * factors[k]
			}
			phase := params[7] + params[11]*cycle
			phase -= float32(math.Floor(float64(phase)))
			if n := int(params[13]); n > 0 {
				frame := phase * float32(n)
				j := int(frame) % n
				left, right := c.samples[at+j], c.samples[at+(j+1)%n]
				alpha := frame - float32(int(frame))
				w := min(1, max(0, weight))
				for k := range local {
					local[k] = local[k]*(1-w) + (left[k]*(1-alpha)+right[k]*alpha)*w
				}
				at += n
			} else {
				w := min(1, max(-1, weight))
				if params[11] != 0 {
					w *= float32(math.Sin(float64(float32(2*math.Pi) * phase)))
				}
				local = applyPoseTransform(local, params, w)
			}
		}
		if parent := int(meta[0]); parent > 0 {
			local = out[parent-1].Mul4(local)
		}
		out[i] = local
	}
	for i := range c.joints {
		out[i] = out[i].Mul4(c.samples[3*i+1])
	}
}

// SetPoseControls changes the inputs of a single zero-based program actor.
// This preserves temporal history, the shared program and unrelated poses.
// A held track still wakes on a control change.
func (r *Renderer) SetPoseControls(actor int, inputs PoseControls) error {
	if err := r.optionAllowed("pose controls"); err != nil {
		return err
	}
	a := &r.animation
	if a.clip == nil || !a.clip.program || actor < 0 || actor >= len(a.tracks) || !inputs.valid() {
		return errors.New("render: invalid pose controls or actor")
	}
	if a.updateInputs(actor, inputs) {
		r.viewCache.valid = false
	}
	return nil
}

func (a *posePlayback) updateInputs(actor int, inputs PoseControls) bool {
	if a.tracks[actor].Controls != inputs {
		a.tracks[actor].Controls = inputs
		a.pendingInputs = append(a.pendingInputs, actor)
		return true
	}
	return false
}

func (inputs PoseControls) valid() bool {
	for _, x := range inputs {
		if !(x >= -1 && x <= 1) {
			return false
		}
	}
	return true
}
