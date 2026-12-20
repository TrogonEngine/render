package dynamicgi

import (
	"encoding/binary"
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestBuildPassLimits(t *testing.T) {
	for _, n := range []uint32{1, 4, 5, 127, 128, 129, 256, 441, 512} {
		passes, err := planTree(n, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range passes {
			if p.x < 1 || p.x > 2 || p.y < 1 || p.y > 2 {
				t.Fatal(n, p)
			}
		}
		if passes[0].x*passes[0].y*128 < n || passes[len(passes)-1].width != 1 {
			t.Fatal(n, passes)
		}
	}
	if _, err := planTree(513, 2); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
}

type buildRecorder struct {
	probeDevice
	passes int
}

func (*buildRecorder) Caps() (c gfx.Caps) { c.Limits = gfx.BaselineLimits(); return c }
func (d *buildRecorder) Submit(cmd *gfx.CommandList) (gfx.SubmissionIndex, error) {
	d.passes = 0
	for _, op := range cmd.Cmds {
		if op.Op == gfx.OpBeginCompute {
			d.passes++
		}
	}
	return d.probeDevice.Submit(cmd)
}

func TestBuildRetryAndRefit(t *testing.T) {
	p, src, middle := cubeGrid(false)
	s := sceneForTest(t, 1)
	d := &buildRecorder{}
	b := &treeBuilder{}
	c := &compute{dev: d, builder: b}
	s.gpu = c
	plans, _ := planTree(12*1024, 65535)
	levels := 0
	for _, pass := range plans {
		if pass.stage == buildLevel {
			levels++
		}
	}
	run := func(want int) {
		t.Helper()
		d.writes = nil
		_, _, err := s.Compute(d, 100, &p, src, 3, true)
		if (err != nil) != d.failSubmit || d.passes != want+1 {
			t.Fatalf("wanted %d tree passes, got %d: %v", want, d.passes-1, err)
		}
		for _, w := range d.writes {
			if w.id == c.input[1] {
				t.Fatal("unexpected host node upload", w)
			}
		}
	}
	d.failSubmit = true
	run(len(plans))
	d.failSubmit = false
	run(len(plans))
	run(0)
	p.Instances[middle].Transform[13] = .5
	d.failSubmit = true
	run(1)
	d.failSubmit = false
	run(1)
	cube := probeWrite{c.input[2], uint64(middle * 12 * triangleStride), 12 * triangleStride}
	indices := probeWrite{b.keys, uint64(b.count) * 16, 8}
	if len(d.writes) != 3 || d.writes[1] != cube || d.writes[2] != indices {
		t.Fatalf("expected settings, one moving cube and its index range: %v", d.writes)
	}
	p.Instances[middle].Color[0] = .4
	run(0)
	p.Sun.Color = vec{1, 1, 1}
	p.Sun.Direction = vec{0, -1, 0}
	run(0)
	if b.refits != 1 {
		t.Fatal("refit count", b.refits)
	}
	for i := range 8 {
		p.Instances[i].Transform[13] = .25
	}
	run(levels)
	b.refits = maxRefits
	p.Instances[middle].Transform[13] = 1
	run(len(plans))
	if b.refits != 0 {
		t.Fatal("ordering was not refreshed")
	}
	run(0)
}

// Allow tests to inspect the device tree without requiring production
// buffers to support copy-out or introducing a readback in Scene.Compute.
type readableTreeDevice struct{ gfx.Device }

func (d *readableTreeDevice) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	copy := *desc
	copy.Usage |= gfx.BufferCopySrc
	return d.Device.CreateBuffer(&copy)
}

func TestVulkanTreeRecords(t *testing.T) {
	s := sceneForTest(t, 1)
	dev, out := probeTreeTarget(t, s)
	d := &readableTreeDevice{dev}
	p, src := sheetScene()
	sheet := p.Instances[0]
	// Coincident sheets make equal Morton codes span multiple sorted runs.
	// Empty and one-triangle inputs require identical buffer allocations.
	for _, count := range []int{0, 1, 0, 1, 4, 5, 127, 128, 129, 257, 533} {
		p.Instances = make([]gfx.Instance, count)
		for i := range p.Instances {
			item := sheet
			item.Transform[12] = float32(i % 7)
			p.Instances[i] = item
		}
		if _, _, err := s.Compute(d, out, &p, src, 3, true); err != nil {
			t.Fatal(count, err)
		}
		c := s.gpu
		if c.builder == nil || c.builder.count != count {
			t.Fatalf("missing build plan for %d triangles", count)
		}
		if count == 0 {
			continue
		}
		data := make([]byte, c.sizes[1])
		if err := dev.ReadBuffer(c.input[1], 0, data); err != nil {
			t.Fatal(count, err)
		}
		word := func(at int) uint32 { return binary.LittleEndian.Uint32(data[4*at:]) }
		seen := make([]bool, count)
		prevX, prevID := -1, -1
		var visit func(int) int
		visit = func(k int) int {
			if k >= len(data)/nodeStride {
				t.Fatalf("tree of %d triangles overran node buffer at %d", count, k)
			}
			base := k * 12
			escape, n := int(word(base+3)), int(word(base+7))
			if n > 4 || escape <= k || escape > len(data)/nodeStride {
				t.Fatalf("invalid node %d: escape %d, count %d", k, escape, n)
			}
			minX, maxX := float32(7), float32(-1)
			end := k + 1
			if n == 0 {
				right := visit(k + 1)
				end = visit(right)
				minX = math.Float32frombits(word(12 * (k + 1)))
				maxX = math.Float32frombits(word(12*right + 4))
			}
			for j := 0; j < n; j++ {
				id := int(word(base + 8 + j))
				if id >= count || seen[id] {
					t.Fatalf("invalid or repeated triangle %d of %d", id, count)
				}
				seen[id] = true
				x := id % 7
				if x < prevX || (x == prevX && id <= prevID) {
					t.Fatal("unstable sort", prevID, id)
				}
				prevX, prevID = x, id
				minX, maxX = min(minX, float32(x)), max(maxX, float32(x)+2)
			}
			if end != escape || math.Float32frombits(word(base)) != minX || math.Float32frombits(word(base+4)) != maxX {
				t.Fatalf("incorrect bounds or escape at node %d of %d triangles", k, count)
			}
			return end
		}
		if visit(0) != len(data)/nodeStride {
			t.Fatal("unreachable nodes")
		}
		for id, ok := range seen {
			if !ok {
				t.Fatal("lost triangle", id)
			}
		}
	}
}

// Changing Z leaves the original Morton ordering in place. Verify every
// ancestor, including paths shared by duplicate and nonadjacent leaf IDs.
func TestVulkanSparseBranchBounds(t *testing.T) {
	s := sceneForTest(t, 1)
	dev, out := probeTreeTarget(t, s)
	d := &readableTreeDevice{dev}
	p, src := sheetScene()
	p.Instances = make([]gfx.Instance, 533)
	for i := range p.Instances {
		p.Instances[i] = probeSheet(1, 0)
		p.Instances[i].Transform[12] = float32(i % 7)
	}
	if _, _, err := s.Compute(d, out, &p, src, 3, true); err != nil {
		t.Fatal(err)
	}
	c := s.gpu
	data := make([]byte, c.sizes[1])
	for move, changes := range []int{1, 2, 7, 12, 31, 32, 33, 63, 64} {
		for j := range changes {
			// Alternate sequential ranges and scattered changes.
			id := j
			if move%2 == 0 {
				id = (j*53 + 532) % len(p.Instances)
			}
			p.Instances[id].Transform[14] = float32((move + 1) * (j + 1))
		}
		if _, _, err := s.Compute(d, out, &p, src, 3, true); err != nil {
			t.Fatal(changes, err)
		}
		if c.builder.refits != move+1 {
			t.Fatal("unexpected rebuild", changes)
		}
		if err := dev.ReadBuffer(c.input[1], 0, data); err != nil {
			t.Fatal(changes, err)
		}
		word := func(node, field int) uint32 {
			return binary.LittleEndian.Uint32(data[node*nodeStride+field*4:])
		}
		for i := len(data)/nodeStride - 1; i >= 0; i-- {
			n := int(word(i, 7))
			var lo, hi float32
			if n == 0 {
				left := i + 1
				right := int(word(left, 3))
				lo = min(math.Float32frombits(word(left, 2)), math.Float32frombits(word(right, 2)))
				hi = max(math.Float32frombits(word(left, 6)), math.Float32frombits(word(right, 6)))
			} else {
				lo = math.MaxFloat32
				for j := range n {
					z := p.Instances[word(i, 8+j)].Transform[14]
					lo, hi = min(lo, z), max(hi, z)
				}
			}
			if math.Float32frombits(word(i, 2)) != lo || math.Float32frombits(word(i, 6)) != hi {
				t.Fatalf("%d changes: stale Z bounds for node %d, want [%g,%g]", changes, i, lo, hi)
			}
		}
	}
}

// Isolate branch refits and their queue fence from scene preparation,
// periodic rebuilds and probe tracing measured by BenchmarkVulkanProbeTree.
func BenchmarkVulkanSparseRefit(b *testing.B) {
	for _, n := range []int{1, 12, maxSparseTris} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			p, src := sheetScene()
			p.Instances = make([]gfx.Instance, 12288)
			for i := range p.Instances {
				p.Instances[i] = probeSheet(1, 0)
				// Separate consecutive triangle IDs in Morton order.
				p.Instances[i].Transform[12] = float32((i * 193) % len(p.Instances))
			}
			s, err := NewScene(gfx.IrradianceVolume{Res: [3]int{1, 1, 1}}, 8, 1)
			if err != nil {
				b.Fatal(err)
			}
			dev, out := probeTreeTarget(b, s)
			_, idx, err := s.Compute(dev, out, &p, src, 1, false)
			if err != nil || idx == 0 || s.gpu.builder == nil {
				b.Fatal("device build failed", idx, err)
			}
			if err := dev.Wait(idx); err != nil {
				b.Fatal(err)
			}
			c := s.gpu
			c.builder.moved = true
			for i := range n {
				c.tris = append(c.tris, i)
			}
			b.ReportAllocs()
			for b.Loop() {
				var cmd gfx.CommandList
				if _, err := c.builder.encode(&cmd, c); err != nil {
					b.Fatal(err)
				}
				idx, err := dev.Submit(&cmd)
				if err != nil || idx == 0 {
					b.Fatal(idx, err)
				}
				if err := dev.Wait(idx); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

type interruptedBuild struct {
	buildRecorder
	failGroup, failWait bool
}

func (d *interruptedBuild) CreateBindGroup(desc *gfx.BindGroupDesc) (gfx.BindGroupID, error) {
	if d.failGroup && desc.Label == "dynamicgi.build" {
		return 0, errors.New("interrupted build setup")
	}
	return d.probeDevice.CreateBindGroup(desc)
}
func (d *interruptedBuild) Wait(idx gfx.SubmissionIndex) error {
	if d.failWait {
		return errors.New("interrupted wait")
	}
	return d.probeDevice.Wait(idx)
}

func TestBuildSetupRecovery(t *testing.T) {
	d := &interruptedBuild{failGroup: true}
	s := sceneForTest(t, 1)
	b := &treeBuilder{}
	s.gpu = &compute{dev: d, builder: b}
	p, src := sheetScene()
	if _, _, err := s.Compute(d, 100, &p, src, 3, false); err == nil || b.keys != 0 || b.steps != 0 || len(b.passes) != 0 {
		t.Fatal("partial setup retained", err)
	}
	d.failGroup = false
	p.Instances = nil
	if _, _, err := s.Compute(d, 100, &p, src, 3, false); err != nil || d.passes != 1 {
		t.Fatal("empty after interruption", err, d.passes)
	}
	p.Instances = []gfx.Instance{probeSheet(1, 0)}
	if _, _, err := s.Compute(d, 100, &p, src, 3, false); err != nil || d.passes != 5 {
		t.Fatal("single triangle", err, d.passes)
	}
	d.failWait = true
	if err := s.Close(); err == nil || s.gpu == nil || b.keys == 0 {
		t.Fatal("expected retriable wait", err)
	}
	d.failWait = false
	if err := s.Close(); err != nil || s.gpu != nil || b.keys != 0 {
		t.Fatal("retry close", err)
	}
}

// Limit just the exposed caps. This exercises CPU-built nodes and GPU
// traversal on the same physical device as the GPU construction tests.
type limitedTreeDevice struct{ gfx.Device }

func (d *limitedTreeDevice) Caps() gfx.Caps {
	c := d.Device.Caps()
	c.Limits.MaxComputeInvocationsPerWorkgroup = 64
	return c
}

func TestVulkanHostTreeFallback(t *testing.T) {
	cpu, gpu := sceneForTest(t, 2), sceneForTest(t, 2)
	dev, out := probeTreeTarget(t, gpu)
	d := &limitedTreeDevice{dev}
	p, src := room()
	for _, x := range []float32{0, .4, 3} {
		p.Instances[0].Transform[12] = x
		if _, err := cpu.Update(&p, src, 3); err != nil {
			t.Fatal(err)
		}
		if _, _, err := gpu.Compute(d, out, &p, src, 3, false); err != nil {
			t.Fatal(err)
		}
		if gpu.gpu.builder != nil || len(gpu.world.nodes) == 0 {
			t.Fatal("expected host tree")
		}
		checkProbeTreeSH(t, "host tree", dev, out, cpu.Volume().SH)
	}
}
