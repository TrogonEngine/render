package scenerender

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// The last extractor may reuse its own ranges when an old front comes
// back empty. Never write through saved pointers. They identify storage
// only, since a producer can replace the entire back packet.
type packetRanges struct {
	published, reused, lights, emission uint64
	view                                *gfx.View
	instance                            *gfx.Instance
	morph                               *gfx.MorphWeight
	light                               *gfx.Light
	decal                               *gfx.Decal
	morphBase                           uint32
}

type publicationCache struct {
	owner                  *gfx.Packets
	slots                  [2]packetRanges
	previous               []int
	lightVersion, emission uint64
	copied                 int
}

// CopiedInstances reports the number of instance records copied to the
// packet on the most recent viewport extraction, excluding fresh emission.
func (p *Plugin) CopiedInstances() int { return p.snapshot.copied }

func rangeStart[T any](v []T, n int) *T {
	if n == 0 || len(v)+n > cap(v) {
		return nil
	}
	return &v[:cap(v)][len(v)]
}

func extendRange[T any](dst, src []T, old *T, valid bool) []T {
	if valid && old != nil && rangeStart(dst, len(src)) == old {
		return dst[:len(dst)+len(src)]
	}
	return append(dst, src...)
}

func (c *viewportSnapshot) publishRanges(dst *gfx.FramePacket) {
	f := &c.packet
	first, base := len(dst.Instances), uint32(len(dst.Morphs))
	// One slot is two publications behind, so apply the union of both
	// edit lists. One slot's transforms must never leak into the other.
	var old packetRanges
	pk := c.owner
	tracked := pk != nil && pk.Back() == dst && pk.Published() == c.published
	if tracked {
		old = c.slots[(c.published+1)%2]
	}
	valid := tracked && old.published != 0 && old.published+1 == c.published && old.reused == pk.Reused()
	end := first + len(f.Instances)
	if valid && old.instance != nil && old.instance == rangeStart(dst.Instances, len(f.Instances)) && old.morphBase == base && base == c.morphBase {
		dst.Instances = dst.Instances[:end]
		// Both lists are sorted. A continuously moving object only needs
		// one copy, even when it appears in both generations.
		for prev, now := c.previous, c.patched; len(prev)+len(now) > 0; {
			var i int
			if len(now) == 0 || len(prev) > 0 && prev[0] < now[0] {
				i, prev = prev[0], prev[1:]
			} else {
				i, now = now[0], now[1:]
				if len(prev) > 0 && prev[0] == i {
					prev = prev[1:]
				}
			}
			dst.Instances[first+i] = f.Instances[i]
			c.copied++
		}
	} else {
		dst.Instances = append(dst.Instances, f.Instances...)
		c.copied = len(f.Instances)
		if base != c.morphBase && len(f.Morphs) > 0 {
			for i := first; i < end; i++ {
				v := &dst.Instances[i].Morphs
				if v.Count != 0 {
					v.First = v.First - c.morphBase + base
				}
			}
		}
	}
	dst.Views = extendRange(dst.Views, f.Views, old.view, valid && old.lights == c.lightVersion)
	dst.Morphs = extendRange(dst.Morphs, f.Morphs, old.morph, valid && old.emission == c.emission)
	dst.Lights = extendRange(dst.Lights, f.Lights, old.light, valid && old.lights == c.lightVersion)
	dst.Decals = extendRange(dst.Decals, f.Decals, old.decal, valid && old.lights == c.lightVersion)
	if tracked {
		c.rememberRanges(dst)
		c.previous = append(c.previous[:0], c.patched...)
	} else {
		c.slots = [2]packetRanges{}
	}
}

// This extractor ran last. Remember its suffix in this buffer for when
// the same packet rotates back, including immediately after a full emit.
func (c *viewportSnapshot) rememberRanges(dst *gfx.FramePacket) {
	f := &c.packet
	next := c.owner.Published() + 1
	c.slots[next%2] = packetRanges{
		published: next, reused: c.owner.Reused(), lights: c.lightVersion, emission: c.emission,
		morphBase: uint32(len(dst.Morphs) - len(f.Morphs)),
		view:      suffixStart(dst.Views, f.Views), instance: suffixStart(dst.Instances, f.Instances),
		morph: suffixStart(dst.Morphs, f.Morphs), light: suffixStart(dst.Lights, f.Lights), decal: suffixStart(dst.Decals, f.Decals),
	}
}

func suffixStart[T any](dst, src []T) *T {
	if len(src) == 0 {
		return nil
	}
	return &dst[len(dst)-len(src)]
}

// A structural store edit requires another traversal. While emitting it,
// appendInstance already compared every existing record with the front
// packet. Apply those changes to the snapshot and the returning buffer
// instead of copying both complete instance arrays again.
func (c *viewportSnapshot) refreshInstances(dst *gfx.FramePacket, first int, changes *instanceChanges, prior bool) {
	src := dst.Instances[first:]
	f := &c.packet
	c.emission++
	c.lightVersion++
	c.previous = c.previous[:0]
	pk := c.owner
	tracked := pk != nil && pk.Back() == dst && pk.Published()+1 == c.published
	if tracked && prior && changes.packets == pk && changes.owned == pk.Published() &&
		first == changes.first && len(changes.previous) == first+len(f.Instances) && len(c.patched) == 0 {
		common := min(len(src), len(f.Instances))
		f.Instances = append(f.Instances[:common], src[common:]...)
		c.previous = slices.Grow(c.previous, len(changes.indices)+len(src)-common)
		for _, i := range changes.indices {
			if i >= first {
				f.Instances[i-first] = src[i-first]
				c.previous = append(c.previous, i-first)
			}
		}
		for i := common; i < len(src); i++ {
			c.previous = append(c.previous, i)
		}
	} else {
		c.slots = [2]packetRanges{}
		f.Instances = append(f.Instances[:0], src...)
	}
	if tracked {
		c.rememberRanges(dst)
	}
}
