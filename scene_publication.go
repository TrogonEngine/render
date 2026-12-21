package render

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// TrackInstanceChanges tells the renderer which existing indices changed
// between the front packet and the next publication. Call once after all
// writers finish the back packet, before Publish. The renderer copies the
// list. Pass nil for a camera-only update. Appends and tail removals are
// detected from the lengths. For an insertion or a removal that shifts
// objects, include every shifted index or omit this call for that frame.
//
// The packet remains complete for picking, capture and device recovery.
// An unknown base, missed publication or invalid index falls back to a
// normal comparison. Other packet arrays always reconcile independently.
func (r *Renderer) TrackInstanceChanges(pk *gfx.Packets, changed []int) {
	a := &r.scenes
	h := &a.hint
	h.packets = nil
	if !r.cfg.RedrawOnChange || pk == nil || a.packets != pk || a.published != pk.Published() {
		return
	}
	dst := pk.Back()
	n := min(len(dst.Instances), a.automatic.Len())
	// A long shifted suffix is better handled as a splice. For a stable
	// count a dense list still saves a complete packet comparison.
	if len(changed) > n || len(dst.Instances) != a.automatic.Len() && len(changed) > max(128, n/4) {
		return
	}
	for _, i := range changed {
		if i < 0 || i >= n {
			return
		}
	}
	h.packets, h.next, h.size = pk, pk.Published()+1, len(dst.Instances)
	h.edits = append(h.edits[:0], changed...)
}

type instanceHint struct {
	packets *gfx.Packets
	next    uint64
	size    int
	edits   []int
}

// ReconciledInstances counts existing records considered at the latest
// publication. It excludes the new tail and is zero for a tracked idle
// scene. Repeated NeedsFrame calls do not reconcile the packet again.
func (r *Renderer) ReconciledInstances() int { return r.scenes.compared }

func (a *sceneState) reconcile(pk *gfx.Packets, p *gfx.FramePacket) {
	h := &a.hint
	tracked := h.packets == pk && h.next == pk.Published() && h.size == len(p.Instances) &&
		a.packets == pk && a.published+1 == h.next
	a.compared = min(a.automatic.Len(), len(p.Instances))
	if tracked {
		a.compared = len(h.edits)
	}
	a.automatic.replace(p, h.edits, tracked)
	h.packets = nil
	a.packets, a.published = pk, pk.Published()
}

// ViewRevisionSource may be implemented by a custom pass with changing
// inputs, or supplied by a texture owner. Return a stable revision while
// all external inputs are unchanged. Called on the render thread.
type ViewRevisionSource interface{ ViewRevision() uint64 }

type viewDependency struct {
	source   ViewRevisionSource
	revision uint64
}

// WatchViewInput registers a dependency outside the packet. Replacing a
// texture in place can then wake a settled window without rebuilding
// unrelated instance buffers. The returned function removes the watch.
func (r *Renderer) WatchViewInput(source ViewRevisionSource) func() {
	if source == nil {
		return func() {}
	}
	d := &viewDependency{source: source, revision: source.ViewRevision()}
	r.viewCache.inputs = append(r.viewCache.inputs, d)
	r.viewCache.valid = false
	return func() {
		c := &r.viewCache
		if i := slices.Index(c.inputs, d); i >= 0 {
			c.inputs = slices.Delete(c.inputs, i, i+1)
			c.valid = false
		}
	}
}

func (c *residentViewCache) pollInputs() {
	for _, d := range c.inputs {
		if rev := d.source.ViewRevision(); rev != d.revision {
			c.valid = false
			d.revision = rev
		}
	}
}
