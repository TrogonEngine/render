package wgpu

import (
	"bytes"
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// TestReadBuffer writes a known pattern and reads back part of it; an
// unaligned or out-of-range read fails.
func TestReadBuffer(t *testing.T) {
	for _, b := range []gfx.Backend{gfx.BackendSoftware, gfx.BackendVulkan} {
		t.Run(string(b), func(t *testing.T) {
			d, err := Open(Config{Backend: b, NoFallback: true})
			if errors.Is(err, gfx.ErrNoAdapter) || errors.Is(err, gfx.ErrUnsupported) {
				t.Skipf("no %s adapter on this machine: %v", b, err)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := d.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			}()
			var _ gfx.BufferReader = d
			data := make([]byte, 256)
			for i := range data {
				data[i] = byte(3*i + 1)
			}
			buf, err := d.CreateBuffer(&gfx.BufferDesc{Label: "readback.test", Size: uint64(len(data)),
				Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc})
			if err != nil {
				t.Fatal(err)
			}
			defer d.Release(buf.Resource())
			if err := d.WriteBuffer(buf, 0, data); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, 64)
			if err := d.ReadBuffer(buf, 128, got); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, data[128:192]) {
				t.Fatalf("read %v, want %v", got, data[128:192])
			}
			if d.ReadBuffer(buf, 2, got) == nil || d.ReadBuffer(buf, 224, got) == nil {
				t.Fatal("an unaligned or out-of-range read succeeded")
			}
		})
	}
}
