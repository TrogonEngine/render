package render

import (
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// Each binding has a separate storage limit. Account for both new buffers
// together because a replaced buffer may still be in flight. Resident
// capacity consumes no extra headroom on a reuse frame.
type rayPoseBudget struct {
	limit, free       uint64
	resident, planned [2]uint64
}

func (r *Renderer) poseBudget(native bool) rayPoseBudget {
	s := &r.rt
	stats := r.dev.Stats()
	b := rayPoseBudget{limit: min(r.cullLimit(), uint64(math.MaxInt), uint64(math.MaxUint32)*16), free: math.MaxUint64}
	b.resident = [2]uint64{s.caps[0], s.caps[1]}
	if native && s.gpu.enabled && s.gpu.output != s.blasTris {
		b.resident[1] = 0
	}
	b.available(stats, r.cfg.VRAMBudget)
	return b
}

func (b *rayPoseBudget) available(stats gfx.DeviceStats, budget uint64) {
	if budget != 0 {
		b.free = budget - min(budget, stats.Memory.Total())
	}
	if stats.HeapBudget != 0 {
		b.free = min(b.free, stats.HeapBudget-min(stats.HeapUsage, stats.HeapBudget))
	}
}

func (b *rayPoseBudget) plan(nodes, triangles uint64, vertices int, gpu bool) bool {
	// The host pathway reuses one vertex scratch slice across all poses.
	// GPU tasks directly gather referenced corners from the original mesh.
	if !gpu && uint64(vertices) > b.limit/16 {
		return false
	}
	sizes := [2]uint64{max(nodes, 256), max(triangles, 256)}
	var exact, rounded uint64
	for i, n := range sizes {
		if n > b.limit {
			return false
		}
		if n <= b.resident[i] {
			b.planned[i] = b.resident[i]
			continue
		}
		exact += n
		capacity := max(b.resident[i], 256)
		for capacity < n {
			capacity = min(capacity*2, b.limit)
		}
		rounded += capacity
		b.planned[i] = capacity
	}
	if exact > b.free {
		return false
	}
	if rounded > b.free {
		for i, n := range sizes {
			b.planned[i] = max(n, b.resident[i])
		}
	}
	return true
}
