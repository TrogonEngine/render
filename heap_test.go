package render

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type reportedHeap struct {
	gfx.Device
	budget, usage uint64
}

func (d *reportedHeap) Stats() gfx.DeviceStats {
	s := d.Device.Stats()
	s.HeapBudget, s.HeapUsage = d.budget, d.usage
	return s
}

func TestDeviceAndUserTextureBudgets(t *testing.T) {
	for _, tc := range []struct {
		name                string
		user, driver, usage uint64
		dropped, over       uint64
	}{
		{"no report", 0, 0, 100, 0, 0},
		{"smaller user cap", 4, 1024, 0, 1, 0},
		{"smaller heap", 1024, 4, 0, 1, 0},
		{"driver overhead", 64, 128, 124, 1, 0},
		{"overhead within heap", 20, 128, 100, 0, 0},
		{"already exhausted", 0, 128, 129, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := null.New(null.Config{})
			d := &reportedHeap{Device: dev}
			r, err := New(d, Config{NoBackgroundPrewarm: true, Logger: quietLogger()})
			if err != nil {
				t.Fatal(err)
			}
			defer closeAll(t, r, dev)
			used := d.Stats().Memory.Total()
			if tc.user != 0 {
				r.cfg.VRAMBudget = used + tc.user
			}
			if tc.driver != 0 {
				d.budget = used + tc.driver
			}
			d.usage = used + tc.usage
			_, err = r.UploadTexture(&gfx.TextureData{Width: 2, Height: 2, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{checker(2, 2), checker(1, 1)}})
			if err != nil {
				t.Fatal(err)
			}
			if s := r.Stats().Memory; s.DroppedMips != tc.dropped || s.OverBudget != tc.over {
				t.Fatal(s)
			}
		})
	}
}
