package render

import (
	"math/bits"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Four half-width pages cost the same depth storage as one fixed map.
// Each logical cube can have six faces even if only one is visible.
const (
	maxShadowPages  = 4 * MaxVirtualShadowLayers
	maxVirtualFaces = len(gpuShadowTable{}.Faces)
)

// VirtualShadowStats counts local shadows across cameras during the last
// frame. A fine face uses one page per visible quadrant. A coarse face
// shares a single lower-resolution page between all four quadrants.
type VirtualShadowStats struct {
	SunPages                      int
	Pages, FineFaces, CoarseFaces int
	CulledFaces, OverflowLights   int
}

// VirtualShadowStats reports page demand after light and receiver culling.
func (r *Renderer) VirtualShadowStats() VirtualShadowStats { return r.virtual.stats }

type virtualShadow struct {
	collected       bool
	stats           VirtualShadowStats
	receivers       shadowReceivers
	table           gpuShadowTable
	data            [gpuShadowTableSize]byte
	demand          [maxVirtualFaces]uint8
	reaches         [maxVirtualFaces]mgl32.Vec4
	skips           [maxVirtualFaces]uint8
	faces, reserved int
}

func (r *Renderer) localPageSize() uint32 { return max(1, r.cfg.ShadowSize/2) }

// Keep filter taps within the rendered overlap on each side of a tile.
func pageScale(size uint32) float32 {
	border := min(11, size/8)
	return 1 - 2*float32(border)/float32(size)
}

// Crop clip space to one quadrant, top left first. Leave depth and w
// unchanged so the original shadow bias and depth reconstruction apply.
func shadowTileVP(vp mgl32.Mat4, tile int, scale float32) mgl32.Mat4 {
	x, y := float32(1-2*(tile&1)), float32(2*(tile>>1)-1)
	for i := 0; i < 16; i += 4 {
		vp[i] = (2*vp[i] + x*vp[i+3]) * scale
		vp[i+1] = (2*vp[i+1] + y*vp[i+3]) * scale
	}
	return vp
}

// Reserve the minimum coverage for a whole light in selection order.
// Partial cube allocations would leave abrupt unshadowed seams.
func (r *Renderer) requestShadow(p *gfx.FramePacket, t *viewTargets, l *gfx.Light) float32 {
	v := &r.virtual
	count := slotsOf(l)
	if v.faces+count > maxVirtualFaces || v.reserved >= r.shadowSlots()*4 {
		v.stats.OverflowLights++
		r.stats.Lights.ShadowOverflow++
		return -1
	}
	if !v.collected {
		v.collected = true
		v.receivers.collect(r, p, t)
	}
	base, needed := v.faces, 0
	reach := l.Position.Vec4(lightReach(l))
	eachLightFace(l, func(vp mgl32.Mat4, params mgl32.Vec4) {
		i := v.faces
		v.table.Faces[i] = gpuShadowFace{Matrix: vp, Params: params}
		v.reaches[i], v.skips[i] = reach, unshared(l.Channels)
		mask := v.receivers.tiles(vp, reach)
		v.demand[i] = mask
		if mask != 0 {
			needed++
		}
		v.faces++
	})
	v.stats.CulledFaces += count - needed
	if needed == 0 || v.reserved+needed > r.shadowSlots()*4 {
		v.faces = base
		if needed > 0 {
			v.stats.OverflowLights++
			r.stats.Lights.ShadowOverflow++
		}
		return -1
	}
	v.reserved += needed
	r.stats.Lights.Shadowed++
	return float32(base)
}

type pageRequest struct {
	vp               mgl32.Mat4
	face, tile, page int
}

// Spend remaining pages on higher resolution for the brightest faces.
// Pin all cache hits before choosing replacement layers. Reordering lights
// or moving the camera must not evict an unchanged projection unnecessarily.
func (r *Renderer) mapShadowPages(t *viewTargets) {
	v := &r.virtual
	if v.faces == 0 {
		return
	}
	limit := r.shadowSlots() * 4
	spare := limit - v.reserved
	size := r.localPageSize()
	scale := pageScale(size)
	var requests [maxShadowPages]pageRequest
	n := 0
	for i, mask := range v.demand[:v.faces] {
		if mask == 0 {
			continue
		}
		vp := v.table.Faces[i].Matrix
		cost := bits.OnesCount8(mask) - 1
		if cost > spare || size < 16 {
			requests[n] = pageRequest{vp: vp, face: i, tile: -1, page: -1}
			n++
			v.stats.CoarseFaces++
			continue
		}
		spare -= cost
		v.stats.FineFaces++
		for ; mask != 0; mask &= mask - 1 {
			tile := bits.TrailingZeros8(mask)
			requests[n] = pageRequest{vp: shadowTileVP(vp, tile, scale), face: i, tile: tile, page: -1}
			n++
		}
	}
	v.stats.Pages += n
	available := uint64(1)<<limit - 1
	base := r.cfg.Cascades
	for i := range requests[:n] {
		q := &requests[i]
		for left := available; left != 0; left &= left - 1 {
			page := bits.TrailingZeros64(left)
			entry := &r.shadowCache.layers[base+page]
			if entry.valid && entry.vp == q.vp && entry.reach == v.reaches[q.face] && entry.skip == v.skips[q.face] {
				q.page = page
				available &^= 1 << page
				break
			}
		}
	}
	// Fill completely free layers first. Clearing one of these preserves
	// all pinned pages and keeps consecutive quadrants together.
	var empty uint64
	for shift := 0; shift < limit; shift += 4 {
		mask := uint64(15) << shift
		if available&mask == mask {
			empty |= mask
		}
	}
	for i, q := range requests[:n] {
		if q.page < 0 {
			pool := available
			if empty != 0 {
				pool = empty
			}
			q.page = bits.TrailingZeros64(pool)
			empty &^= 1 << q.page
			available &^= 1 << q.page
		}
		index := uint32(q.page + 1)
		f := &v.table.Faces[q.face]
		if q.tile < 0 {
			f.Pages = [4]uint32{index, index, index, index}
		} else {
			f.Pages[q.tile] = index
		}
		layer := base + q.page
		t.pages[i] = layer
		t.shadowVP[layer] = q.vp
		t.shadowReach[layer] = v.reaches[q.face]
		t.shadowSkip[layer] = v.skips[q.face]
	}
	t.slots = n
	r.frame.Counts[3] = uint32(base)
	r.frame.Cluster[3] = float32(size)
}

func (r *Renderer) uploadShadowPages(t *viewTargets) error {
	v := &r.virtual
	if v.faces == 0 {
		return nil
	}
	for i := range v.table.Faces[:v.faces] {
		v.table.Faces[i].Encode(v.data[i*gpuShadowFaceSize:])
	}
	return writeResidentRecords(r.dev, t.lb.shadowTable, &t.lb.shadowData, v.data[:v.faces*gpuShadowFaceSize], gpuShadowFaceSize)
}

// shadowPageClears selects depth layers where a dirty page shares storage
// with a cache hit. Preserve those layers and clear only the dirty rectangles.
// A full clear is cheaper when there are no hits, and remains the safe
// fallback when the optional clear pipeline is unavailable.
func (r *Renderer) shadowPageClears(t *viewTargets) (uint32, gfx.PipelineID) {
	base := r.cfg.Cascades
	var dirty, hits uint32
	for _, layer := range t.pages[:t.slots] {
		entry := &r.shadowCache.layers[layer]
		bit := uint32(1) << (base + (layer-base)/4)
		if entry.holds(t, layer) {
			hits |= bit
		} else {
			dirty |= bit
		}
	}
	var pipe gfx.PipelineID
	preserve := dirty & hits
	if preserve != 0 {
		var ok bool
		pipe, ok, _ = r.ready(shadowClearKey())
		if !ok {
			preserve = 0
		}
	}
	// Clear metadata for inactive siblings too. A later view might request them.
	for full := dirty &^ preserve; full != 0; full &= full - 1 {
		first := base + 4*(bits.TrailingZeros32(full)-base)
		clear(r.shadowCache.layers[first : first+4])
	}
	return preserve, pipe
}
