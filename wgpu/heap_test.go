package wgpu

import (
	"testing"
	"time"
)

type fakeHeap struct {
	budget, usage uint64
	ok            bool
	asked         int
}

func (f *fakeHeap) MemoryBudget() (uint64, uint64, bool) {
	f.asked++
	return f.budget, f.usage, f.ok
}

func TestHeapReport(t *testing.T) {
	f := &fakeHeap{budget: 1000, usage: 300, ok: true}
	var h heapReport
	now := time.Unix(1, 0)
	for _, tc := range []struct {
		name          string
		after         time.Duration
		tagged        uint64
		budget, usage uint64
		asked         int
	}{
		{"first", 0, 200, 1000, 300, 1},
		{"an upload in the same frame", 0, 450, 1000, 550, 1},
		{"a release", heapReportAge / 2, 50, 1000, 150, 1},
		{"old report", heapReportAge, 50, 1000, 300, 2},
	} {
		budget, usage := h.read(f, now.Add(tc.after), tc.tagged)
		if budget != tc.budget || usage != tc.usage || f.asked != tc.asked {
			t.Errorf("%s: %d, %d after %d queries", tc.name, budget, usage, f.asked)
		}
	}
	f.ok = false
	if budget, usage := h.read(f, now.Add(time.Hour), 50); budget != 0 || usage != 0 {
		t.Errorf("no report gave %d, %d", budget, usage)
	}
	if n := testing.AllocsPerRun(100, func() { h.read(f, now, 50) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}
