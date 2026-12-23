package render

import (
	"context"
	"math"
	"sync/atomic"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// The worker receives only owned data. It never looks up renderer handles
// or touches a packet, which the caller can reuse as soon as Render returns.
type propKey struct {
	mesh     gfx.MeshID
	material gfx.MaterialID
	submesh  uint32
	model    mgl32.Mat4
}

type propTree struct {
	keys      []propKey
	slots     []uint32
	nodes     []bvhNode
	candidate []bool
	shadows   bool
}

type propBuild struct {
	tree  propTree
	boxes bvhBuilder
}

type autoIndex struct {
	tasks    *core.TaskGroup
	current  *propTree
	pending  chan *propTree
	stop     atomic.Bool
	cooldown int
	sparse   bool
}

func (a *autoIndex) close() error {
	a.stop.Store(true)
	var err error
	if a.tasks != nil {
		err = a.tasks.Shutdown(0)
	}
	a.current, a.pending = nil, nil
	return err
}

// Keep the original packet order, picking IDs and per-slot LOD queries.
// Only a matching, definitely invisible entry may bypass normal processing.
func (t *propTree) reject(i int, in *gfx.Instance) bool {
	if i >= len(t.keys) || t.candidate[i] {
		return false
	}
	k := &t.keys[i]
	return k.mesh != 0 && k.mesh == in.Mesh && k.material == in.Material &&
		k.submesh == in.Submesh && in.Palette == 0 && k.model == in.Transform
}

func (t *propTree) mark(c *instanceCamera, i uint32) {
	n := &t.nodes[i]
	if c.outside(n) {
		return
	}
	if n.count != 0 {
		for _, slot := range t.slots[n.leftOrFirst : n.leftOrFirst+n.count] {
			t.candidate[slot] = true
		}
		return
	}
	t.mark(c, n.leftOrFirst)
	t.mark(c, n.leftOrFirst+1)
}

const indexThreshold = 2048

func (a *autoIndex) begin(c *instanceCamera, count int) (*propTree, *propBuild) {
	if a.pending != nil {
		select {
		case a.current = <-a.pending:
			a.pending = nil
		default:
			return nil, nil
		}
	}
	if count < indexThreshold {
		a.current = nil
		a.sparse = false
		return nil, nil
	}
	if !c.enabled || count > math.MaxInt32 {
		return nil, nil
	}
	if a.cooldown > 0 {
		a.cooldown--
	}
	if t := a.current; t != nil {
		// A tree built without shadow passes may include casters.
		if c.shadows && !t.shadows || c.encloses(&t.nodes[0]) {
			return nil, nil
		}
		clear(t.candidate)
		t.mark(c, 0)
		return t, nil
	}
	if !a.sparse || a.cooldown != 0 {
		return nil, nil
	}
	a.cooldown = 120
	return nil, &propBuild{
		tree:  propTree{keys: make([]propKey, count), slots: make([]uint32, 0, count), shadows: c.shadows},
		boxes: bvhBuilder{lo: make([]mgl32.Vec3, 0, count), hi: make([]mgl32.Vec3, 0, count), stop: &a.stop},
	}
}

// Only record previously rejected, rigid single-level meshes. Visible
// instances already need full processing, and a moving camera re-tests
// every intersecting leaf with the existing exact sphere test.
func (b *propBuild) record(i int, in *gfx.Instance, sphere mgl32.Vec4) {
	if in.Palette != 0 {
		return
	}
	const limit = math.MaxFloat32 / (4 * bvhBins)
	for j := range 3 {
		if !(math.Abs(float64(sphere[j]))+float64(sphere[3]) <= limit) {
			return
		}
	}
	r := sphere[3]
	e := mgl32.Vec3{r, r, r}
	b.tree.keys[i] = propKey{in.Mesh, in.Material, in.Submesh, in.Transform}
	b.tree.slots = append(b.tree.slots, uint32(i))
	b.boxes.lo = append(b.boxes.lo, sphere.Vec3().Sub(e))
	b.boxes.hi = append(b.boxes.hi, sphere.Vec3().Add(e))
}

func (a *autoIndex) finish(t *propTree, b *propBuild, count, rejected, hits int) {
	a.sparse = rejected >= count/4 && count >= indexThreshold
	if t != nil && (hits < len(t.slots)/4 || hits < rejected/2) {
		// Avoid rebuilding every frame for reordered or dynamic scenes.
		a.current = nil
	}
	if b == nil || len(b.tree.slots) < count/4 {
		return
	}
	result := make(chan *propTree, 1)
	if a.tasks == nil {
		a.tasks = core.NewTaskGroup(context.Background(), "render.instances", nil)
	}
	// A failed build closes the channel with no tree. Keep rendering
	// with ordinary culling and report the task error at shutdown.
	if err := a.tasks.Go("index", func(context.Context) error {
		defer close(result)
		b.boxes.build(16)
		tree := b.tree
		tree.nodes = b.boxes.nodes
		tree.candidate = make([]bool, len(tree.keys))
		tree.slots = make([]uint32, len(b.boxes.order))
		for i, j := range b.boxes.order {
			tree.slots[i] = b.tree.slots[j]
		}
		result <- &tree
		return nil
	}); err == nil {
		a.pending = result
	}
}
