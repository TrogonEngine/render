package dynamicgi

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func windSheet() (gfx.FramePacket, Sources) {
	p, src := sheetScene()
	src.Deform = true
	src.Materials[1].Wind = gfx.WindBend{Sway: .1, Bend: .35, Flutter: .2}
	p.Instances[0].Transform = mgl32.Translate3D(-.5, -.75, -1)
	p.Environment.Wind = gfx.Wind{Velocity: mgl32.Vec2{4, 1}, Offset: mgl32.Vec2{58, 100}, Gust: .75, Seconds: .5}
	p.Environment.Wind.Tunnels[0] = gfx.WindTunnel{Start: mgl32.Vec2{-.75, -1}, End: mgl32.Vec2{-.75, 1}, Radius: 1, Speed: 7}
	return p, src
}

func TestWindDeformationResidency(t *testing.T) {
	p, src := windSheet()
	d := &buildRecorder{}
	c := &compute{dev: d, builder: &treeBuilder{}, skin: skinPass{pipe: 1}}
	s := sceneForTest(t, 1)
	s.gpu = c
	run := func() gfx.SubmissionIndex {
		t.Helper()
		d.writes = nil
		_, idx, err := s.Compute(d, 100, &p, src, 3, false)
		if (err != nil) != d.failSubmit {
			t.Fatal(err)
		}
		return idx
	}
	run()
	if run() != 0 {
		t.Fatal("fixed wind woke probes")
	}
	p.Environment.Wind.Seconds++
	d.failSubmit = true
	run()
	d.failSubmit = false
	if run() == 0 || len(d.writes) != 2 || d.writes[1] != (probeWrite{c.skin.wind, 0, 160}) {
		t.Fatal("wind tick should change only the uniform and probe settings", d.writes)
	}
	p.Environment.Wind = gfx.Wind{}
	if run() == 0 || run() != 0 {
		t.Fatal("calm transition failed")
	}
	p.Environment.Wind.Seconds = 19
	if run() != 0 {
		t.Fatal("inactive wind woke probes")
	}
}

func TestVulkanWindDeformation(t *testing.T) { checkWindDeformation(t, gfx.BackendVulkan) }
func TestDX12WindDeformation(t *testing.T)   { checkWindDeformation(t, gfx.BackendDX12) }
func TestMetalWindDeformation(t *testing.T)  { checkWindDeformation(t, gfx.BackendMetal) }

func checkWindDeformation(t *testing.T, backend gfx.Backend) {
	cpu, gpu := sceneForTest(t, 1), sceneForTest(t, 1)
	dev, out := probeTreeTargetOn(t, gpu, backend)
	d := &readableTreeDevice{dev}
	p, src := windSheet()
	data := make([]byte, triangleStride)
	var prev triangle
	for frame := range 6 {
		switch frame {
		case 1:
			p.Environment.Wind.Seconds = 3
		case 2:
			p.Environment.Wind.Velocity = mgl32.Vec2{}
		case 3:
			p.Environment.Wind = gfx.Wind{}
		case 4:
			p.Environment.Wind.Velocity = mgl32.Vec2{8, 0}
		case 5:
			// The raster pass takes height after morphing (0.5), before
			// the joint raises the first vertex to 1.5.
			mesh := src.Meshes[2]
			mesh.Skin = make([]gfx.Influence, 3)
			for i := range mesh.Skin {
				mesh.Skin[i].Weights[0] = 1
			}
			mesh.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0}, Position: [][3]float32{{0, 1, 0}}}}
			p.Instances[0].Morphs = p.AddMorphs([]float32{.5})
			p.Instances[0].Palette, _ = p.AddPalette(1)
			p.Joints[0] = mgl32.Translate3D(0, 1, 0)
			src.Materials[1].Wind = gfx.WindBend{Bend: 1}
		}
		if _, err := cpu.Update(&p, src, 3); err != nil {
			t.Fatal(err)
		}
		tri := cpu.world.tris[0]
		if tri == prev {
			t.Fatal("missing CPU wind change", frame)
		}
		prev = tri
		if frame == 3 && (tri.a != (vec{-.5, -.75, -1}) || tri.e2 != (vec{0, 2, 0})) {
			t.Fatal("wind did not return to rest", tri)
		}
		if frame == 5 && math.Abs(float64(tri.a[0]-(-.5+.8*.43*.5*.5))) > 1e-5 {
			t.Fatal("wrong wind height", tri.a)
		}
		if _, idx, err := gpu.Compute(d, out, &p, src, 3, false); err != nil || idx == 0 {
			t.Fatal(frame, idx, err)
		}
		if err := dev.ReadBuffer(gpu.gpu.input[2], 0, data); err != nil {
			t.Fatal(err)
		}
		for i, v := range []vec{tri.a, tri.e1, tri.e2} {
			for axis, want := range v {
				got := math.Float32frombits(binary.LittleEndian.Uint32(data[i*16+axis*4:]))
				if !finite(got) || math.Abs(float64(got-want)) > 1e-5 {
					t.Fatalf("frame %d field %d[%d] got %g want %g", frame, i, axis, got, want)
				}
			}
		}
	}
}
