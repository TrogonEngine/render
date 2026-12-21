package render

import (
	"bytes"
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestResidentLightBuffers(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	dev := &residentCapture{Device: d, images: make(map[gfx.BufferID]*residentImage)}
	r.dev = dev
	var lb lightBuffers
	create := func() {
		t.Helper()
		if err := lb.create(dev, "test", 128); err != nil {
			t.Fatal(err)
		}
	}
	create()
	defer lb.free(r)
	lights := make([]gfx.Light, 4)
	for i := range lights {
		lights[i] = gfx.Light{Position: mgl32.Vec3{float32(i), 0, -4}, Range: 2, Intensity: 1, Color: mgl32.Vec3{1, 1, 1}}
	}
	upload := func() error {
		lb.reset()
		for i := range lights {
			lb.add(&lights[i], -1, clusterSpan{})
		}
		lb.fill()
		return lb.upload(dev)
	}
	check := func(n, indices, headers int) {
		t.Helper()
		if err := upload(); err != nil {
			t.Fatal(err)
		}
		for _, buf := range []struct {
			id   gfx.BufferID
			data []byte
			size int
		}{
			{lb.lights, lb.lightData, n * gpuLightSize},
			{lb.indices, lb.indexData, indices * 4},
			{lb.clusters, lb.clusterData[:], headers * 8},
		} {
			im := dev.images[buf.id]
			writes := 0
			if buf.size > 0 {
				writes = 1
			}
			im.check(t, writes, buf.size)
			if !bytes.Equal(im.data[:len(buf.data)], buf.data) {
				t.Fatalf("stale bytes for %d", buf.id)
			}
		}
	}
	check(4, 1, clusterCount)
	check(0, 0, 0)
	lights[2].Intensity++
	check(1, 0, 0)
	im := dev.images[lb.lights]
	if im.offset != 2*gpuLightSize {
		t.Fatal("wrong light offset", im.offset)
	}
	lights[0].Intensity++
	lights[3].Intensity++
	im.failAt = 2
	if !errors.Is(upload(), errSpanWrite) {
		t.Fatal("missing light upload failure")
	}
	im.check(t, 2, gpuLightSize)
	im.failAt = 0
	lights[0].Intensity--
	check(4, 0, 0)
	lights = lights[:2]
	check(0, 1, 0)
	lights = lights[:4]
	check(0, 1, 0)

	// Compute overwrites both output buffers. Switching back to CPU
	// must populate them again even when the former CPU bytes match.
	lb.gpu, lb.bounded = &viewClusterGPU{}, true
	lb.selectGPU(gpuClusterThreshold)
	lb.selectGPU(0)
	lb.gpu = nil
	check(0, 1, clusterCount)
	lb.free(r)
	create()
	check(4, 1, clusterCount)
}

func TestResidentClusterInput(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	dev := &residentCapture{Device: d, images: make(map[gfx.BufferID]*residentImage)}
	r.dev = dev
	const size = 4 * gpuClusterLightSize
	id, err := dev.CreateBuffer(&gfx.BufferDesc{Label: "test.cluster", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Defer(id.Resource())
	g := &viewClusterGPU{lights: id, lightData: make([]byte, size)}
	lb := lightBuffers{gpu: g, onGPU: true, words: 1}
	for i := range 4 {
		lb.add(&gfx.Light{}, -1, clusterSpan{x1: int32(i)})
	}
	check := func(writes, n int) {
		t.Helper()
		if err := lb.dispatch(r); err != nil {
			t.Fatal(err)
		}
		dev.images[id].check(t, writes, n*gpuClusterLightSize)
		if !bytes.Equal(g.lightData, dev.images[id].data) {
			t.Fatal("stale compute input")
		}
	}
	check(1, 4)
	check(0, 0)
	lb.bins[2].span.x1++
	lb.dirty = true
	check(1, 1)
	if dev.images[id].offset != 2*gpuClusterLightSize {
		t.Fatal("wrong input slot")
	}
	lb.dirty = true // a failed submit can require another dispatch
	check(0, 0)
}

func TestResidentDecals(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	dev := &residentCapture{Device: d, images: make(map[gfx.BufferID]*residentImage)}
	r.dev = dev
	var p gfx.FramePacket
	for i := range 17 {
		p.Decals = append(p.Decals, gfx.Decal{Transform: mgl32.Translate3D(float32(i), 0, -2)})
	}
	p.Decals = p.Decals[:4]
	check := func(writes, n int) {
		t.Helper()
		if err := r.prepareDecals(&p); err != nil {
			t.Fatal(err)
		}
		im := dev.images[r.decals.buf]
		im.check(t, writes, n*decalStride)
		if !bytes.Equal(im.data[:len(r.decals.data)], r.decals.data) {
			t.Fatal("stale decal bytes")
		}
	}
	check(1, 4)
	check(0, 0)
	p.Decals[2].Color[0]++
	check(1, 1)
	im := dev.images[r.decals.buf]
	if im.offset != 2*decalStride {
		t.Fatal("wrong decal offset", im.offset)
	}
	p.Decals[0].Color[1]++
	p.Decals[3].Color[1]++
	im.failAt = 2
	if !errors.Is(r.prepareDecals(&p), errSpanWrite) {
		t.Fatal("missing decal upload failure")
	}
	im.check(t, 2, decalStride)
	im.failAt = 0
	p.Decals[0].Color[1]--
	check(1, 4)
	p.Decals = p.Decals[:2]
	check(0, 0)
	p.Decals = p.Decals[:4]
	check(0, 0)
	p.Decals = p.Decals[:17]
	check(1, 17)
	p.Decals = p.Decals[:4]
	surface := func(writes, n int) {
		t.Helper()
		if err := r.prepareDecals(&p); err != nil {
			t.Fatal(err)
		}
		s := &r.decals.surface
		im := dev.images[s.buffer]
		im.check(t, writes, n)
		if !bytes.Equal(im.data, s.data[:]) {
			t.Fatal("stale surface uniform")
		}
	}
	all := func(gfx.Decal) bool { return true }
	if err := r.SetSurfaceDecals(all); err != nil {
		t.Fatal(err)
	}
	surface(1, gpuSurfaceDecalsSize)
	surface(0, 0)
	p.Decals[2].Color[2]++
	surface(1, 16)
	if err := r.SetSurfaceDecals(nil); err != nil {
		t.Fatal(err)
	}
	if err := r.SetSurfaceDecals(all); err != nil {
		t.Fatal(err)
	}
	surface(1, gpuSurfaceDecalsSize)
}
