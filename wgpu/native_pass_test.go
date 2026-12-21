package wgpu

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestNativePassValidation(t *testing.T) {
	d := openTest(t)
	defer d.Close()
	var c gfx.CommandList
	job := gfx.NativeCompute{Backend: gfx.BackendSoftware, Record: func(uintptr, uintptr, uintptr, []uintptr) error {
		t.Fatal("invalid pass invoked native callback")
		return nil
	}}
	c.Native(job)
	if _, err := d.Submit(&c); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("unexpected backend error: %v", err)
	}
	saved := c.NativePasses
	c.Reset()
	if len(c.NativePasses) != 0 || saved[0].Record != nil {
		t.Fatal("reset retained a provider")
	}
	job.Backend = gfx.BackendVulkan
	c.BeginCompute()
	c.Native(job)
	c.EndPass()
	if _, err := d.Submit(&c); err == nil {
		t.Fatal("accepted a nested native pass")
	}
	if d.Caps().Backend != gfx.BackendVulkan {
		return
	}
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "sampled only", Width: 4, Height: 4, Format: gfx.FormatRGBA16Float, Usage: gfx.TextureSampled, Tag: gfx.MemRenderTarget})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release(tex.Resource())
	c.Reset()
	job.Storage = []gfx.TextureID{tex}
	c.Native(job)
	if _, err = d.Submit(&c); err == nil {
		t.Fatal("imported a non-storage texture")
	}
}
