package dynamicgi

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// Use a different red value on each face and two independent gradients.
// Lower mips and diffuse irradiance stay black to catch a wrong level.
func probeSkyCube(brightness float32) *ibl.Map {
	const size = 8
	m := &ibl.Map{Size: size, Specular: make([][6][]byte, ibl.Mips(size)), BRDF: make([]byte, ibl.BRDFSize*ibl.BRDFSize*8)}
	for face := range 6 {
		m.Irradiance[face] = make([]byte, ibl.IrradianceSize*ibl.IrradianceSize*8)
		for i := range m.Specular {
			n := size >> i
			m.Specular[i][face] = make([]byte, n*n*8)
		}
		for y := range size {
			for x := range size {
				b := m.Specular[0][face][8*(y*size+x):]
				ibl.PutF16(b, float32(face+1)*brightness)
				ibl.PutF16(b[2:], float32(x)/size)
				ibl.PutF16(b[4:], float32(y)/size)
				ibl.PutF16(b[6:], 1)
			}
		}
	}
	return m
}

func TestProbeSkyTransport(t *testing.T) {
	p, src := sheetScene()
	p.Sun = gfx.DirectionalLight{Color: vec{1, 2, 4}, Ambient: .25}
	p.Environment.Intensity = 2
	mat := src.Materials[1]
	mat.Params.BaseColor = mgl32.Vec4{.5, .25, .125, 1}
	check := func(hits int, want vec) {
		t.Helper()
		s := sceneForTest(t, hits)
		if err := s.prepare(&p, src, 3); err != nil {
			t.Fatal(err)
		}
		checkSheet(t, s, .25, .25, .5, want)
	}
	check(2, vec{}) // Manual updates can already include a baked sky.
	src.Sky = true
	check(1, vec{})
	check(2, vec{.25, .25, .25}) // The second ray escapes after one diffuse reflection.
	mat.Alpha = gfx.AlphaBlend
	mat.Params.BaseColor[3] = .25
	check(1, vec{.375, .75, 1.5}) // Uncovered sky is visible through a partial hit.
	p.Environment.Sky = gfx.Sky{Horizon: vec{1, 0, 0}, Zenith: vec{0, 1, 0}, Ground: vec{0, 0, 1}}
	check(1, vec{1.5, 0, 0})
	p.Environment.IBL = probeSkyCube(1)
	check(1, vec{9, .65625, .65625}) // -Z at the centre of a face.
}

func TestProbeSkyInvalidation(t *testing.T) {
	s := sceneForTest(t, 2)
	src := Sources{Sky: true}
	var p gfx.FramePacket
	p.Environment.Sky = gfx.Sky{Zenith: vec{1, 2, 3}}
	if left, err := s.Update(&p, src, 3); err != nil || left != 0 || s.Volume().SH[0][0][0] <= 0 {
		t.Fatal(left, err, s.Volume().SH[0])
	}
	v := s.Volume()
	p.Environment.Intensity = -1
	if _, err := s.Update(&p, src, 1); err == nil || s.Volume() != v {
		t.Fatal("invalid sky replaced the live volume")
	}
	p.Environment.Intensity = 1
	p.Environment.IBL = &ibl.Map{Size: 8}
	if _, err := s.Update(&p, src, 1); err == nil || s.Volume() != v {
		t.Fatal("invalid IBL replaced the live volume")
	}
	p.Environment.IBL = probeSkyCube(1)
	if left, err := s.Update(&p, src, 1); err != nil || left != 2 {
		t.Fatal(left, err)
	}
	if left, err := s.Update(&p, src, 1); err != nil || left != 1 {
		t.Fatal(left, err)
	}
	p.Environment.IBL = probeSkyCube(.5)
	if left, err := s.Update(&p, src, 1); err != nil || left != 2 {
		t.Fatal("same-size IBL replacement", left, err)
	}
}

func TestVulkanProbeEnvironment(t *testing.T) { checkProbeEnvironment(t, gfx.BackendVulkan) }
func TestDX12ProbeEnvironment(t *testing.T)   { checkProbeEnvironment(t, gfx.BackendDX12) }
func TestMetalProbeEnvironment(t *testing.T)  { checkProbeEnvironment(t, gfx.BackendMetal) }

func checkProbeEnvironment(t *testing.T, backend gfx.Backend) {
	dev := openProbeDevice(t, backend)
	cpu, gpu := sceneForTest(t, 3), sceneForTest(t, 3)
	const count = 3
	data := make([]byte, 96*count)
	out, err := dev.CreateBuffer(&gfx.BufferDesc{Size: uint64(len(data)), Usage: gfx.BufferStorage | gfx.BufferCopySrc | gfx.BufferCopyDst})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Release(out.Resource())
	defer func() {
		if err := gpu.Close(); err != nil {
			t.Error(err)
		}
	}()
	p, src := sheetScene()
	src.Sky = true
	src.Materials[1].Textures.BaseColor = 1
	src.Textures[1] = sheetMap(1, 1, 128, 102, 64, 255)
	p.Instances[0].Transform = mgl32.Translate3D(-1, -1, -.4)
	p.Environment.Sky = gfx.Sky{Zenith: vec{1, .5, .25}, Horizon: vec{.5, 1, .2}, Ground: vec{.1, .1, .5}}
	p.Environment.Intensity = .8
	check := func(stage string) {
		t.Helper()
		if _, err := cpu.Update(&p, src, count); err != nil {
			t.Fatal(stage, err)
		}
		if left, fence, err := gpu.Compute(dev, out, &p, src, count, false); err != nil || left != 0 || fence == 0 {
			t.Fatalf("%s left=%d fence=%d err=%v", stage, left, fence, err)
		}
		checkProbeTreeSH(t, stage, dev, out, cpu.Volume().SH)
	}
	check("procedural sky and textured bounce")
	p.Environment.IBL = probeSkyCube(.5)
	check("HDR cube")
	p.Environment.IBL = probeSkyCube(.25)
	check("reloaded cube")
	p.Instances = nil
	p.Environment = gfx.Environment{}
	p.Sun = gfx.DirectionalLight{Color: vec{1, .5, .25}, Ambient: 1}
	check("ambient only")

	// Two probes per dispatch deliberately cross three-probe sweep boundaries.
	// A 20 percent change used to retain part of the previous settled image.
	src.Sweeps = 6
	word := func(record, index int) float32 {
		x := math.Float32frombits(binary.LittleEndian.Uint32(data[record*48+index*4:]))
		if !finite(x) {
			t.Fatalf("non-finite probe %d word %d", record, index)
		}
		return x
	}
	if err := dev.WriteBuffer(out, 0, data); err != nil {
		t.Fatal(err)
	}
	for _, gain := range []float32{1, .8} {
		p.Environment.Intensity = gain
		for visits := 2; visits <= count*src.Sweeps; visits += 2 {
			left, fence, err := gpu.ComputeFiltered(dev, out, &p, src, 2, false)
			if err != nil || left != count*src.Sweeps-visits || fence == 0 {
				t.Fatalf("gain %g visits %d left=%d fence=%d err=%v", gain, visits, left, fence, err)
			}
			if err := dev.ReadBuffer(out, 0, data); err != nil {
				t.Fatal(err)
			}
			for k := range count {
				n := (visits + count - k - 1) / count
				if n == 0 {
					continue
				}
				if samples, phase := word(count+k, 3), word(count+k, 7); samples != float32(n) || phase != float32(n%src.Sweeps) {
					t.Fatalf("probe %d after %d visits has %g samples phase %g", k, visits, samples, phase)
				}
				want := gain*float32(math.Sqrt(4*math.Pi)) + gpu.grid.base[k][0][0]
				if got := word(k, 0); abs(got-want) > .001 {
					t.Fatalf("probe %d after %d visits has stale DC %g, want %g", k, visits, got, want)
				}
			}
		}
		if left, fence, err := gpu.ComputeFiltered(dev, out, &p, src, 2, false); err != nil || left != 0 || fence != 0 {
			t.Fatal("converged probes dispatched", left, fence, err)
		}
	}

	// The centre probe's +Z ray misses this short vertical wall. Two
	// diagonal rays hit its front face, whose normal happens to be axial.
	p.Instances = []gfx.Instance{{Mesh: 1, Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(.09, 0, .1).Mul4(mgl32.Scale3D(.045, .05, .002))}}
	src.Sweeps = 1
	if left, fence, err := gpu.ComputeFiltered(dev, out, &p, src, count, false); err != nil || left != 0 || fence == 0 {
		t.Fatal(left, fence, err)
	}
	if err := dev.ReadBuffer(out, 0, data); err != nil {
		t.Fatal(err)
	}
	wall := word(count+1, 8)
	distance := float32((math.Float32bits(wall)-0x00800000)>>20) * (.25 / 1023)
	if wall == 0 || abs(distance-.098) > .00013 || word(count+1, 2) < 1e30 {
		t.Fatalf("off-axis wall distance %g, +Z reach %g", distance, word(count+1, 2))
	}
}

func TestFilteredSweepSchedule(t *testing.T) {
	p, src := room()
	s := sceneForTest(t, 2)
	dev := &probeDevice{}
	s.gpu = &compute{dev: dev}
	for _, sweeps := range []int{1, 0, 3, MaxSweeps} {
		src.Sweeps = sweeps
		if sweeps == 0 {
			sweeps = DefaultSweeps
		}
		const count = 3
		for visited := 0; visited < count*sweeps; {
			budget := min(2, count*sweeps-visited)
			left, fence, err := s.ComputeFiltered(dev, 100, &p, src, budget, false)
			if err != nil || fence == 0 || left != count*sweeps-visited-budget {
				t.Fatalf("sweeps %d after %d visits: pending=%d fence=%d err=%v", sweeps, visited, left, fence, err)
			}
			// Verify the phase sent to a dispatch that may straddle
			// the end of a sweep. The settings precede the light array.
			cfg := dev.buf[s.gpu.input[0]-1]
			if v, n := binary.LittleEndian.Uint32(cfg[136:]), binary.LittleEndian.Uint32(cfg[140:]); v != uint32(visited) || n != uint32(sweeps) {
				t.Fatalf("GPU progress (%d,%d), expected (%d,%d)", v, n, visited, sweeps)
			}
			visited += budget
		}
	}
	writes := len(dev.writes)
	for _, sweeps := range []int{-1, MaxSweeps + 1} {
		src.Sweeps = sweeps
		if left, fence, err := s.ComputeFiltered(dev, 100, &p, src, 2, false); err == nil || left != 0 || fence != 0 || len(dev.writes) != writes {
			t.Fatalf("invalid sweeps %d changed GPU state", sweeps)
		}
	}
}
