package dynamicgi

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

func TestVulkanFilteredProbeHistory(t *testing.T) { checkFilteredProbeHistory(t, gfx.BackendVulkan) }
func TestDX12FilteredProbeHistory(t *testing.T)   { checkFilteredProbeHistory(t, gfx.BackendDX12) }
func TestMetalFilteredProbeHistory(t *testing.T)  { checkFilteredProbeHistory(t, gfx.BackendMetal) }

func openProbeDevice(t *testing.T, backend gfx.Backend) *wgpu.Device {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for probe readback", backend)
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	caps := dev.Caps()
	t.Log(caps.String())
	return dev
}

// A uniformly emitting box has constant radiance. Its directional SH
// coefficients should tend to zero as rotated ray sets are averaged.
func checkFilteredProbeHistory(t *testing.T, backend gfx.Backend) {
	dev := openProbeDevice(t, backend)
	const count = 3
	v := gfx.IrradianceVolume{Min: vec{-.25, 0, 0}, Max: vec{.25, 0, 0}, Res: [3]int{count, 1, 1}}
	// A small ray set leaves a measurable directional error in one sweep.
	s, err := NewScene(v, 13, 1)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 96*count)
	out, err := dev.CreateBuffer(&gfx.BufferDesc{Size: uint64(len(data)), Usage: gfx.BufferStorage | gfx.BufferCopySrc | gfx.BufferCopyDst})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		if err := dev.Release(out.Resource()); err != nil {
			t.Error(err)
		}
	}()
	if err := dev.WriteBuffer(out, 0, data); err != nil {
		t.Fatal(err)
	}

	p, src := room()
	word := func(record, i int) float32 {
		t.Helper()
		x := math.Float32frombits(binary.LittleEndian.Uint32(data[48*record+4*i:]))
		if !finite(x) {
			t.Fatalf("non-finite probe record %d word %d", record, i)
		}
		return x
	}
	run := func(center, emission vec) {
		t.Helper()
		p.Instances[0].Transform = mgl32.Translate3D(center[0], center[1], center[2])
		src.Materials[2].Params.Emissive = emission
		var initial [count]float32
		for sweep := 1; sweep <= DefaultSweeps; sweep++ {
			left, fence, err := s.ComputeFiltered(dev, out, &p, src, count, false)
			if err != nil || left != (DefaultSweeps-sweep)*count || fence == 0 {
				t.Fatalf("sweep %d pending=%d fence=%d error=%v", sweep, left, fence, err)
			}
			if err := dev.ReadBuffer(out, 0, data); err != nil {
				t.Fatal(err)
			}
			for k := range count {
				// History follows all SH records, with +XYZ and -XYZ
				// distances packed alongside the sample count and phase.
				offset := center.Sub(vec{float32(k-1) * .25, 0, 0})
				for axis, d := range offset {
					pos, neg := word(k+count, axis), word(k+count, 4+axis)
					if mgl32.Abs(pos-(1+d)) > .0001 || mgl32.Abs(neg-(1-d)) > .0001 {
						t.Fatalf("probe %d axis %d reach +%g -%g, want +%g -%g", k, axis, pos, neg, 1+d, 1-d)
					}
				}
				if n, phase := word(k+count, 3), word(k+count, 7); n != float32(sweep) || phase != float32(sweep%DefaultSweeps) {
					t.Fatalf("probe %d sweep %d has %g samples, phase %g", k, sweep, n, phase)
				}
				var residual float32
				for channel, light := range emission {
					if dc := word(k, 4*channel); mgl32.Abs(dc-light*float32(math.Sqrt(4*math.Pi))) > .001 {
						t.Fatalf("probe %d sweep %d channel %d DC=%g for emission %g", k, sweep, channel, dc, light)
					}
					for j := 1; j < 4; j++ {
						x := word(k, 4*channel+j)
						residual += x * x
					}
				}
				if sweep == 1 {
					initial[k] = residual
				}
				// A complete pair cancels the directional bias of a sparse
				// lattice. Check both pair boundaries and allow GPU roundoff.
				if sweep%2 == 0 && (initial[k] < 1e-6 || residual > 1e-8) {
					t.Fatalf("probe %d directional error squared %g -> %g after %d sweeps", k, initial[k], residual, sweep)
				}
			}
		}
		if left, fence, err := s.ComputeFiltered(dev, out, &p, src, count, false); err != nil || left != 0 || fence != 0 {
			t.Fatalf("static room still dispatching: pending=%d fence=%d error=%v", left, fence, err)
		}
	}
	run(vec{}, vec{1, 0, 0})
	// Equal total brightness keeps the lighting threshold from masking
	// a missed blocker change. No explicit reset or history clear here.
	run(vec{.11, .23, -.36}, vec{0, 0, 1})

	// One changed light at the far end of the grid should refresh
	// that end first. Read the GPU data, including the retained history.
	before := bytes.Clone(data)
	p.Lights = []gfx.Light{{Position: v.Max, Range: 4, Color: vec{1, 1, 1}, Intensity: 3}}
	if left, fence, err := s.ComputeFiltered(dev, out, &p, src, 1, false); err != nil || left != DefaultSweeps*count-1 || fence == 0 {
		t.Fatalf("priority dispatch: pending=%d fence=%d error=%v", left, fence, err)
	}
	if err := dev.ReadBuffer(out, 0, data); err != nil {
		t.Fatal(err)
	}
	for k := range count {
		if k == count-1 {
			if word(k+count, 7) != 1 {
				t.Fatalf("probe nearest changed light was not scheduled first: phase %v", word(k+count, 7))
			}
			continue
		}
		for _, idx := range []int{k, k + count} {
			if !bytes.Equal(before[48*idx:48*(idx+1)], data[48*idx:48*(idx+1)]) {
				t.Fatalf("untouched probe %d changed", k)
			}
		}
	}
	for i := 1; i <= DefaultSweeps*count; i++ {
		left, fence, err := s.ComputeFiltered(dev, out, &p, src, 1, false)
		if err != nil || left != max(0, DefaultSweeps*count-i-1) || (fence == 0) != (i == DefaultSweeps*count) {
			t.Fatalf("priority sweep %d pending=%d fence=%d error=%v", i, left, fence, err)
		}
	}
	p.Lights = nil
	// The centre probe sits inside a short box rotated halfway between
	// the horizontal axes and edge diagonals. Each side sees just one
	// axis ray. Cube diagonals only hit the lid or floor, so confirmation
	// depends on the horizontal edge rays.
	const halfWidth = .16
	for _, angle := range []float32{math.Pi / 8, 0} {
		p.Instances[0].Transform = mgl32.HomogRotate3DY(angle).Mul4(mgl32.Scale3D(halfWidth, .02, halfWidth))
		if _, fence, err := s.ComputeFiltered(dev, out, &p, src, count, false); err != nil || fence == 0 {
			t.Fatalf("short walls: fence=%d error=%v", fence, err)
		}
		if err := dev.ReadBuffer(out, 0, data); err != nil {
			t.Fatal(err)
		}
		var normals [4]uint32
		if angle == 0 {
			// The centre of each face is a shared triangle edge. A gap
			// here lets an axis-aligned visibility ray escape the box.
			for axis, want := range (vec{halfWidth, .02, halfWidth}) {
				for _, offset := range [...]int{0, 4} {
					if got := word(count+1, axis+offset); abs(got-want) > .0001 {
						t.Fatalf("axis ray missed a shared edge on side %d: got %g, want %g", axis+offset, got, want)
					}
				}
			}
		}
		for i := range normals {
			packed := word(count+1, 8+i)
			if angle == 0 {
				if packed != 0 {
					t.Fatalf("stale plane %d (%08x) after removing rotation, reach +[%g %g %g] -[%g %g %g]", i, math.Float32bits(packed),
						word(count+1, 0), word(count+1, 1), word(count+1, 2), word(count+1, 4), word(count+1, 5), word(count+1, 6))
				}
				continue
			}
			if packed <= 0 {
				t.Fatalf("missing plane %d", i)
			}
			bits := math.Float32bits(packed) - 0x00800000
			distance := float32(bits>>20) * (.25 / 1023)
			if mgl32.Abs(distance-halfWidth) > .00013 {
				t.Fatalf("plane %d distance %g", i, distance)
			}
			normals[i] = bits & 0xfffff
			for j := range i {
				if normals[i] == normals[j] {
					t.Fatalf("planes %d and %d have identical normals", i, j)
				}
			}
		}
	}

	// Queue a full sweep without intermediate reads. A synchronous read
	// must return both the lighting and the visibility of the last room.
	// Changing both catches a stale second half of the staging buffer.
	for pass := range 4 {
		z := float32(pass+1) / 8
		p.Instances[0].Transform = mgl32.Translate3D(0, 0, z)
		emission := vec{}
		emission[pass%2] = 1
		src.Materials[2].Params.Emissive = emission
		for i := range DefaultSweeps * count {
			left, fence, err := s.ComputeFiltered(dev, out, &p, src, 1, false)
			if err != nil || fence == 0 || left != DefaultSweeps*count-i-1 {
				t.Fatalf("room %d step %d pending=%d fence=%d error=%v", pass, i, left, fence, err)
			}
		}
		if err := dev.ReadBuffer(out, 0, data); err != nil {
			t.Fatal(err)
		}
		for k := range count {
			dc, reach := word(k, 4*(pass%2)), word(k+count, 2)
			if mgl32.Abs(dc-float32(math.Sqrt(4*math.Pi))) > .001 || mgl32.Abs(reach-(1+z)) > .0001 {
				t.Fatalf("room %d probe %d read DC=%g and +Z reach=%g, want reach=%g", pass, k, dc, reach, 1+z)
			}
		}
	}
}
