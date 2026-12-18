package render

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Mirror only the writes that reached the device. Verify data, not just
// byte counters, after an error in the middle of a multi-span update.
type instanceMirror struct {
	gfx.Device
	r                     *Renderer
	data                  []byte
	writes, bytes, failAt int
}

var errSpanWrite = errors.New("instance write interrupted")

func (d *instanceMirror) WriteBuffer(id gfx.BufferID, at uint64, data []byte) error {
	if id == d.r.instBuf {
		d.writes++
		if d.failAt == d.writes {
			return errSpanWrite
		}
		d.bytes += len(data)
		copy(d.data[at:at+uint64(len(data))], data)
	}
	return d.Device.WriteBuffer(id, at, data)
}

func TestSparseInstanceUploads(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{NoInstanceCulling: true})
	defer closeAll(t, r, dev)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 8192)
	m := &instanceMirror{Device: dev, r: r, data: make([]byte, len(p.Instances)*instanceStride)}
	r.dev = m
	check := func() {
		t.Helper()
		m.writes, m.bytes = 0, 0
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		if m.writes > instanceWriteLimit || !bytes.Equal(m.data, r.instData) {
			t.Fatal("stale GPU data or too many writes", m.writes)
		}
	}
	check()
	for _, i := range []int{0, 3000, 8191} {
		p.Instances[i].Color[0] = .25
	}
	check()
	if m.writes != 3 || m.bytes != 3*instanceStride {
		t.Fatal(m.writes, m.bytes)
	}
	p.Instances[0].Color[1] = .43
	p.Instances[8191].Color[1] = .23
	m.writes, m.failAt = 0, 2
	if err := r.prepareInstances(p); !errors.Is(err, errSpanWrite) || r.instValid != 0 {
		t.Fatal(err, r.instValid)
	}
	m.failAt = 0
	check()
	if m.writes != 1 || m.bytes != len(m.data) {
		t.Fatal("incomplete retry")
	}
	check()
	if m.writes != 0 {
		t.Fatal("unchanged frame uploaded")
	}
	rng := rand.New(rand.NewPCG(729, 14))
	for frame := range 24 {
		for range frame * 7 {
			p.Instances[rng.IntN(len(p.Instances))].Transform[13] = rng.Float32()
		}
		check()
	}
}

func TestInstanceUploadsPreferLargestGaps(t *testing.T) {
	var u instanceUploads
	for i := range instanceWriteLimit + 1 {
		x := i * (i + 1) * minInstanceGap
		u.add(x, x+instanceStride)
	}
	if u.count != instanceWriteLimit || u.spans[0] != (instanceSpan{0, 2*minInstanceGap + instanceStride}) {
		t.Fatal(u)
	}
}

// Compare the scalar hot path against the matrix and vector operations
// used by other passes, including nonuniform scales and mirrored models.
func TestInstanceBoundsAndFrustum(t *testing.T) {
	rng := rand.New(rand.NewPCG(73, 40))
	vp := gfx.PerspectiveReverseZ(1, 2, .1).Mul4(mgl32.HomogRotate3DY(.42))
	near := vp.Row(3).Sub(vp.Row(2))
	cam := instanceCamera{planes: casterPlanes(vp), near: near, nearLength: near.Vec3().Len()}
	for i := range 4096 {
		var model mgl32.Mat4
		for j := range model {
			model[j] = rng.Float32()*8 - 4
		}
		for j := range 3 {
			model[12+j] *= 16
		}
		center := mgl32.Vec3{rng.Float32(), rng.Float32(), rng.Float32()}
		c, scale := instanceBounds(&model, center)
		if c != model.Mul4x1(center.Vec4(1)).Vec3() || scale != maxScale(model) {
			t.Fatal("instance bounds changed", i, c, scale)
		}
		sphere := c.Vec4(scale)
		want := near.Vec3().Dot(c)+near[3] >= -scale*cam.nearLength
		for _, plane := range cam.planes {
			if plane.normal.Dot(c)+plane.offset < -scale*plane.length {
				want = false
			}
		}
		if cam.contains(sphere) != want {
			t.Fatal("frustum result changed", i, sphere)
		}
	}
	// The near plane includes exact tangency.
	cam = instanceCamera{near: mgl32.Vec4{0, 0, -1, -2}, nearLength: 1}
	if !cam.contains(mgl32.Vec4{0, 0, -1, 1}) || cam.contains(mgl32.Vec4{0, 0, -.99, 1}) {
		t.Fatal("near plane boundary changed")
	}
}

// Compare both the direct-write and unchanged-Z paths against generic
// float encoding, including colour-only changes and removal of a probe.
func TestPackedForestRecords(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{NoInstanceCulling: true})
	defer closeAll(t, r, dev)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 128)
	p.Probes = []gfx.ProbePlacement{{BoxMin: mgl32.Vec3{-1, -1, -1}, BoxMax: mgl32.Vec3{1, 1, 1}}}
	rng := rand.New(rand.NewPCG(27, 53))
	for frame := range 3 {
		if frame == 2 {
			p.Probes = nil
		}
		for i := range p.Instances {
			in := &p.Instances[i]
			if frame == 0 {
				for k := range in.Transform {
					in.Transform[k] = rng.Float32()*2 - 1
				}
			} else if frame == 1 && i%2 == 0 {
				in.Transform[14] += .125
			}
			for k := range in.Color {
				in.Color[k] = rng.Float32()
			}
			in.Fade = rng.Float32()
		}
		if err := r.prepareInstances(p); err != nil {
			t.Fatal(err)
		}
		if len(r.order) != len(p.Instances) {
			t.Fatal("missing instances")
		}
		for j, i := range r.order {
			in := &p.Instances[i]
			var want [instanceStride]byte
			putFloats(want[:], in.Transform[:])
			putFloats(want[64:], in.Color[:])
			putU32(want[80:], probeFor(p, in.Transform.Col(3).Vec3()))
			putU32(want[88:], uint32(i)+1)
			putF32(want[92:], in.Fade)
			if !bytes.Equal(r.instData[j*instanceStride:(j+1)*instanceStride], want[:]) {
				t.Fatalf("frame %d instance %d changed bytes", frame, i)
			}
		}
	}
}

// Measure culling, stable draw grouping, packing and upload scheduling for
// repeating rigid foliage as the camera-relative origin advances.
func BenchmarkPrepareForest(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, dev)
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		b.Fatal(err)
	}
	var variants [2]gfx.MaterialID
	for j := range variants {
		variants[j], err = r.CreateMaterial(&gfx.MaterialDesc{NoCastShadows: true, Wind: gfx.WindBend{Flutter: .25}})
		if err != nil {
			b.Fatal(err)
		}
	}
	if err := r.PrewarmBuiltins(); err != nil {
		b.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 16384)
	p.Sun.Shadows = true
	for i := range p.Instances {
		in := &p.Instances[i]
		in.Material = variants[i%2]
		in.Transform[0], in.Transform[5], in.Transform[10] = 6, 9, 6
		in.Transform[12] = float32(i%128-64) * 8
		in.Transform[14] = -float32(i/128+1) * 8
	}
	if err := r.prepareInstances(p); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	var packed uint64
	step := float32(.0625)
	for b.Loop() {
		step = -step
		for i := range p.Instances {
			p.Instances[i].Transform[14] += step
		}
		if err := r.prepareInstances(p); err != nil {
			b.Fatal(err)
		}
		packed += uint64(len(r.order))
	}
	b.ReportMetric(float64(packed)/float64(b.N), "packed/frame")
}
