package render

import (
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Motion uses two complete, fixed-offset joint ranges, including on
// the first frame, and a previous model matrix for each tracked part.
func (r *Renderer) motionPoseFits(joints, instances int) bool {
	return !r.temporal() || uint64(2*joints+instances)*jointStride <= r.cullLimit()
}

func (a *posePlayback) bindHistory(r *Renderer, dst gfx.BufferID) error {
	if a.history != 0 && a.historyOutput == dst {
		return nil
	}
	bindings := poseComputeBindings{PoseInput: a.input, PoseSamples: r.shared.joints, PoseOutput: dst}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "pose.history", Layout: a.layout, Entries: bindings.entries()})
	if err != nil {
		return err
	}
	r.Defer(a.history.Resource())
	a.history, a.historyOutput = group, dst
	return nil
}

// The probe solver still consumes CPU triangles. Mirror only palettes its
// mesh sources use, once per distinct set of playback controls. Other
// joints retain their last values so they cannot spuriously dirty probes.
func (a *posePlayback) giJoints(p *gfx.FramePacket, g *automaticGI) []mgl32.Mat4 {
	if len(a.giPose) != len(a.tracks) {
		a.giPose = make([]rayClipPose, len(a.tracks))
		a.giScratch = slices.Grow(a.giScratch[:0], len(p.Joints))[:len(p.Joints)]
	}
	for i := range p.Instances {
		in := &p.Instances[i]
		if in.Palette == 0 || uint64(in.Palette) > uint64(len(p.Palettes)) {
			continue
		}
		m := g.src.Meshes[in.Mesh]
		if m == nil || len(m.Skin) == 0 || in.Material != 0 && g.src.Materials[in.Material] == nil {
			continue
		}
		pose := a.rayPose(in.Palette)
		index := in.Palette - 1
		if pose != a.giPose[index] {
			a.clip.sampleActor(p, a.tracks[index], a.giScratch[p.Palettes[index].First:])
			a.giPose[index] = pose
			a.stats.GIJoints += uint32(a.clip.joints)
		}
	}
	return a.giScratch
}
