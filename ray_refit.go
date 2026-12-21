package render

import "slices"

// Portable traversal uses one instance per leaf. Keep its ordering while
// the tree remains efficient, so moving one actor changes only its own
// shading record and the boxes along its path to the root.
type rayTopLevel struct {
	leaf             []uint32
	parent           []uint32
	pending          []uint32
	changed, records []uint32
	marked           []bool
	cost, initial    float64
}

// Accumulating differences in float64 avoids losing small changes when
// positions are far from the origin. Omit the constant factor of two.
func rayNodeArea(n *bvhNode) float64 {
	x := float64(n.hi[0]) - float64(n.lo[0])
	y := float64(n.hi[1]) - float64(n.lo[1])
	z := float64(n.hi[2]) - float64(n.lo[2])
	return x*y + y*z + z*x
}

func (c *rayTopLevel) build(t *bvhBuilder) {
	t.build(1)
	c.leaf = slices.Grow(c.leaf[:0], len(t.lo))[:len(t.lo)]
	c.parent = slices.Grow(c.parent[:0], len(t.nodes))[:len(t.nodes)]
	c.marked = slices.Grow(c.marked[:0], len(t.nodes))[:len(t.nodes)]
	clear(c.marked)
	c.cost = 0
	c.changed = c.changed[:0]
	for i := range t.nodes {
		n := &t.nodes[i]
		if n.count == 0 {
			c.parent[n.leftOrFirst], c.parent[n.leftOrFirst+1] = uint32(i), uint32(i)
		} else if len(t.order) != 0 {
			c.leaf[t.order[n.leftOrFirst]] = uint32(i)
		}
		c.cost += rayNodeArea(n)
	}
	c.initial = c.cost
}

// update returns whether the packed node buffer may need refreshing.
func (c *rayTopLevel) update(t *bvhBuilder) bool {
	if len(t.nodes) == 0 || len(t.order) != len(t.lo) {
		c.build(t)
		return true
	}
	c.start()
	for i := range c.leaf {
		c.touch(t, i)
	}
	if len(c.changed) == 0 {
		return false
	}
	if !c.refit(t) {
		c.build(t)
	}
	return true
}

func (c *rayTopLevel) start() {
	c.pending = c.pending[:0]
	c.changed = c.changed[:0]
	c.records = c.records[:0]
}

func (c *rayTopLevel) touch(t *bvhBuilder, i int) bool {
	index := c.leaf[i]
	n := &t.nodes[index]
	if n.lo == t.lo[i] && n.hi == t.hi[i] {
		return false
	}
	c.changed = append(c.changed, index)
	before := rayNodeArea(n)
	n.lo, n.hi = t.lo[i], t.hi[i]
	c.cost += rayNodeArea(n) - before
	for index != 0 {
		index = c.parent[index]
		if c.marked[index] {
			break
		}
		c.pending = append(c.pending, index)
		c.marked[index] = true
	}
	return true
}

func (c *rayTopLevel) refit(t *bvhBuilder) bool {
	// Parent indices are smaller than both children. Refit each marked
	// branch once, even when several poses changed under the same root.
	slices.Sort(c.pending)
	for i := len(c.pending) - 1; i >= 0; i-- {
		index := c.pending[i]
		c.marked[index] = false
		c.changed = append(c.changed, index)
		n := &t.nodes[index]
		before := rayNodeArea(n)
		left, right := &t.nodes[n.leftOrFirst], &t.nodes[n.leftOrFirst+1]
		for k := range 3 {
			n.lo[k] = min(left.lo[k], right.lo[k])
			n.hi[k] = max(left.hi[k], right.hi[k])
		}
		c.cost += rayNodeArea(n) - before
	}
	// As for the GI tree, rebuild when distant motion has stretched
	// formerly local groups across too much of the scene.
	return c.cost <= 2*c.initial
}
