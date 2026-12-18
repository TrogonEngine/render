package render

import (
	"encoding/binary"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestGPUCasterLifetime(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 2}, Config{GPUShadowCulling: true, Cascades: 2})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	draw := func(n int) {
		p := packet([]gfx.MeshID{id}, n)
		p.Sun.Shadows = true
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		stats := r.GPUShadowStats()
		want := GPUShadowStats{}
		if n >= gpuCasterMinBatch {
			want = GPUShadowStats{Batches: 1, Candidates: uint32(n), Layers: 2}
		}
		if stats != want {
			t.Fatalf("%d: %+v want %+v", n, stats, want)
		}
	}
	draw(255)
	draw(256)
	old := r.gpuCasters.out
	draw(1025)
	if old == 0 || r.gpuCasters.out == old {
		t.Fatal("stale buffer after growth")
	}
	for range instanceTrimFrames {
		draw(21)
	}
	if r.gpuCasters.out != 0 || len(r.views[0].casterGroups) != 0 {
		t.Fatal("idle buffers retained")
	}
	draw(512)
}

func TestGPUCasterIndirect(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan to verify GPU counts")
	}
	d, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	r, err := New(d, Config{GPUShadowCulling: true, Cascades: 2, ShadowSize: 256})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id, other}, 1031)
	p.Sun.Shadows = true
	for _, every := range []int{3, 0, 1} {
		for i := range p.Instances {
			x := float32(5000)
			if every != 0 && i%every == 0 {
				x = 0
			}
			p.Instances[i].Transform = mgl32.Translate3D(x, 0, -3)
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if stats := r.GPUShadowStats(); stats.Batches != 2 || stats.Candidates != 1031 || stats.Layers != 2 {
			t.Fatalf("inactive GPU path: %+v", stats)
		}
		buf := make([]byte, 2*casterDrawBytes)
		if err := d.ReadBuffer(r.gpuCasters.args, 0, buf); err != nil {
			t.Fatal(err)
		}
		planes := casterPlanes(r.views[0].shadowVP[1])
		for _, b := range r.depthBatches {
			var want uint32
			for j := range b.count {
				if planes.inside(r.spheres[r.order[b.first+j]]) {
					want++
				}
			}
			record := buf[(b.casterSlot-1)*casterDrawBytes:]
			if binary.LittleEndian.Uint32(record) != 3 || binary.LittleEndian.Uint32(record[4:]) != want || binary.LittleEndian.Uint32(record[16:]) != 0 {
				t.Fatalf("every %d: got %v want 3 indices, %d instances, base 0", every, record[:20], want)
			}
		}
	}
}

type rejectGPUCasterArgs struct{ gfx.Device }

func (d rejectGPUCasterArgs) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Label == "caster.args" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}

func TestGPUCasterFallback(t *testing.T) {
	for _, mode := range []string{"disabled", "storage limit", "allocation"} {
		t.Run(mode, func(t *testing.T) {
			r, d := newRenderer(t, null.Config{}, Config{GPUShadowCulling: mode != "disabled"})
			defer closeAll(t, r, d)
			if mode == "allocation" {
				r.dev = rejectGPUCasterArgs{d}
			}
			if mode == "storage limit" {
				r.limits.MaxStorageBuffersPerShaderStage = 4
			}
			id, err := r.CreateMesh(cube())
			if err != nil {
				t.Fatal(err)
			}
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{id}, 512)
			p.Sun.Shadows = true
			for range 2 {
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
				if r.GPUShadowStats() != (GPUShadowStats{}) || r.Stats().CulledCasters == 0 || r.gpuCasters.out != 0 {
					t.Fatal("missing CPU fallback or retained scratch")
				}
			}
		})
	}
}
