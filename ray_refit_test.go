package render

import (
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func portableRayBoxes(n int) bvhBuilder {
	b := bvhBuilder{lo: make([]mgl32.Vec3, n), hi: make([]mgl32.Vec3, n)}
	for i := range n {
		b.lo[i] = mgl32.Vec3{2 * float32(i%128), 0, 2 * float32(i/128)}
		b.hi[i] = b.lo[i].Add(mgl32.Vec3{1, 1, 1})
	}
	return b
}

func TestRayTopLevelRefit(t *testing.T) {
	var c rayTopLevel
	b := portableRayBoxes(129)
	check := func() {
		t.Helper()
		if !c.update(&b) || c.update(&b) {
			t.Fatal("wrong change detection")
		}
		if len(b.lo) == 0 {
			if len(b.nodes) != 1 || b.nodes[0].lo[0] <= b.nodes[0].hi[0] {
				t.Fatal("empty scene must have an inverted box")
			}
			return
		}
		var cost float64
		for i, n := range b.nodes {
			cost += rayNodeArea(&n)
			if n.count == 1 {
				slot := b.order[n.leftOrFirst]
				if b.lo[slot] != n.lo || b.hi[slot] != n.hi || c.leaf[slot] != uint32(i) {
					t.Fatalf("stale leaf %d", i)
				}
				continue
			}
			left, right := b.nodes[n.leftOrFirst], b.nodes[n.leftOrFirst+1]
			for j := range 3 {
				if n.lo[j] != min(left.lo[j], right.lo[j]) || n.hi[j] != max(left.hi[j], right.hi[j]) {
					t.Fatalf("stale branch %d", i)
				}
			}
		}
		if cost != c.cost {
			t.Fatalf("incorrect aggregate area %g != %g", cost, c.cost)
		}
	}
	check()
	order := slices.Clone(b.order)
	initial := c.initial
	for _, i := range []int{0, 1, 4, 17, 122} {
		b.lo[i][1] -= 0.25
	}
	check()
	if !slices.Equal(order, b.order) || initial != c.initial {
		t.Fatal("small motion rebuilt the tree")
	}
	b.hi[17][1] += 1 << 15
	check()
	if initial == c.initial {
		t.Fatal("poor traversal cost did not trigger rebuild")
	}
	for _, n := range []int{63, 1, 0, 3} {
		boxes := portableRayBoxes(n)
		b.lo, b.hi = boxes.lo, boxes.hi
		check()
	}
	// A native frame drops portable nodes and assigns its own ordering.
	b.nodes = b.nodes[:0]
	check()
}

// Measure only top-level tree maintenance after updating one of 10,000 boxes.
func BenchmarkRayTopLevel(b *testing.B) {
	for _, name := range []string{"rebuild", "refit"} {
		b.Run(name, func(b *testing.B) {
			var c rayTopLevel
			t := portableRayBoxes(10000)
			c.update(&t)
			t.hi[42][1] = 1.25
			c.update(&t)
			b.ReportAllocs()
			for b.Loop() {
				t.hi[42][1] = 2.25 - t.hi[42][1]
				if name == "refit" {
					c.update(&t)
				} else {
					t.build(1)
				}
			}
		})
	}
}
