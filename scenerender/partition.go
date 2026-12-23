package scenerender

import (
	"cmp"
	"math"
	"slices"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render"
)

// Partition limits viewport mesh demand to a square of XZ cells about the
// camera. A zero Size disables partitioning. Radius is measured in cells.
// The ECS retains its entities and simulation. Camera-less captures can
// still request the entire scene.
type Partition struct {
	Size   float64
	Radius int
	// Always bypasses partitioning for large scenery or gameplay-critical
	// entities. Deduct their permanent costs before specifying Budget.
	Always func(uuid.UUID) bool
	// Estimate returns a reservation for a mesh or material GUID, including
	// implicit dependencies. The plugin charges repeated GUIDs just once.
	Estimate func(assets.GUID, assets.Kind) render.CellBytes
	Budget   render.CellBytes
}

func (c Partition) validate() error {
	if c.Size == 0 && c.Radius == 0 && c.Budget == (render.CellBytes{}) {
		return nil
	}
	if !(c.Size >= .01 && c.Size <= 1e6) || c.Radius < 0 || c.Radius > 64 {
		return core.Codef(core.CodeInvalid, "scenerender: invalid viewport partition size or radius")
	}
	if c.Estimate == nil && c.Budget != (render.CellBytes{}) {
		return core.Codef(core.CodeInvalid, "scenerender: a viewport partition budget needs asset estimates")
	}
	return nil
}

// PartitionStats counts the most recent partitioned viewport extraction.
// Admitted includes assets that are still loading. Reserved excludes
// outstanding captures and the previous frame's eviction grace period.
type PartitionStats struct {
	Admitted, Denied, Outside, Always int // mesh entities
	Cells, DeniedCells                int
	Reserved                          render.CellBytes
}

func (p *Plugin) PartitionStats() PartitionStats { return p.partition.stats }

type partitionItem struct {
	e    world.Entity
	pose world.GlobalTransform
	x, z int
}

type partitionState struct {
	active  bool
	x, z    float64
	items   []partitionItem
	seen    map[[2]int]struct{}
	charged map[assets.GUID]bool
	added   []assets.GUID
	stats   PartitionStats
}

func (a *partitionState) begin(eye mgl32.Vec3, size float64) {
	a.active = true
	a.x, a.z = math.Floor(float64(eye[0])/size), math.Floor(float64(eye[2])/size)
	a.items = a.items[:0]
	clear(a.charged)
	clear(a.seen)
	a.stats = PartitionStats{}
}

func (p *Plugin) queuePartition(e world.Entity) bool {
	a, c := &p.partition, &p.cfg.Partition
	g := p.pose(e)
	if g == nil || !finite3(g.Position) {
		return true
	}
	if c.Always != nil && c.Always(p.store.ID(e)) {
		a.stats.Always++
		return p.drawPlaced(e, g)
	}
	x := math.Floor(float64(g.Position[0])/c.Size) - a.x
	z := math.Floor(float64(g.Position[2])/c.Size) - a.z
	if math.Abs(x) > float64(c.Radius) || math.Abs(z) > float64(c.Radius) {
		a.stats.Outside++
		return true
	}
	if c.Estimate == nil {
		// Plain distance windows retain source order and need no sort.
		if a.seen == nil {
			a.seen = make(map[[2]int]struct{})
		}
		a.seen[[2]int{int(x), int(z)}] = struct{}{}
		a.stats.Cells = len(a.seen)
		a.stats.Admitted++
		return p.drawPlaced(e, g)
	}
	a.items = append(a.items, partitionItem{e: e, pose: *g, x: int(x), z: int(z)})
	return true
}

func (a *partitionState) charge(c *Partition, cost *render.CellBytes, id uuid.UUID, kind assets.Kind) bool {
	g := assets.GUID(id)
	if g.IsZero() || a.charged[g] {
		return true
	}
	if !cost.Reserve(c.Estimate(g, kind), c.Budget) {
		return false
	}
	a.charged[g] = true
	a.added = append(a.added, g)
	return true
}

// A cell is either admitted as a whole or skipped. Undo tentative charges
// on rejection so a smaller cell can still fit later in the same frame.
func (p *Plugin) admitCell(items []partitionItem) bool {
	a, c := &p.partition, &p.cfg.Partition
	if a.charged == nil {
		a.charged = make(map[assets.GUID]bool)
	}
	a.added = a.added[:0]
	next := a.stats.Reserved
	for _, item := range items {
		mi := p.inst.Get(item.e)
		if !a.charge(c, &next, mi.Mesh, assets.KindMesh) || !a.charge(c, &next, mi.Material, assets.KindMaterial) {
			for _, g := range a.added {
				delete(a.charged, g)
			}
			return false
		}
	}
	a.stats.Reserved = next
	return true
}

func (p *Plugin) drawPartition() {
	a := &p.partition
	// Preserve storage order within each cell.
	slices.SortStableFunc(a.items, func(i, j partitionItem) int {
		return cmp.Or(cmp.Compare(i.x*i.x+i.z*i.z, j.x*j.x+j.z*j.z), cmp.Compare(i.z, j.z), cmp.Compare(i.x, j.x))
	})
	for items := a.items; len(items) != 0; {
		n := 1
		for n < len(items) && items[n].x == items[0].x && items[n].z == items[0].z {
			n++
		}
		cell := items[:n]
		items = items[n:]
		if !p.admitCell(cell) {
			a.stats.DeniedCells++
			a.stats.Denied += n
			continue
		}
		a.stats.Cells++
		a.stats.Admitted += n
		for i := range cell {
			p.drawPlaced(cell[i].e, &cell[i].pose)
		}
	}
	a.active = false
}
