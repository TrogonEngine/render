package dynamicgi

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func skinRoom() (gfx.FramePacket, Sources) {
	p, src := room()
	m := src.Meshes[1]
	m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
	for i := range m.Skin {
		m.Skin[i].Joints[1] = 1
		m.Skin[i].Weights[0] = .25
		m.Skin[i].Weights[1] = .75
	}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0}, Position: [][3]float32{{.25, 0, 0}}}}
	p.Instances[0].Morphs = p.AddMorphs([]float32{.25})
	p.AddPalette(1)
	p.Instances[0].Palette, _ = p.AddPalette(2)
	p.Joints[1], p.Joints[2] = mgl32.Ident4(), mgl32.Ident4()
	src.Skin = &Skinning{Joints: 99}
	return p, src
}

func TestSkinResidencyAndRetry(t *testing.T) {
	p, src := skinRoom()
	s := sceneForTest(t, 1)
	if _, err := s.Update(&p, src, 3); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal("used placeholder joints for CPU tree", err)
	}
	d := &buildRecorder{}
	c := &compute{dev: d, builder: &treeBuilder{}, skin: skinPass{pipe: 1}}
	s.gpu = c
	calls := 0
	src.Skin.Encode = func(_ *gfx.CommandList, count uint32) {
		calls++
		if count != 12 {
			t.Fatal("wrong number of faces", count)
		}
	}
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
	if calls != 1 || len(s.joints) != 0 || len(s.skinRecords) != 12*skinStride {
		t.Fatal("missing GPU deformation")
	}
	p.Joints[1] = mgl32.Translate3D(10, 0, 0)
	if run() != 0 || calls != 1 || len(d.writes) != 0 {
		t.Fatal("uploaded placeholder pose")
	}
	src.Skin.Revision++
	d.failSubmit = true
	run()
	if c.skin.revision != 0 {
		t.Fatal("committed failed pose")
	}
	d.failSubmit = false
	run()
	if c.skin.revision != 1 || calls != 3 || c.builder.refits != 1 || len(d.writes) != 1 || d.writes[0].id != c.input[0] {
		t.Fatal("retry did not reuse resident geometry", calls, d.writes)
	}
	p.Sun = gfx.DirectionalLight{Direction: vec{0, -1, 0}, Color: vec{1, 1, 1}}
	run()
	if calls != 3 || d.passes != 1 {
		t.Fatal("reshaped geometry on light change")
	}
	p.Instances[0].Transform[12] = 1
	run()
	if calls != 4 || len(d.writes) != 2 || d.writes[1] != (probeWrite{c.skin.models, 0, 64}) {
		t.Fatal("actor motion rewrote resident geometry", calls, d.writes)
	}
	src.Skin = nil
	run()
	if c.skin.input != 0 || len(s.joints) == 0 || s.skinned {
		t.Fatal("did not switch to ordinary palette")
	}
}

func TestVulkanSkinProbeTree(t *testing.T) {
	cpu, gpu := sceneForTest(t, 1), sceneForTest(t, 1)
	dev, out := probeTreeTarget(t, gpu)
	d := &readableTreeDevice{dev}
	p, src := skinRoom()
	// A static mesh shares the output stream and has no model slot.
	static := *src.Meshes[1]
	static.Skin = nil
	src.Meshes[2] = &static
	first, second, rigid := p.Instances[0], p.Instances[0], p.Instances[0]
	second.Palette, _ = p.AddPalette(2)
	second.Transform[12] = 6
	rigid.Mesh, rigid.Palette, rigid.Transform[12] = 2, 0, 10
	p.Instances = []gfx.Instance{first, rigid, second}
	buf, err := dev.CreateBuffer(&gfx.BufferDesc{Label: "test.gi.joints", Size: 5 * 64, Usage: gfx.BufferCopyDst | gfx.BufferStorage})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Release(buf.Resource())
	src.Skin.Joints = buf
	for frame, x := range []float32{0, .125, 3, -4, .25} {
		p.Joints[2] = mgl32.Translate3D(x, .03125, 0)
		p.Joints[3], p.Joints[4] = mgl32.Ident4(), mgl32.Translate3D(0, -x, 0)
		if frame == 2 {
			p.Instances[0].Transform[12] = .25
		}
		if frame == 3 {
			p.Instances[0].Transform = mgl32.Scale3D(1.25, .875, 1)
			p.Morphs[0].Weight = .5
		}
		ref := src
		ref.Skin = nil
		if _, err := cpu.Update(&p, ref, 3); err != nil {
			t.Fatal(err)
		}
		var joints []byte
		for _, m := range p.Joints {
			for _, v := range m {
				joints = binary.LittleEndian.AppendUint32(joints, math.Float32bits(v))
			}
		}
		if err := dev.WriteBuffer(buf, 0, joints); err != nil {
			t.Fatal(err)
		}
		clear(p.Joints)
		src.Skin.Revision++
		if _, idx, err := gpu.Compute(d, out, &p, src, 3, false); err != nil || idx == 0 {
			t.Fatal(frame, idx, err)
		}
		c := gpu.gpu
		tris := make([]byte, c.sizes[2])
		root := make([]byte, nodeStride)
		if err := dev.ReadBuffer(c.input[2], 0, tris); err != nil {
			t.Fatal(err)
		}
		if err := dev.ReadBuffer(c.input[1], 0, root); err != nil {
			t.Fatal(err)
		}
		check := func(data []byte, ref vec) {
			t.Helper()
			for axis, want := range ref {
				got := math.Float32frombits(binary.LittleEndian.Uint32(data[4*axis:]))
				if !finite(got) || math.Abs(float64(got-want)) > .00001 {
					t.Fatalf("frame %d axis %d got %g want %g", frame, axis, got, want)
				}
			}
		}
		for _, tri := range cpu.world.tris {
			data := tris[triangleStride*tri.source:]
			check(data, tri.a)
			check(data[16:], tri.e1)
			check(data[32:], tri.e2)
		}
		check(root, cpu.world.nodes[0].lo)
		check(root[16:], cpu.world.nodes[0].hi)
		checkProbeTreeSH(t, "GPU skinned probe room", dev, out, cpu.Volume().SH)
		p.Joints[1] = mgl32.Ident4()
	}
}
