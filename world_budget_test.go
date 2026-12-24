package render

import (
	"errors"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type trackedCollisions struct {
	t              *testing.T
	src            *travelSource
	fail           bool
	live           map[WorldKey]bool
	loads, unloads int
}

func (c *trackedCollisions) LoadCell(k WorldKey, origin [3]float64, items []gfx.Instance) error {
	if c.live[k] || c.src.loads[k] == 0 || len(items) != 1 || items[0].Transform[12] != .75 ||
		origin != [3]float64{16 * float64(k.X), 0, 16 * float64(k.Z)} {
		c.t.Fatalf("invalid load %v %v %+v", k, origin, items)
	}
	c.loads++
	c.live[k] = true
	if c.fail {
		c.fail = false
		return errors.New("collider rejected")
	}
	return nil
}
func (c *trackedCollisions) UnloadCell(k WorldKey) {
	if !c.live[k] || c.src.loads[k] == 0 {
		c.t.Fatalf("missing, duplicate or late unload %v", k)
	}
	c.unloads++
	delete(c.live, k)
}

func TestWorldStreamWorkingSet(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	items := []gfx.Instance{{Mesh: mesh, Transform: mgl32.Translate3D(.75, 0, 0)}}
	src := &travelSource{loads: map[WorldKey]int{}, data: func(WorldKey) []gfx.Instance { return items }}
	physics := &trackedCollisions{t: t, src: src, live: map[WorldKey]bool{}, fail: true}
	cfg := WorldStreamConfig{Size: 16, Capacity: 12, Polls: 3, Budget: CellBytes{CPU: 10, GPU: 12}, Collisions: physics}
	if _, err = r.NewWorldStream(cfg, src); err == nil {
		t.Fatal("missing estimates accepted")
	}
	cfg.Estimate = func(k WorldKey) CellBytes {
		if k.Layer == 1 {
			return CellBytes{CPU: 11, GPU: 1}
		}
		return CellBytes{CPU: 2, GPU: 3}
	}
	s, err := r.NewWorldStream(cfg, src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := []WorldFocus{{Position: [3]float64{-1, 0, 0}, Radius: 2}}
	if _, err = s.Update(f, 3); err == nil || len(physics.live) != 0 || len(src.loads) != 0 {
		t.Fatal("partial load retained", err, physics.live)
	}
	for i := range 1024 {
		f[0].Position[0] = float64((i - 512) * 16)
		for range 2 {
			st, err := s.Update(f, 3)
			if err != nil || st.Polled > 3 || st.Requested != 50 || st.Denied != 46 || st.Reserved != (CellBytes{CPU: 8, GPU: 12}) ||
				st.Pending+st.Resident != 4 || st.Resident != len(physics.live) || len(src.loads) > 4 {
				t.Fatalf("step %d: %+v %v", i, st, err)
			}
		}
		if len(physics.live) != 4 || !physics.live[WorldKey{X: int64(i - 512)}] {
			t.Fatalf("lost nearest cell at step %d: %v", i, physics.live)
		}
	}
	// A subcell walk must not rebuild the plan, touch assets or churn physics.
	if allocs := testing.AllocsPerRun(100, func() {
		f[0].Position[0] += .01
		if st, err := s.Update(f, 3); err != nil || st.Polled != 0 || st.Evicted != 0 {
			t.Fatal(st, err)
		}
	}); allocs != 0 {
		t.Errorf("steady-state allocations: %v", allocs)
	}
	if err := s.SetBudget(CellBytes{CPU: 2}); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Update(f, 3); err != nil || st.Evicted != 3 || st.Resident != 1 || st.Pending != 0 || st.Denied != 49 {
		t.Fatal("shrink", st, err)
	}
	if err := s.SetBudget(CellBytes{}); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		st, err := s.Update(f, 3)
		if err != nil || st.Denied != 38 {
			t.Fatal("capacity", st, err)
		}
	}
	if len(physics.live) != 12 {
		t.Fatal("restore", len(physics.live))
	}
	s.Close()
	s.Close()
	if len(physics.live)+len(src.loads) != 0 || physics.loads != physics.unloads {
		t.Fatal("leak", physics)
	}
}

func TestCellBytesOverflow(t *testing.T) {
	full := CellBytes{CPU: math.MaxUint64 - 1, GPU: math.MaxUint64}
	u := full
	if u.Reserve(CellBytes{1, 1}, CellBytes{}) || u != full || u.Reserve(CellBytes{2, 0}, CellBytes{}) || u != full {
		t.Fatal("overflow or partial charge", u)
	}
}
