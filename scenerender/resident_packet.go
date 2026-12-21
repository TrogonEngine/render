package scenerender

import "github.com/trogonengine/core/contracts/gfx"

// The last extractor may reuse its own ranges when an old front comes
// back empty. Never write through saved pointers. They identify storage
// only, since a producer can replace the entire back packet.
type packetRanges struct {
	published, reused, lights uint64
	instance                  *gfx.Instance
	morph                     *gfx.MorphWeight
	light                     *gfx.Light
	decal                     *gfx.Decal
	morphBase                 uint32
}

type publicationCache struct {
	owner        *gfx.Packets
	slots        [2]packetRanges
	previous     []int
	lightVersion uint64
	copied       int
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
		for _, edits := range [][]int{c.previous, c.patched} {
			for _, i := range edits {
				dst.Instances[first+i] = f.Instances[i]
				c.copied++
			}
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
	mi, li, di := len(dst.Morphs), len(dst.Lights), len(dst.Decals)
	dst.Morphs = extendRange(dst.Morphs, f.Morphs, old.morph, valid)
	dst.Lights = extendRange(dst.Lights, f.Lights, old.light, valid && old.lights == c.lightVersion)
	dst.Decals = extendRange(dst.Decals, f.Decals, old.decal, valid && old.lights == c.lightVersion)
	if tracked {
		c.slots[(c.published+1)%2] = packetRanges{published: c.published + 1, reused: pk.Reused(), lights: c.lightVersion,
			instance: rangeStart(dst.Instances[:first], len(f.Instances)), morphBase: base,
			morph: rangeStart(dst.Morphs[:mi], len(f.Morphs)), light: rangeStart(dst.Lights[:li], len(f.Lights)), decal: rangeStart(dst.Decals[:di], len(f.Decals))}
		c.previous = append(c.previous[:0], c.patched...)
	} else {
		c.slots = [2]packetRanges{}
	}
}
