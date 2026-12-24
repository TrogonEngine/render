package render

import "github.com/trogonengine/core/contracts/gfx"

// Directional maps keep their sampling coordinates, filtering and depth
// precision. A caster uses a cropped frustum, then the vertex shader maps
// the tile back to its exact quadrant in the original physical layer.
func (r *Renderer) sunPageCount(t *viewTargets) int {
	if r.cfg.VirtualSunShadows {
		return 4 * t.cascades
	}
	return t.cascades
}

func (r *Renderer) sunPageLayer(i int) int {
	if r.cfg.VirtualSunShadows {
		return sunPageStart + i
	}
	return i
}

func (r *Renderer) splitSunPages(t *viewTargets) {
	for i := range 4 * t.cascades {
		t.shadowVP[sunPageStart+i] = shadowTileVP(t.shadowVP[i/4], i%4, 1)
		t.shadowSkip[sunPageStart+i] = t.shadowSkip[i/4]
	}
	r.virtual.stats.SunPages += 4 * t.cascades
}

// Only a mix of dirty and reused pages needs a partial direct clear.
// A cache hit scheduled for a GPU decision counts as live until that
// command executes. Its indirect clear uses the same tile coordinates.
func (r *Renderer) sunPageClears(t *viewTargets) (uint32, gfx.PipelineID) {
	var preserve uint32
	for c := range t.cascades {
		first := sunPageStart + 4*c
		hits := 0
		for i := first; i < first+4; i++ {
			e := &r.shadowCache.layers[i]
			if e.holds(t, i) {
				hits++
			}
		}
		if hits > 0 && hits < 4 {
			preserve |= 1 << c
		}
	}
	if preserve == 0 {
		return 0, 0
	}
	pipe, ok, _ := r.ready(shadowClearKey())
	if ok {
		return preserve, pipe
	}
	for c := range t.cascades {
		if preserve&(1<<c) != 0 {
			first := sunPageStart + 4*c
			clear(r.shadowCache.layers[first : first+4])
		}
	}
	return 0, 0
}
