package dynamicgi

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestProbePriorityFairness(t *testing.T) {
	for _, budget := range []int{1, 2, 3, 8, 16} {
		const n = 17
		g, err := New(gfx.IrradianceVolume{Min: vec{}, Max: vec{n - 1, 0, 0}, Res: [3]int{n, 1, 1}}, 8)
		if err != nil {
			t.Fatal(err)
		}
		var q probeQueue
		var e edits
		e.add(g.current.Max)
		var seen [n]bool
		for tick := range 2 * n {
			q.prioritize(g, e, budget)
			if tick == 0 && q.order[0] != n-1 {
				t.Fatal("nearest probe was not promoted", budget, q.order)
			}
			var unique [n]bool
			for i, k := range q.order {
				if unique[k] {
					t.Fatal("duplicate probe", q.order)
				}
				unique[k] = true
				if (i+n-g.next)%n < budget {
					seen[k] = true
				}
			}
			g.next = (g.next + budget) % n
		}
		for k, ok := range seen {
			if !ok {
				t.Errorf("budget %d starved probe %d", budget, k)
			}
		}
	}
}
func TestProbeMovedInstance(t *testing.T) {
	s := Scene{parts: []part{{Instance: gfx.Instance{Transform: mgl32.Translate3D(4, 2, 1)}}}, staging: []part{{Instance: gfx.Instance{Transform: mgl32.Translate3D(8, 3, 1)}}}}
	e := s.changedRegions(nil)
	if e.count != 2 || e.points[0] != (vec{8, 3, 1}) || e.points[1] != (vec{4, 2, 1}) {
		t.Fatal(e)
	}
}
