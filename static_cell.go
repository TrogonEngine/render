package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// CellLOD replaces an entire cell with a cheaper representation. Distances
// are measured from the nearest camera to the full-detail bounds, in world
// units. Switch out at Far and return below Near. Instances use cell space.
type CellLOD struct {
	Near, Far float32
	Instances []gfx.Instance
	// CrossFade uses complementary pixel coverage across [Near, Far].
	// The final level may be empty to smoothly retire distant scenery.
	CrossFade bool
}

type cellLevel struct {
	near, far float32
	batch     *StaticBatch
	fade      bool
}

// StaticCell is one independently editable region of visual scenery. It
// owns copies of instance data but no meshes, materials or gameplay state.
// Use a separate cell per placement so each has its own transition history.
type StaticCell struct {
	// ShadowLOD allows distance levels to replace shadow casters as well
	// as visible geometry. Enable only when proxies also cast shadows.
	// Off-camera casters still participate in the selected level.
	ShadowLOD bool
	// PivotLOD blends the first CrossFade level by distance to each
	// instance origin. Use matching origins for parts and replacements.
	// Subsequent transitions (e.g. grouped trees) remain cell-wide.
	PivotLOD bool
	owner    *Renderer
	levels   []cellLevel
	current  int
	queued   bool // duplicate guard within one AppendCells call
}

// CellPlacement expresses the cell origin relative to the packet's origin.
// A moving origin does not invalidate any of the spatial indices.
type CellPlacement struct {
	Cell   *StaticCell
	Offset mgl32.Vec3
}

// CellStats describes one AppendCells call, before ordinary mesh culling.
type CellStats struct {
	Full, Reduced, Culled int // cells
	Source, Candidates    int // full-detail records and records appended
}

// NewStaticCell builds spatial indices on the render thread. Supply distant
// representations in increasing distance order. No levels means full detail.
func (r *Renderer) NewStaticCell(full []gfx.Instance, lods ...CellLOD) (*StaticCell, error) {
	c := &StaticCell{owner: r}
	if err := c.Replace(full, lods...); err != nil {
		return nil, err
	}
	return c, nil
}

// Replace validates and builds the complete replacement before publishing
// it. Omitting the LODs drops stale proxies immediately after an edit.
func (c *StaticCell) Replace(full []gfx.Instance, lods ...CellLOD) error {
	if c == nil || c.owner == nil {
		return fmt.Errorf("render: uninitialized static cell")
	}
	if c.owner.closed {
		return gfx.ErrClosed
	}
	if len(full) == 0 && len(lods) > 0 {
		return fmt.Errorf("render: proxies require a nonempty source cell")
	}
	var prev float32
	for i, l := range lods {
		if !(l.Near > 0 && l.Near >= prev && l.Far >= l.Near && l.Far <= math.MaxFloat32) || l.Far == prev || l.CrossFade && l.Far == l.Near || len(l.Instances) == 0 && (!l.CrossFade || i != len(lods)-1) {
			return fmt.Errorf("render: invalid static cell level %d", i+1)
		}
		prev = l.Far
	}
	base, err := c.owner.NewStaticBatch(full)
	if err != nil {
		return err
	}
	levels := make([]cellLevel, len(lods)+1)
	levels[0].batch = base
	for i, l := range lods {
		b, err := c.owner.NewStaticBatch(l.Instances)
		if err != nil {
			return fmt.Errorf("render: static cell level %d: %w", i+1, err)
		}
		levels[i+1] = cellLevel{l.Near, l.Far, b, l.CrossFade}
	}
	c.levels, c.current = levels, 0
	return nil
}

// Level reports the last selected level. Zero is the original scenery.
func (c *StaticCell) Level() int { return c.current }

func (c *StaticCell) selectLevel(eyes []lodView, offset mgl32.Vec3) (int, float32) {
	if len(eyes) == 0 || len(c.levels) == 1 {
		return 0, 0
	}
	bounds := &c.levels[0].batch.nodes[0]
	nearest := float64(math.MaxFloat64)
	for _, eye := range eyes {
		var sq float64
		for i, pos := range eye.eye {
			x := pos - offset[i]
			d := float64(max(bounds.lo[i]-x, x-bounds.hi[i], 0))
			sq += d * d
		}
		nearest = min(nearest, sq)
	}
	distance := math.Sqrt(nearest)
	k := c.current
	for k > 0 {
		threshold := c.levels[k].near
		if c.levels[k].fade {
			threshold = c.levels[k].far
		}
		if distance >= float64(threshold) {
			break
		}
		k--
	}
	for k+1 < len(c.levels) && distance >= float64(c.levels[k+1].far) {
		k++
	}
	if k+1 < len(c.levels) {
		next := c.levels[k+1]
		if next.fade && distance > float64(next.near) {
			t := float32((distance - float64(next.near)) / float64(next.far-next.near))
			return k, t * t * (3 - 2*t)
		}
	}
	return k, 0
}

// AppendCells selects detail per placement across all packet
// views. Set the final views, environment and lights first. On invalid input
// the packet and all level histories are unchanged.
func (r *Renderer) AppendCells(p *gfx.FramePacket, cells []CellPlacement) (CellStats, error) {
	var stats CellStats
	if r.closed {
		return stats, gfx.ErrClosed
	}
	for i, place := range cells {
		c := place.Cell
		problem := ""
		switch {
		case c == nil || c.owner != r:
			problem = "foreign static cell"
		case c.queued:
			problem = "duplicate static cell"
		default:
			for _, x := range place.Offset {
				if !(x >= -math.MaxFloat32 && x <= math.MaxFloat32) {
					problem = "invalid cell offset"
				}
			}
		}
		if problem != "" {
			for _, prev := range cells[:i] {
				prev.Cell.queued = false
			}
			return stats, fmt.Errorf("render: %s at %d", problem, i)
		}
		c.queued = true
	}
	// Derive camera positions and planes once for the entire loaded window.
	r.lod.reset(p, r.views)
	eyes := r.lod.views
	all := len(p.Probes) > 0 || !r.cfg.DisableRayTracing && (p.Environment.RayTracing || r.stats.Preset == "High")
	shadows := r.hasShadowLights(p)
	cam := r.packetCamera(p, shadows)
	start := len(p.Instances)
	for _, place := range cells {
		c := place.Cell
		c.queued = false
		base := c.levels[0].batch
		stats.Source += len(base.instances)
		if len(base.instances) == 0 {
			stats.Culled++
			continue
		}
		k := 0
		var fade float32
		canReduce := !all && (c.ShadowLOD || !shadows || !base.casts)
		if canReduce {
			k, fade = c.selectLevel(eyes, place.Offset)
		}
		c.current = k
		first := len(p.Instances)
		if canReduce && c.PivotLOD && k == 0 && len(eyes) > 0 && len(c.levels) > 1 && c.levels[1].fade {
			next := &c.levels[1]
			a, b := float64(next.near), float64(next.far)
			// Keep the cell blend as a floor for off-centre meshes whose
			// origin can lie outside the full-detail geometry bounds.
			q := pivotQuery{eyes: eyes, offset: place.Offset, near: a, far: b, near2: a * a, far2: b * b, minFade: fade}
			q.append(p, base, cam, shadows)
			q.incoming = true
			q.append(p, next.batch, cam, shadows)
		} else {
			appendCellBatch(p, c.levels[k].batch, cam, all, shadows, place.Offset, fade)
			if fade > 0 {
				appendCellBatch(p, c.levels[k+1].batch, cam, all, shadows, place.Offset, -fade)
			}
		}
		switch {
		case len(p.Instances) == first:
			stats.Culled++
		case k == 0:
			stats.Full++
		default:
			stats.Reduced++
		}
		translateStatic(p.Instances[first:], place.Offset)
	}
	stats.Candidates = len(p.Instances) - start
	return stats, nil
}

func translateStatic(instances []gfx.Instance, offset mgl32.Vec3) {
	if offset == (mgl32.Vec3{}) {
		return
	}
	for i := range instances {
		for k := range 3 {
			instances[i].Transform[12+k] += offset[k]
		}
	}
}

func appendCellBatch(p *gfx.FramePacket, b *StaticBatch, cam instanceCamera, all, shadows bool, offset mgl32.Vec3, fade float32) {
	if len(b.nodes) == 0 {
		return
	}
	first := len(p.Instances)
	if !cam.enabled || all || shadows && b.casts {
		p.Instances = append(p.Instances, b.instances...)
	} else {
		local := cam
		local.translate(offset)
		if local.encloses(&b.nodes[0]) {
			p.Instances = append(p.Instances, b.instances...)
		} else {
			p.Instances = b.appendNode(p.Instances, &local, 0)
		}
	}

	if fade != 0 {
		for i := first; i < len(p.Instances); i++ {
			p.Instances[i].Fade = fade
		}
	}
}
