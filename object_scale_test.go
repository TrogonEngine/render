package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

// A single instanced mesh, with the objects in and out of view interleaved.
// The null device measures CPU frame construction, not GPU execution.
func BenchmarkPropFrame(b *testing.B) {
	for _, every := range []int{1, 100} {
		b.Run(fmt.Sprintf("visible_1_in_%d", every), func(b *testing.B) {
			r, dev := newRenderer(b, null.Config{}, Config{})
			defer closeAll(b, r, dev)
			id, err := r.CreateMesh(cube())
			if err != nil {
				b.Fatal(err)
			}
			if err := r.PrewarmBuiltins(); err != nil {
				b.Fatal(err)
			}
			p := propPacket(id, every)
			if err := r.Render(p); err != nil {
				b.Fatal(err)
			}
			writes := &instanceWrites{Device: r.dev, r: r}
			r.dev = writes
			b.ReportAllocs()
			for b.Loop() {
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			var submitted uint64
			for _, c := range dev.LastSubmit().Cmds {
				if c.Op == gfx.OpDrawIndexed {
					submitted += uint64(c.Instances)
				}
			}
			b.ReportMetric(float64(submitted), "instances/frame")
			b.ReportMetric(float64(len(r.order)*instanceStride), "packed-B/frame")
			b.ReportMetric(float64(writes.bytes)/float64(b.N), "upload-B/frame")
		})
	}
}

// Isolate the draw group lookup and ordering step from pipeline creation.
func BenchmarkGroupLookup(b *testing.B) {
	for _, n := range []int{1, 8, 4096} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var d drawGroups
			var m mesh
			order := make([]int32, 16384)
			b.ReportAllocs()
			for b.Loop() {
				d.reset()
				for i := range order {
					order[i] = int32(i)
					d.add(&m, groupKey{mesh: 1, material: gfx.MaterialID(i % n)})
				}
				d.sort(order)
			}
		})
	}
}

type instanceWrites struct {
	gfx.Device
	r             *Renderer
	bytes, offset uint64
	calls         int
	fail          error
}

func (d *instanceWrites) WriteBuffer(id gfx.BufferID, offset uint64, data []byte) error {
	if id == d.r.instBuf {
		d.calls++
		d.bytes += uint64(len(data))
		d.offset = offset
		if d.fail != nil {
			return d.fail
		}
	}
	return d.Device.WriteBuffer(id, offset, data)
}

func TestInstanceSpanUpdates(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 128)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i%8), 0, -12)
	}
	w := &instanceWrites{Device: r.dev, r: r}
	r.dev = w
	check := func(start, n int) {
		t.Helper()
		w.calls, w.bytes, w.offset = 0, 0, 0
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		if w.calls > 1 || w.bytes != uint64(n*instanceStride) || w.offset != uint64(start*instanceStride) {
			t.Fatalf("got %d writes at byte %d for %d bytes, want records %d+%d", w.calls, w.offset, w.bytes, start, n)
		}
	}
	check(0, 128)
	check(0, 0)
	p.Instances[41].Transform[13]++
	check(41, 1)
	p.Instances[38].Color[2] = .2
	p.Instances[59].Color[2] = .5
	check(38, 22)
	p.Instances[7].Color[0] = .2
	w.fail = errors.New("write failed")
	if err := r.prepareInstances(p); !errors.Is(err, w.fail) {
		t.Fatal(err)
	}
	w.fail = nil
	check(0, 128)
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2}}}
	check(0, 129) // new allocation
	check(0, 0)   // stationary billboard
	p.Billboards[0].Spin = 1
	check(128, 1)
	p.Billboards = nil
	check(0, 0)
	p.Instances = p.Instances[:80]
	check(0, 0)
	p.Instances = p.Instances[:128]
	check(80, 48)
}

func TestPropVisibilityAndPicking(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 512)
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(0, 0, 12)
	}
	for i := 7; i < len(p.Instances); i += 8 {
		p.Instances[i].Transform = mgl32.Translate3D(0, 0, -12)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if len(r.order) != 64 || len(r.batches) != 1 || r.batches[0].count != 64 {
		t.Fatal("unexpected batch", r.batches)
	}
	for i := range r.order {
		if got := binary.LittleEndian.Uint32(r.instData[i*instanceStride+88:]); got != uint32(8*i+8) {
			t.Fatal("remapped pick ID", got)
		}
	}
	draws := 0
	for _, cmd := range dev.LastSubmit().Cmds {
		if cmd.Op == gfx.OpDrawIndexed {
			if cmd.Instances != 64 {
				t.Fatal(cmd)
			}
			draws++
		}
	}
	if draws != 2 {
		t.Fatal("expected one draw each for depth and colour", draws)
	}
	expect := func(n int) {
		t.Helper()
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		if len(r.order) != n {
			t.Fatalf("got %d instances, want %d", len(r.order), n)
		}
	}
	p.Views[0].View = mgl32.Translate3D(300, 0, 0)
	expect(0)
	p.Views[0].View = mgl32.Ident4()
	expect(64)
	p.Sun.Shadows = true
	expect(512)
	p.Sun.Shadows = false
	p.Lights = []gfx.Light{{Shadows: true}}
	expect(512)
	p.Lights = nil
	p.Probes = []gfx.ProbePlacement{{}}
	expect(512)
	p.Probes = nil
	p.Views = append(p.Views, p.Views[0])
	expect(512)
	p.Views = p.Views[:1]
	r.cfg.NoInstanceCulling = true
	expect(512)
}

func TestVariantGroupingMatchesStableSort(t *testing.T) {
	var d drawGroups
	var meshes [4]mesh
	rng := rand.New(rand.NewPCG(12, 93))
	for _, n := range []int{1, 8, 80, 2048, 2, 500, 10} {
		d.reset()
		keys := make([]groupKey, 4096)
		order := make([]int32, len(keys))
		for i := range order {
			m := rng.IntN(len(meshes))
			keys[i] = groupKey{mesh: gfx.MeshID(m + 1), material: gfx.MaterialID(rng.IntN(n))}
			order[i] = int32(i)
			d.add(&meshes[m], keys[i])
		}
		want := slices.Clone(order)
		slices.SortStableFunc(want, func(a, b int32) int { return compareGroupKeys(keys[a], keys[b]) })
		d.sort(order)
		if !slices.Equal(order, want) {
			t.Fatal("unstable grouping", n)
		}
	}
}

func TestMirroredTransformMatchesMatrix(t *testing.T) {
	rng := rand.New(rand.NewPCG(29, 17))
	for range 10000 {
		var m mgl32.Mat4
		for j := range m {
			m[j] = rng.Float32()*8 - 4
		}
		if mirroredTransform(&m) != (m.Mat3().Det() < 0) {
			t.Fatal(m)
		}
	}
}

// Compare against an uncropped draw using actual pixels. Change one
// middle record between frames to exercise the nonzero upload offset.
func TestPropVisibilityImage(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	r, err := New(dev, Config{ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 512)
	p.Sun.Ambient = 1
	p.Environment.NoBloom = true
	p.Environment.NoAO = true
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(100, 0, -3)
	}
	for n, x := range []float32{-3.6, -1.75, -.5, .8, 3.1} {
		p.Instances[n*100+7].Transform = mgl32.Translate3D(x, -.5, -3)
	}
	draw := func(disable bool) []byte {
		t.Helper()
		r.cfg.NoInstanceCulling = disable
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		img := make([]byte, 64*32*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	before := draw(false)
	if len(r.order) != 5 {
		t.Fatalf("kept %d instances", len(r.order))
	}
	p.Instances[207].Transform[13] += .6
	after := draw(false)
	if bytes.Equal(before, after) {
		t.Fatal("partial update did not move triangle")
	}
	if !bytes.Equal(after, draw(true)) {
		t.Fatal("early culling changed the rendered image")
	}
	p.Instances[207].Transform[13] -= .6
	if !bytes.Equal(before, draw(true)) {
		t.Fatal("uncropped reference differs from first frame")
	}
	set, err := r.NewStaticBatch(p.Instances)
	if err != nil {
		t.Fatal(err)
	}
	cell, err := r.NewStaticCell(p.Instances)
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.NoInstanceCulling = false
	p.Instances = p.Instances[:0]
	if err := r.AppendStatic(p, set); err != nil {
		t.Fatal(err)
	}
	if len(p.Instances) >= 512 || !bytes.Equal(before, draw(false)) {
		t.Fatal("spatial index changed the image or retained all props")
	}
	p.Instances = p.Instances[:0]
	// A simultaneous origin shift and camera move must cancel out.
	p.Views[0].View = mgl32.Translate3D(-32, 0, -16)
	stats, err := r.AppendCells(p, []CellPlacement{{Cell: cell, Offset: mgl32.Vec3{32, 0, 16}}})
	if err != nil || stats.Full != 1 || stats.Candidates >= 512 || !bytes.Equal(before, draw(false)) {
		t.Fatal("translated cell changed the image or retained all props", stats, err)
	}
}

func propPacket(id gfx.MeshID, every int) *gfx.FramePacket {
	p := packet([]gfx.MeshID{id}, 100000)
	for i := range p.Instances {
		x := float32(i%100) - 50
		if i%every != 0 {
			x += 10000
		}
		p.Instances[i].Transform = mgl32.Translate3D(x, float32(i/100%40)-20, -100-float32(i/4000))
	}
	return p
}

func BenchmarkStaticPropFrame(b *testing.B) {
	for _, every := range []int{1, 100} {
		b.Run(fmt.Sprintf("visible_1_in_%d", every), func(b *testing.B) {
			r, dev := newRenderer(b, null.Config{}, Config{})
			defer closeAll(b, r, dev)
			id, err := r.CreateMesh(cube())
			if err != nil {
				b.Fatal(err)
			}
			if err := r.PrewarmBuiltins(); err != nil {
				b.Fatal(err)
			}
			p := propPacket(id, every)
			set, err := r.NewStaticBatch(p.Instances)
			if err != nil {
				b.Fatal(err)
			}
			p.Instances = nil
			frame := func() {
				p.Instances = p.Instances[:0]
				if err := r.AppendStatic(p, set); err != nil {
					b.Fatal(err)
				}
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			frame()
			b.ReportAllocs()
			for b.Loop() {
				frame()
			}
			if len(r.order) != 100000/every {
				b.Fatal("lost instances", len(r.order))
			}
			b.ReportMetric(float64(len(p.Instances)), "candidates/frame")
		})
	}
}

func BenchmarkBuildStaticProps(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, dev)
	id, err := r.CreateMesh(cube())
	if err != nil {
		b.Fatal(err)
	}
	p := propPacket(id, 100)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := r.NewStaticBatch(p.Instances); err != nil {
			b.Fatal(err)
		}
	}
}
