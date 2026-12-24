package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// TemporalDispatch borrows GPU resources for the duration of Encode.
// Scene is pre-HUD display-linear RGB. HDR and reverse-Z are internal
// resolution, Previous is the last full-resolution temporal result.
// Motion holds previous minus current stable NDC, or zero handle when
// camera reprojection alone suffices. Jitter is current and previous NDC.
type TemporalDispatch struct {
	View                                        int
	Frame                                       uint64
	InputWidth, InputHeight, Width, Height      uint32
	HDR, Scene, Depth, Motion, Previous, Output gfx.TextureID
	Jitter                                      mgl32.Vec4
	Reprojection                                mgl32.Mat4
	Reset                                       bool
	OutputFormat                                gfx.TextureFormat
	FrameGroup, InputGroup                      gfx.BindGroupID
}

// TemporalAdapter connects device-specific GPU programs. Upscale writes
// display-linear RGBA16F with sqrt(reverse-Z) in alpha. Generate writes
// the midpoint to RGBA8 in sRGB encoding. Callbacks append complete passes,
// never submit. The application owns provider pipelines and bindings.
type TemporalAdapter struct {
	Name              string
	Backend           gfx.Backend
	VendorID          uint32 // optional PCI vendor filter
	Features          gfx.Features
	Upscale, Generate func(*gfx.CommandList, TemporalDispatch) error
}

// SetTemporalAdapter installs optional dispatches. A nil adapter restores
// the standard path. A cut is required on every change of history producer.
func (r *Renderer) SetTemporalAdapter(a *TemporalAdapter) error {
	if err := r.optionAllowed("temporal adapter"); err != nil {
		return err
	}
	var next TemporalAdapter
	if a != nil {
		caps := r.Caps()
		physical := caps.DeviceType == gfx.DeviceIntegratedGPU || caps.DeviceType == gfx.DeviceDiscreteGPU
		matches := a.Backend == caps.Backend && (a.VendorID == 0 || a.VendorID == caps.VendorID)
		if a.Name == "" || a.Upscale == nil && a.Generate == nil || !physical ||
			!matches || !caps.Features.Has(a.Features) || !r.temporal() || r.fsr() {
			return fmt.Errorf("render: temporal adapter %q requires compatible GPU and temporal AA: %w", a.Name, gfx.ErrUnsupported)
		}
		next = *a
	}
	if r.fidelity != nil {
		if r.last != 0 {
			if err := r.dev.Wait(r.last); err != nil {
				return err
			}
		}
		old := r.fidelity
		r.fidelity = nil
		r.adapter = TemporalAdapter{}
		for i := range r.views {
			r.views[i].taa.release(r)
			r.views[i].edges.release(r)
		}
		if err := old.close(); err != nil {
			return err
		}
	}
	r.adapter = next
	for i := range r.views {
		h := &r.views[i].taa
		h.last = temporalCamera{}
		h.generatedFrame = 0
	}
	r.invalidate()
	return nil
}

func (r *Renderer) adapterFrame(ctx *gfx.PassContext, t *viewTargets, dst *temporalFrame) TemporalDispatch {
	h := &t.taa
	a := TemporalDispatch{
		View: ctx.ViewIndex, Frame: h.next.frame,
		InputWidth: t.w, InputHeight: t.h, Width: t.nativeW, Height: t.nativeH,
		HDR: t.hdr, Scene: t.edges.color, Depth: t.depth,
		Previous: h.frames[1-h.write].color, Output: dst.color, OutputFormat: hdrFormat,
		Jitter: r.frame.TemporalJitter, Reprojection: r.frame.TemporalClip,
		Reset: r.frame.TemporalWeight == 0, FrameGroup: t.frameGroup, InputGroup: dst.input,
	}
	if r.fidelity != nil {
		a.Scene = r.fidelity.views[ctx.ViewIndex].images[0]
	}
	if r.frame.MotionActive != 0 {
		a.Motion = h.velocity
	}
	return a
}

func encodeAdapter(c *gfx.CommandList, fn func(*gfx.CommandList, TemporalDispatch) error, d TemporalDispatch) error {
	// Work on a copy of the slice headers. Failed callbacks must not leave
	// a half-recorded pass or rotate history to an unwritten texture.
	next := *c
	if err := fn(&next, d); err != nil {
		return err
	}
	if len(next.Cmds) <= len(c.Cmds) || next.Cmds[len(next.Cmds)-1].Op != gfx.OpEndPass {
		return fmt.Errorf("render: adapter must encode a complete GPU pass")
	}
	// The borrowed output is a render attachment, never a storage texture.
	for _, cmd := range next.Cmds[len(c.Cmds):] {
		if cmd.Op != gfx.OpBeginPass || int(cmd.Index) < len(c.Passes) || int(cmd.Index) >= len(next.Passes) {
			continue
		}
		pass := next.Passes[cmd.Index]
		if pass.Color.Target != d.Output && pass.Color.Resolve != d.Output {
			continue
		}
		if pass.Width != d.Width || pass.Height != d.Height {
			return fmt.Errorf("render: adapter output must cover %dx%d", d.Width, d.Height)
		}
		*c = next
		return nil
	}
	return fmt.Errorf("render: adapter did not write the requested output")
}

const fidelityShader = "trogon.fsr3"
