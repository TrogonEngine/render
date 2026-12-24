package render

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	capsuleShader = "god3.capsule_shadow"

	// After ambient occlusion, traced or not, whose image it darkens.
	passCapsules gfx.PassOrder = 192

	// capsuleStride is the size of a capsule in the buffer: its ends with
	// the radius and strength, the light and the parameters.
	capsuleStride = 64

	defaultCapsuleAngle = 0.5
)

func capsuleKey() gfx.PipelineKey {
	k := fullscreenKey(capsuleShader, 0, aoFormat)
	// The far faces also show to a camera inside the box.
	k.Cull, k.Blend = gfx.CullFront, gfx.BlendMultiply
	return k
}

func capsuleVertexLayout() []gfx.VertexBufferLayout {
	l := gfx.VertexBufferLayout{Stride: capsuleStride, Instance: true}
	for i := range uint32(capsuleStride / 16) {
		l.Attributes = append(l.Attributes, gfx.VertexAttribute{Format: gfx.VertexFloat32x4, Offset: i * 16, Location: i})
	}
	return []gfx.VertexBufferLayout{l}
}

type capsuleState struct {
	bound    []mgl32.Vec4 // the sphere each reaches
	data     []byte
	resident []byte
	buf      gfx.BufferID
	cap      int
}

func (s *capsuleState) free(r *Renderer) {
	if s.buf != 0 {
		r.Defer(s.buf.Resource())
	}
	*s = capsuleState{}
}

// packCapsule writes c for the shader and returns the sphere it reaches. It
// reports false for one that is not finite or hides nothing.
func packCapsule(out []byte, c *gfx.Capsule, contact float32) (mgl32.Vec4, bool) {
	if !(c.Radius > 0) || !finite(c.A[:]...) || !finite(c.B[:]...) || !finite(c.Light[:]...) || !finite(c.Radius, c.Strength, c.Angle) || c.Strength < 0 {
		return mgl32.Vec4{}, false
	}
	share := c.Light.Len()
	var toward mgl32.Vec3
	if share > 0 {
		toward = c.Light.Mul(-1 / share)
	}
	share = min(share, 1)
	if share == 0 && contact == 0 || !finite(toward[:]...) {
		return mgl32.Vec4{}, false
	}
	angle := min(max(cmp.Or(c.Angle, defaultCapsuleAngle), 0.02), 1.4)
	length := c.B.Sub(c.A).Len()
	tangent := float32(math.Tan(float64(angle)))
	// Beyond these it hides a few hundredths at most.
	reach := 6*c.Radius + length
	cast := reach
	if share > 0 {
		wide := 3 * float32(math.Sqrt(float64(c.Radius*(c.Radius+length)))) / tangent
		cast = min(max(wide, reach), 12*c.Radius+4*length)
	}
	if !finite(cast * cast) {
		return mgl32.Vec4{}, false
	}
	a, b := c.A.Vec4(c.Radius), c.B.Vec4(min(cmp.Or(c.Strength, 1), 1))
	light := toward.Vec4(share)
	putFloats(out, a[:])
	putFloats(out[16:], b[:])
	putFloats(out[32:], light[:])
	putFloats(out[48:], []float32{tangent, reach, contact, cast})
	return c.A.Add(c.B).Mul(0.5).Sub(toward.Mul((cast - reach) / 2)).Vec4(length/2 + 1.5*reach + (cast-reach)/2), true
}

// prepareCapsules uploads the packet's capsules.
func (r *Renderer) prepareCapsules(p *gfx.FramePacket) error {
	s := &r.capsules
	r.stats.Capsules = gfx.CapsuleStats{}
	s.bound, s.data = s.bound[:0], s.data[:0]
	if len(p.Capsules) == 0 {
		return nil
	}
	// Traced ambient occlusion already sees the character touch the ground.
	contact := float32(1)
	if r.rt.on {
		contact = 0
	}
	for i := range p.Capsules {
		n := len(s.data)
		if n == gfx.MaxCapsules*capsuleStride {
			r.stats.Capsules.Overflow = len(p.Capsules) - i
			break
		}
		s.data = slices.Grow(s.data, capsuleStride)[:n+capsuleStride]
		bound, ok := packCapsule(s.data[n:], &p.Capsules[i], contact)
		if !ok {
			s.data = s.data[:n]
			continue
		}
		s.bound = append(s.bound, bound)
	}
	if len(s.bound) == 0 {
		return nil
	}
	if len(s.bound) > s.cap {
		n := max(32, s.cap)
		for n < len(s.bound) {
			n *= 2
		}
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "capsules", Size: uint64(n) * capsuleStride,
			Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		if s.buf != 0 {
			r.Defer(s.buf.Resource())
		}
		s.buf, s.cap, s.resident = buf, n, s.resident[:0]
	}
	return writeResidentRecords(r.dev, s.buf, &s.resident, s.data, capsuleStride)
}

// shadeCapsules turns the view's ambient occlusion on when a capsule needs
// it. Indirect light traced for each pixel has the character in it.
func (r *Renderer) shadeCapsules(t *viewTargets) {
	t.capsules = false
	if t.rtOn && t.indirect.on {
		return
	}
	for _, b := range r.capsules.bound {
		if t.frustum.contains(b) {
			t.capsules, t.aoOn = true, true
			r.frame.Env[3] = 1
			return
		}
	}
}

// capsulePass multiplies the capsules' shadows into the ambient occlusion.
type capsulePass struct{ r *Renderer }

func (capsulePass) Name() string     { return "capsule-shadows" }
func (capsulePass) OwnTargets() bool { return true }

func (p capsulePass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.capsules {
		return nil
	}
	pipe, ok, failed := r.optional(capsuleKey())
	if failed {
		return fmt.Errorf("render: %w", errBuiltinFailed)
	}
	if !ok {
		r.stats.SkippedDraws++
		return nil
	}
	c, s := ctx.Cmds, &r.capsules
	c.BeginPass(gfx.RenderPassDesc{Label: "capsule-shadows", Color: gfx.ColorAttachment{Target: t.ao, Load: gfx.LoadKeep},
		Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.aoGroup)
	for i := 0; i < len(s.bound); {
		if !t.frustum.contains(s.bound[i]) {
			i++
			continue
		}
		first := i
		for i++; i < len(s.bound) && t.frustum.contains(s.bound[i]); i++ {
		}
		c.SetVertexBuffer(0, s.buf, uint64(first)*capsuleStride)
		c.Draw(36, uint32(i-first), 0, 0)
		r.stats.Capsules.Drawn += i - first
	}
	c.EndPass()
	return nil
}
