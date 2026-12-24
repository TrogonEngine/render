package dynamicgi

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestDeformInputResidency(t *testing.T) {
	p, src := skinRoom()
	src.Deform, src.Skin = true, nil
	d := &buildRecorder{}
	c := &compute{dev: d, builder: &treeBuilder{}, skin: skinPass{pipe: 1}}
	s := sceneForTest(t, 1)
	s.gpu = c
	frame := func() gfx.SubmissionIndex {
		t.Helper()
		d.writes = nil
		_, idx, err := s.Compute(d, 100, &p, src, 3, false)
		if (err != nil) != (d.failWrite != 0 || d.failSubmit) {
			t.Fatal(err)
		}
		return idx
	}
	frame()
	k := &c.skin
	if k.joints == 0 || k.deltas == 0 || k.active == 0 || !s.packetPose {
		t.Fatal("missing packet deformation resources")
	}
	old, oldDeltas := bytes.Clone(d.buf[k.input-1]), bytes.Clone(d.buf[k.deltas-1])
	p.Morphs[0].Weight = -.5
	p.Joints[1] = mgl32.Translate3D(.5, 0, 0)
	frame()
	if got, want := d.writes[1:], []probeWrite{{k.active, 0, activeStride}, {k.joints, 64, 64}}; !slices.Equal(got, want) {
		t.Fatalf("changed morph and joint rewrote geometry: %v", got)
	}
	if frame() != 0 || len(d.writes) != 0 {
		t.Fatal("resubmitted a settled pose")
	}
	p.Instances[0].Morphs = gfx.MorphRange{}
	d.failWrite = k.active
	frame()
	d.failWrite = 0
	frame()
	if len(d.writes) != 2 || d.writes[1].id != k.active || !bytes.Equal(d.buf[k.active-1], make([]byte, activeStride)) {
		t.Fatal("did not repair weights", d.writes)
	}
	p.Joints[2] = mgl32.Translate3D(5, 0, 0)
	d.failSubmit = true
	frame()
	d.failSubmit = false
	if frame() == 0 || d.passes < 3 {
		t.Fatal("failed pose submission not retried")
	}
	if !bytes.Equal(old, d.buf[k.input-1]) || !bytes.Equal(oldDeltas, d.buf[k.deltas-1]) || c.builder.refits != 3 {
		t.Fatal("rebuilt static inputs", c.builder.refits)
	}
}

func TestDeformWeightSelection(t *testing.T) {
	mesh := &gfx.MeshData{Vertices: make([]float32, gfx.MeshVertexFloats)}
	weights := make([]gfx.MorphWeight, gfx.MaxActiveMorphs+2)
	for i := range weights {
		weights[i] = gfx.MorphWeight{Target: uint32(len(weights) - i - 1), Weight: -.5}
		mesh.Morphs = append(mesh.Morphs, gfx.MorphTarget{Vertices: []uint32{0}, Position: [][3]float32{{1, 0, 0}}})
	}
	mesh.Morphs[0].Normal, mesh.Morphs[0].Position = mesh.Morphs[0].Position, nil
	weights[0].Weight = 2
	item := part{mesh: mesh}
	item.Morphs.Count = uint32(len(weights))
	var table morphTable
	if err := table.build([]part{item}, gfx.BaselineLimits()); err != nil {
		t.Fatal(err)
	}
	got := table.active(nil, &item, weights)
	at := func(i int) uint32 { return binary.LittleEndian.Uint32(got[i:]) }
	if at(0) != uint32(len(weights)-2) || at(8) != math.Float32bits(2) || at(20) != 0 || at(24) != math.Float32bits(-.5) || at(activeStride-16) != gfx.MaxActiveMorphs-3 {
		t.Fatal("wrong morph priority or tie order")
	}
}

func TestDeformInvalidStream(t *testing.T) {
	p, src := room()
	s := sceneForTest(t, 1)
	src.Positions = map[gfx.MeshID]PositionStream{1: {Buffer: 12, Stride: 12}}
	if _, err := s.Update(&p, src, 3); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal("GPU stream consumed by host builder", err)
	}
	s.gpu = &compute{dev: &buildRecorder{}, builder: &treeBuilder{}}
	for _, bad := range []PositionStream{{Stride: 12}, {Buffer: 1, Stride: 8}, {Buffer: 1, Stride: 13}} {
		src.Positions[1] = bad
		if err := s.prepare(&p, src, 1); err == nil {
			t.Fatal("accepted invalid position stream", bad)
		}
	}
}

func TestVulkanDeformStreams(t *testing.T) { checkDeformStreams(t, gfx.BackendVulkan) }
func TestDX12DeformStreams(t *testing.T)   { checkDeformStreams(t, gfx.BackendDX12) }
func TestMetalDeformStreams(t *testing.T)  { checkDeformStreams(t, gfx.BackendMetal) }

// Mix live positions, a shared morph target and a packet pose. Check each
// triangle against the CPU evaluator after independent edits to each source.
func checkDeformStreams(t *testing.T, backend gfx.Backend) {
	cpu, gpu := sceneForTest(t, 1), sceneForTest(t, 1)
	dev, out := probeTreeTargetOn(t, gpu, backend)
	d := &readableTreeDevice{dev}
	p, src := skinRoom()
	src.Skin = nil
	src.Deform = true
	m := src.Meshes[1]
	rigid := *m
	rigid.Skin = nil
	src.Meshes[2] = &rigid
	middle := p.Instances[0]
	middle.Mesh, middle.Palette, middle.Transform[12] = 2, 0, 7
	last := p.Instances[0]
	last.Transform[12] = 12
	p.Instances = append(p.Instances, middle, last)
	count := len(m.Vertices) / m.Format.Floats()
	buffer, err := dev.CreateBuffer(&gfx.BufferDesc{Label: "test.live", Size: uint64(count * 16), Usage: gfx.BufferCopyDst | gfx.BufferStorage})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Release(buffer.Resource())
	src.Positions = make(map[gfx.MeshID]PositionStream)
	position := PositionStream{Buffer: buffer, Stride: 16}
	var input gfx.BufferID
	var updated gfx.MeshData
	for frame := range 6 {
		switch frame {
		case 0, 1, 5:
			updated = *m
			updated.Vertices = slices.Clone(m.Vertices)
			data := make([]byte, count*16)
			for i := range count {
				v := updated.Vertices[m.Format.Floats()*i:]
				v[2] += float32(frame) * .075
				for axis := range 3 {
					binary.LittleEndian.PutUint32(data[16*i+4*axis:], math.Float32bits(v[axis]))
				}
			}
			if err := dev.WriteBuffer(buffer, 0, data); err != nil {
				t.Fatal(err)
			}
			position.Revision++
			src.Positions[1] = position
		case 2:
			p.Morphs[0].Weight = -.75
		case 3:
			p.Joints[2] = mgl32.Translate3D(0, .125, 0)
		case 4:
			p.Instances[1].Morphs = gfx.MorphRange{}
		}
		ref := src
		ref.Positions = nil
		ref.Deform = false
		clone := updated
		ref.Meshes = map[gfx.MeshID]*gfx.MeshData{1: &clone, 2: &rigid}
		if _, err := cpu.Update(&p, ref, 3); err != nil {
			t.Fatal(err)
		}
		if _, idx, err := gpu.Compute(d, out, &p, src, 3, false); err != nil || idx == 0 {
			t.Fatal(frame, idx, err)
		}
		c := gpu.gpu
		if frame > 0 && input != c.skin.input {
			t.Fatal("rebuilt descriptors", frame)
		}
		input = c.skin.input
		triangles := make([]byte, c.sizes[2])
		if err := dev.ReadBuffer(c.input[2], 0, triangles); err != nil {
			t.Fatal(err)
		}
		for _, tri := range cpu.world.tris {
			for i, v := range []vec{tri.a, tri.e1, tri.e2} {
				data := triangles[triangleStride*tri.source+i*16:]
				for axis, want := range v {
					got := math.Float32frombits(binary.LittleEndian.Uint32(data[4*axis:]))
					if !finite(got) || math.Abs(float64(got-want)) > 1e-5 {
						t.Fatalf("frame %d triangle %d field %d[%d] got %g want %g", frame, tri.source, i, axis, got, want)
					}
				}
			}
		}
		checkProbeTreeSH(t, "live GI", dev, out, cpu.Volume().SH)
	}
}
