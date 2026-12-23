package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Exercise the GPU interpolation separately from tracing noise. The receiver
// faces +Z. A thin blocker between the lit row and the receiver is closer
// than the old normal bias. Moving that blocker must expose the same light.
func TestVulkanGIReceiverVisibility(t *testing.T) { checkGIReceiverVisibility(t, gfx.BackendVulkan) }
func TestDX12GIReceiverVisibility(t *testing.T)   { checkGIReceiverVisibility(t, gfx.BackendDX12) }
func TestMetalGIReceiverVisibility(t *testing.T)  { checkGIReceiverVisibility(t, gfx.BackendMetal) }

func checkGIReceiverVisibility(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	white := mgl32.Vec4{1, 1, 1, 1}
	mesh := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(mesh, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	p := s.p
	p.Environment.Intensity = .001
	p.Instances = []gfx.Instance{{Mesh: s.mesh(mesh), Transform: mgl32.Translate3D(0, 0, -3), Color: white}}
	v := &gfx.IrradianceVolume{Min: mgl32.Vec3{-1, -1, -4}, Max: mgl32.Vec3{1, 1, -2}, Res: [3]int{2, 2, 2}, SH: make([][4][3]float32, 8)}
	p.Environment.Irradiance = v
	for i := 0; i < 8; i++ {
		if i >= 4 {
			v.SH[i][0][0] = 3
		} else {
			v.SH[i][0][1] = 3
		}
	}
	if err := s.r.prepareIrradiance(p); err != nil {
		t.Fatal(err)
	}
	g := &s.r.gi
	g.filtered = true
	const size = 8 * 48
	// Supply known reach records in the same layout as ComputeFiltered.
	id, err := s.r.dev.CreateBuffer(&gfx.BufferDesc{Label: "gi.visibility.test", Size: 2 * size, Usage: gfx.BufferCopyDst | gfx.BufferStorage, Tag: gfx.MemUniform})
	if err != nil {
		t.Fatal(err)
	}
	s.r.Defer(g.buf.Resource())
	g.buf, g.capacity, g.gen = id, 2*size, g.gen+1
	if err := s.r.remakeLitGroups(); err != nil {
		t.Fatal(err)
	}
	if err := s.r.dev.WriteBuffer(id, 0, g.data); err != nil {
		t.Fatal(err)
	}
	history := make([]byte, size)
	for k := range 8 {
		for j := range 7 {
			putF32(history[k*48+4*j:], 5)
		}
	}
	read := func() (int, int) {
		if err := s.r.dev.WriteBuffer(id, size, history); err != nil {
			t.Fatal(err)
		}
		p.Frame++
		pix := s.draw().NRGBAAt(32, 32)
		return int(pix.R), int(pix.G)
	}
	open, _ := read()
	for _, shape := range []string{"thin wall", "corner", "stair riser", "angled door"} {
		for k := 4; k < 8; k++ {
			h := history[k*48:]
			putF32(h[24:], .86)
			if shape == "corner" {
				putF32(h[16*(k%2):], .5)
			}
			if shape == "stair riser" {
				putF32(h[24:], .74+float32(k%2)*.12)
			}
			if shape == "angled door" {
				// A 45 degree plane with normal toward the receiver.
				putF32(h[24:], 5)
				x := uint32(0)
				if k%2 == 0 {
					x = 1023
				}
				distance := uint32(math.Round(1.22 / math.Sqrt(12) * 1023))
				putU32(h[32:], 0x00800000+(distance<<20|767<<10|x))
			}
		}
		red, green := read()
		t.Logf("%s open red %d blocked red %d retained green %d", shape, open, red, green)
		if open < 130 || red > 25 || green < 100 {
			t.Errorf("%s: bad occlusion or lost same-side illumination", shape)
		}
		for k := 4; k < 8; k++ {
			for j := range 7 {
				putF32(history[k*48+4*j:], 5)
			}
			putU32(history[k*48+32:], 0)
		}
	}
	if again, _ := read(); again != open {
		t.Errorf("reopened %d, want %d", again, open)
	}

	// One unoccluded green corner has about 1.25% of the trilinear
	// support here. It should stay bright despite the other seven
	// probes being hidden. A fixed floor of 10% cuts most of its light.
	for k := 1; k < 8; k++ {
		if k < 4 {
			putF32(history[k*48+8:], .5)
		} else {
			putF32(history[k*48+24:], .86)
		}
	}
	red, corner := read()
	// Hide the last green corner and move the red probes just within
	// the smooth visibility fade. Normalizing all weak contributions to
	// full brightness would reintroduce a leak through the partition.
	putF32(history[8:], .5)
	for k := 4; k < 8; k++ {
		putF32(history[k*48+24:], .944)
	}
	faint, green := read()
	t.Logf("one visible corner green %d, partially occluded red %d, open red %d", corner, faint, open)
	if red > 25 || corner < open-15 || faint <= 0 || faint > 3*open/5 || green > 25 {
		t.Errorf("sparse support and low visibility conflated: visible (%d,%d), fading (%d,%d)", red, corner, faint, green)
	}
	for k := range 4 {
		putF32(history[k*48+8:], 5)
		putF32(history[(k+4)*48+24:], 5)
	}

	// Close to the bright row, the biased sample passes the wall and
	// the probe itself. The actual receiver remains behind the wall.
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -2.25)
	nearOpen, _ := read()
	for k := 4; k < 8; k++ {
		putF32(history[k*48+24:], .09)
	}
	if red, _ := read(); nearOpen < 130 || red > 25 {
		t.Fatalf("normal bias crossed probe: open red %d, blocked red %d", nearOpen, red)
	}
}
