package render

import (
	"math"
	"math/bits"
	"slices"
)

// An indirect draw can select a range of instances but not its material.
// Schedule material cycles in advance, then let the GPU populate only the
// cycles occupied by the sorted records. Keep the schedule linear in the
// number of visible instances, even if every instance has a different mesh.
type mixedPlan struct {
	// Without indirect firstInstance, every possible material at a sorted
	// slot needs its own command bound at that slot's vertex offset.
	zeroBase      bool
	items         []mixedItem
	groups        []mixedRank
	ids, commands []uint32
	parts         []gpuCasterBlock
}

type mixedItem struct{ original, group uint32 }
type mixedRank struct{ count, rank uint32 }

func (p *mixedPlan) reset(n int) {
	p.items = slices.Grow(p.items[:0], n)[:n]
	p.commands = p.commands[:0]
	p.parts = p.parts[:0]
}

func (p *mixedPlan) build(draws []transparentDraw, groups int, meta []byte) {
	p.groups = slices.Grow(p.groups[:0], groups)[:groups]
	p.partition(draws, meta, 0, len(draws))
}

// mixedOrderWord matches sort_depth and the signed-layer transform in
// camera_sort_compute.wgsl, including NaNs and both representations of zero.
func mixedOrderWord(d transparentDraw, word int) uint32 {
	switch word {
	case 0:
		return uint32(d.layer) ^ 0x80000000
	case 1:
		v := math.Float32bits(d.depth)
		switch {
		case v&0x7fffffff == 0:
			return 0x80000000
		case v&0x7fffffff > 0x7f800000:
			return 0
		case v>>31 != 0:
			return ^v
		default:
			return v ^ 0x80000000
		}
	default:
		return uint32(d.packet)
	}
}

// Split at the highest differing bit of the order key. The two ranges are
// disjoint in sorted order. Only the scratch list moves, never the input
// records. Packet IDs break every depth tie so the recursion ends in at most
// 96 levels. Work stops as soon as an interval has an affordable schedule.
func (p *mixedPlan) partition(draws []transparentDraw, meta []byte, start, end int) {
	n := end - start
	items := p.items[start:end]
	// Bound the serial work per lane in each emission workgroup.
	if n <= casterLanes*256 {
		p.ids = p.ids[:0]
		var largest uint32
		for _, it := range items {
			g := &p.groups[it.group]
			if g.count == 0 {
				g.rank = uint32(len(p.ids))
				p.ids = append(p.ids, it.group)
			}
			g.count++
			largest = max(largest, g.count)
		}
		for _, id := range p.ids {
			p.groups[id].count = 0
		}
		// Every strictly descending sequence of group ranks includes at
		// most one instance of the most common group. Thus each descent
		// can be charged to a distinct instance of some other group.
		cycles := n - int(largest) + 1
		if p.zeroBase {
			// One cycle per slot. The same 2*n budget now partitions a
			// range until at most two materials can occupy any slot.
			cycles = n
		}
		if len(p.ids) <= 2*n/cycles {
			base := len(p.commands)
			for range cycles {
				p.commands = append(p.commands, p.ids...)
			}
			p.parts = append(p.parts, gpuCasterBlock{
				Span: [4]uint32{uint32(start), uint32(n), uint32(base), uint32(len(p.commands) - base)},
				Draw: [4]uint32{uint32(len(p.ids))},
			})
			for _, it := range items {
				dst := meta[it.original*8:]
				putU32(dst, it.group)
				putU32(dst[4:], p.groups[it.group].rank)
			}
			return
		}
	}
	for word := range 3 {
		first := mixedOrderWord(draws[items[0].original], word)
		var diff uint32
		for _, it := range items[1:] {
			diff |= first ^ mixedOrderWord(draws[it.original], word)
		}
		if diff == 0 {
			continue
		}
		bit := uint32(1) << (bits.Len32(diff) - 1)
		split := 0
		for i, it := range items {
			if mixedOrderWord(draws[it.original], word)&bit == 0 {
				items[split], items[i] = items[i], items[split]
				split++
			}
		}
		p.partition(draws, meta, start, start+split)
		p.partition(draws, meta, start+split, end)
		return
	}
	panic("render: duplicate transparent packet keys")
}

// fixed builds a worst-case sequence of material bindings from batch sizes
// alone. The GPU chooses the occupied runs, their start positions and counts.
// An interval of k records has at most k-ceil(k/groups) descents, since each
// decreasing run is at most groups long. Every descent can also be charged
// to a distinct record outside the largest group. Both bounds still hold
// after culling. If neither is cheap enough, use the depth partitioner.
func (p *mixedPlan) fixed(n, groups, largest int) bool {
	if groups < 2 || p.zeroBase && groups > 2 {
		return false
	}
	parts := (n + casterLanes*256 - 1) / (casterLanes * 256)
	width := (n + parts - 1) / parts
	p.parts = p.parts[:0]
	p.commands = p.commands[:0]
	total := 0
	for first := 0; first < n; first += width {
		size := min(width, n-first)
		cycles := min(n-largest, size-(size+groups-1)/groups) + 1
		if p.zeroBase {
			cycles = size
		}
		if cycles > (2*n-total)/groups {
			return false
		}
		num := cycles * groups
		p.parts = append(p.parts, gpuCasterBlock{
			Span: [4]uint32{uint32(first), uint32(size), uint32(total), uint32(num)},
			Draw: [4]uint32{uint32(groups)},
		})
		total += num
	}
	p.commands = slices.Grow(p.commands, total)[:total]
	for i := range groups {
		p.commands[i] = uint32(i)
	}
	for i := groups; i < total; i *= 2 {
		copy(p.commands[i:], p.commands[:i])
	}
	return true
}
