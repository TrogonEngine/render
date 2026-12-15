package wgpu

import "time"

// heapReportAge is how long one report of the driver is used. The query
// crosses into the driver, and the renderer asks for its stats every frame.
const heapReportAge = 250 * time.Millisecond

// memoryBudgeter is the adapter's report of device-local memory. Older
// versions of the GPU library lack it, and other backends than Vulkan
// report nothing; the renderer then has only its configured budget.
type memoryBudgeter interface {
	MemoryBudget() (budget, usage uint64, ok bool)
}

// heapReport keeps the driver's last report.
type heapReport struct {
	at            time.Time
	budget, usage uint64
	tagged        uint64 // live tagged memory at that time
}

// read returns the budget and use, asking the driver again when the last
// report is old. In between, the use follows this device's own
// allocations, so a burst of uploads cannot overrun an old report.
func (h *heapReport) read(m memoryBudgeter, now time.Time, tagged uint64) (budget, usage uint64) {
	if h.at.IsZero() || now.Sub(h.at) >= heapReportAge {
		var ok bool
		if h.budget, h.usage, ok = m.MemoryBudget(); !ok {
			h.budget, h.usage = 0, 0
		}
		h.at, h.tagged = now, tagged
	}
	if h.budget == 0 {
		return 0, 0
	}
	if tagged >= h.tagged {
		return h.budget, h.usage + tagged - h.tagged
	}
	return h.budget, h.usage - min(h.usage, h.tagged-tagged)
}
