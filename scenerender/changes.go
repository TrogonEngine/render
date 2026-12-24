package scenerender

import (
	"slices"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

type instanceTracker interface {
	TrackInstanceChanges(*gfx.Packets, []int)
}

// Only the last extractor may vouch for a packet. A later system could
// modify any existing record, even if it does not append instances.
type instanceChanges struct {
	checked, final bool
	previous       []gfx.Instance
	indices        []int
	owned          uint64
	packets        *gfx.Packets
	first          int
}

func (c *instanceChanges) checkOrder(order []string) {
	i := slices.Index(order, SystemExtract)
	c.checked = true
	c.final = i >= 0 && i+1 < len(order) && order[i+1] == "render.publish"
}

func (c *instanceChanges) record(i int, in gfx.Instance) {
	if i < len(c.previous) && c.previous[i] != in {
		c.indices = append(c.indices, i)
	}
}

func (p *Plugin) appendInstance(in gfx.Instance) {
	p.changes.record(len(p.packet.Instances), in)
	p.packet.Instances = append(p.packet.Instances, in)
}

// Compare when the record is already hot during extraction. An unchanged
// snapshot can skip even that comparison when both publications contained
// the same unshifted range. Never hold a front packet after extraction.
func (p *Plugin) beginTracking(pk *gfx.Packets, r gfx.Renderer) instanceTracker {
	c := &p.changes
	if !c.checked {
		c.checkOrder(p.app.SystemOrder(core.PostUpdate))
	}
	if !c.final {
		return nil
	}
	t, ok := r.(instanceTracker)
	if !ok {
		return nil
	}
	policy, ok := r.(interface{ RedrawOnChange() bool })
	if !ok || !policy.RedrawOnChange() {
		return nil
	}
	p.snapshot.owner = pk
	c.indices = c.indices[:0]
	if front, ok := pk.Front(); ok {
		c.previous = front.Instances
	}
	for i, in := range pk.Back().Instances {
		c.record(i, in)
	}
	return t
}

func (p *Plugin) finishTracking(pk *gfx.Packets, t instanceTracker, first int, hit, rebased bool) {
	c := &p.changes
	if t != nil {
		if hit && (c.packets != pk || c.owned != pk.Published() || first != c.first || rebased) {
			for i := first; i < len(pk.Back().Instances); i++ {
				c.record(i, pk.Back().Instances[i])
			}
		} else if hit {
			for _, i := range p.snapshot.patched {
				c.record(i+first, pk.Back().Instances[i+first])
			}
		}
		t.TrackInstanceChanges(pk, c.indices)
	}
	c.packets = nil
	if t != nil && (!hit || !rebased) {
		c.packets, c.owned, c.first = pk, p.publishing, first
	}
	p.snapshot.owner = nil
	c.previous = nil
}
