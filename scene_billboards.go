package render

import (
	"fmt"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// SetBillboard edits a particle without replacing other packet records.
// The renderer rebuilds view-dependent particle order while preserving
// mesh batches and compares only the particle tail for buffer writes.
func (s *Scene) SetBillboard(i int, b gfx.Billboard) {
	if s.packet.Billboards[i] != b {
		s.packet.Billboards[i] = b
		s.billboardsChanged = true
		s.version++
	}
}

// SetParticleLook changes the appearance shared by a group of billboards.
// The array index is zero-based, whereas Billboard.Look is one-based.
func (s *Scene) SetParticleLook(i int, look gfx.ParticleLook) {
	if s.packet.Looks[i] != look {
		s.packet.Looks[i] = look
		s.billboardsChanged = true
		s.version++
	}
}

type sceneQuadView struct {
	orthographic bool
	view         mgl32.Mat4
	camera       instanceCamera
}

// A particle's visibility and order depend on the eye transform and
// frustum, including the previous target extent used for temporal jitter.
// Lighting changes and unrelated mesh edits can keep the same packed tail.
func (a *sceneState) updateQuadViews(r *Renderer, p *gfx.FramePacket) bool {
	if len(p.Billboards) == 0 {
		had := len(a.quadViews) != 0
		a.quadViews = a.quadViews[:0]
		return had
	}
	changed := len(a.quadViews) != len(p.Views)
	a.quadViews = slices.Grow(a.quadViews[:0], len(p.Views))[:len(p.Views)]
	for i, v := range p.Views {
		view := sceneQuadView{orthographic: v.Proj[15] != 0, view: v.View, camera: r.quadCamera(i, &v)}
		changed = changed || view != a.quadViews[i]
		a.quadViews[i] = view
	}
	return changed
}

// Try the sparse path only when the draw stream can keep its ordering.
// Check every edit before touching mirrors so fallback remains atomic.
func (a *sceneState) patch(r *Renderer, p *gfx.FramePacket) (bool, error) {
	if a.source == nil {
		return true, nil
	}
	// Billboards occupy a view-dependent tail of the same GPU buffer.
	// Replacing that buffer or changing the transparency algorithm needs
	// a fresh binding layout. Keep mesh bounds and sorted runs in that case.
	n := len(p.Billboards)
	refresh := a.updateQuadViews(r, p) || a.source.billboardsChanged || a.source.probeBoxes || a.source.tail != 0
	if refresh && n > 0 && len(p.Views) > 0 {
		capacity := min(int(r.instCap), cap(r.instData)/instanceStride)
		if n > (capacity-len(p.Instances))/len(p.Views) {
			return false, nil
		}
		if r.resident.sortActive && !r.resident.singleBlend(r, p) {
			return false, nil
		}
	}
	ok, err := a.patchMeshes(r, p)
	if !ok || err != nil || !refresh {
		return ok, err
	}
	if n == 0 || len(p.Views) == 0 {
		r.quadRuns, r.quadLayers = r.quadRuns[:0], r.quadLayers[:0]
		r.instValid = len(r.order) * instanceStride
		r.instData = r.instData[:r.instValid]
		return true, nil
	}
	// A mesh-only indirect stream from the previous frame cannot replay
	// with particles, even if all mesh data and the view are unchanged.
	for i := range r.views {
		b := &r.views[i].mixed
		b.indices = b.indices[:0]
	}
	r.instData = r.instData[:(len(r.order)+len(p.Views)*n)*instanceStride]
	var uploads instanceUploads
	need := r.packQuads(p, &uploads, r.instValid)
	r.instData = r.instData[:need]
	if err := uploads.write(r.dev, r.instBuf, r.instData); err != nil {
		return false, fmt.Errorf("render: patch billboards: %w", err)
	}
	r.instValid = need
	return true, nil
}
