package render

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Capture the device-side image independently of the CPU upload mirrors.
// A failing write leaves any earlier writes in the same frame visible.
type residentCapture struct {
	gfx.Device
	images map[gfx.BufferID]*residentImage
}

type residentImage struct {
	data                     []byte
	offset                   uint64
	writes, uploaded, failAt int
}

func (c *residentCapture) WriteBuffer(id gfx.BufferID, offset uint64, data []byte) error {
	im := c.images[id]
	if im == nil {
		im = &residentImage{data: make([]byte, c.Bytes(id.Resource()))}
		c.images[id] = im
	}
	im.writes++
	if im.writes == im.failAt {
		return errSpanWrite
	}
	if err := c.Device.WriteBuffer(id, offset, data); err != nil {
		return err
	}
	im.offset = offset
	im.uploaded += len(data)
	copy(im.data[offset:offset+uint64(len(data))], data)
	return nil
}

func (im *residentImage) check(t *testing.T, written, uploaded int) {
	t.Helper()
	if im.writes != written || im.uploaded != uploaded {
		t.Fatalf("got %d writes and %d bytes, want %d and %d", im.writes, im.uploaded, written, uploaded)
	}
	im.writes, im.uploaded = 0, 0
}

func TestResidentJointRanges(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	c := &residentCapture{Device: d, images: make(map[gfx.BufferID]*residentImage)}
	r.dev = c
	var p gfx.FramePacket
	add := func() {
		_, js := p.AddPalette(gfx.MaxPaletteJoints)
		for j := range js {
			js[j] = mgl32.Translate3D(float32(j), 0, 0)
		}
	}
	for range minJoints / gfx.MaxPaletteJoints {
		add()
	}
	upload := func() {
		if err := r.uploadJoints(&p); err != nil {
			t.Fatal(err)
		}
	}
	check := func(writes, n int) {
		t.Helper()
		upload()
		im := c.images[r.shared.joints]
		im.check(t, writes, n*jointStride)
		for i, m := range p.Joints {
			if !bytes.Equal(im.data[i*jointStride:][:jointStride], matrixBytes(m)) {
				t.Fatalf("wrong joint %d after %d writes", i, writes)
			}
		}
	}
	check(1, len(p.Joints))
	check(0, 0)
	// Bit changes count even when the floating-point values compare equal.
	p.Joints[64][13] = math.Float32frombits(1 << 31)
	check(1, 1)
	im := c.images[r.shared.joints]
	if im.offset != 64*jointStride {
		t.Fatal("wrong joint offset", im.offset)
	}
	for _, i := range []int{0, 3, 63, 64, 65, minJoints - 1} {
		p.Joints[i][12]++
	}
	check(4, 6)
	if n := testing.AllocsPerRun(25, func() { p.Joints[123][12]++; upload() }); n != 0 {
		t.Fatalf("warm sparse uploads allocated %g times", n)
	}
	im.writes, im.uploaded = 0, 0
	for i := 0; i < len(p.Joints); i += 2 {
		p.Joints[i][12]++
	}
	upload()
	if im.writes > instanceWriteLimit {
		t.Fatal("fragmented upload exceeded queue budget", im.writes)
	}
	im.writes, im.uploaded = 0, 0
	check(0, 0)
	p.Joints[0][12]++
	p.Joints[7][12]++
	im.failAt = 2
	if err := r.uploadJoints(&p); !errors.Is(err, errSpanWrite) {
		t.Fatal(err)
	}
	im.check(t, 2, jointStride)
	im.failAt = 0
	p.Joints[0][12]-- // revert the edit already sent
	check(1, len(p.Joints))
	check(0, 0)
	// Tail contents survive a shorter packet. Growth must repopulate
	// even the unchanged prefix when the buffer itself is replaced.
	full := p
	p.Joints, p.Palettes = p.Joints[:gfx.MaxPaletteJoints], p.Palettes[:1]
	check(0, 0)
	p = full
	check(0, 0)
	add()
	check(1, len(p.Joints))
	check(0, 0)
}

func TestResidentShadowTables(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, ShadowSize: 128})
	defer closeAll(t, r, d)
	c := &residentCapture{Device: d, images: make(map[gfx.BufferID]*residentImage)}
	r.dev = c
	p := pagedSpotScene(t, r, 3)
	p.Views = append(p.Views, p.Views[0])
	draw := func() {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	a, b := c.images[r.views[0].lb.shadowTable], c.images[r.views[1].lb.shadowTable]
	for _, im := range []*residentImage{a, b} {
		im.check(t, 1, 3*gpuShadowFaceSize)
	}
	draw()
	for _, im := range []*residentImage{a, b} {
		im.check(t, 0, 0)
	}
	upload := func() {
		if err := r.uploadShadowPages(&r.views[0]); err != nil {
			t.Fatal(err)
		}
	}
	r.virtual.table.Faces[1].Params[3]++
	upload()
	a.check(t, 1, gpuShadowFaceSize)
	if a.offset != gpuShadowFaceSize || bytes.Equal(a.data, b.data) {
		t.Fatal("page mappings crossed views")
	}
	if n := testing.AllocsPerRun(25, upload); n != 0 {
		t.Fatal("warm shadow uploads allocated", n)
	}
	a.check(t, 0, 0)
	r.virtual.table.Faces[0].Params[3]++
	r.virtual.table.Faces[2].Params[3]++
	a.failAt = 2
	if err := r.uploadShadowPages(&r.views[0]); !errors.Is(err, errSpanWrite) {
		t.Fatal(err)
	}
	a.check(t, 2, gpuShadowFaceSize)
	a.failAt = 0
	upload()
	a.check(t, 1, 3*gpuShadowFaceSize)
	if !bytes.Equal(a.data[:3*gpuShadowFaceSize], r.virtual.data[:3*gpuShadowFaceSize]) {
		t.Fatal("stale page mapping on retry")
	}
	draw()
	a.check(t, 1, 3*gpuShadowFaceSize)
	b.check(t, 0, 0)
	if !bytes.Equal(a.data, b.data) {
		t.Fatal("views disagree after restoring common table")
	}
}

func TestResidentMotionHistory(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal4x})
	defer closeAll(t, r, d)
	id, err := r.CreateMesh(motionTriangle(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	p.Views[0].Lens.MotionBlur = .5
	pal, joints := p.AddPalette(1)
	joints[0] = mgl32.Ident4()
	p.Instances[0].Palette, p.Instances[0].MotionID = pal, 1
	p.Instances[0].Morphs = p.AddMorphs([]float32{.25})
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -2)
	c := &residentCapture{Device: d, images: make(map[gfx.BufferID]*residentImage)}
	r.dev = c
	draw := func() {
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	settle(t, r, p)
	draw()
	draw()
	js, ws, parts := c.images[r.motion.joints.buf], c.images[r.motion.weights.buf], c.images[r.motion.buf]
	for _, im := range []*residentImage{js, ws, parts} {
		im.writes, im.uploaded = 0, 0
	}
	draw()
	for _, im := range []*residentImage{js, ws, parts} {
		im.check(t, 0, 0)
	}
	p.Joints[0][12] = 1
	p.Morphs[0].Weight = .5
	for _, slot := range []uint64{1, 0} {
		draw()
		js.check(t, 1, jointStride)
		ws.check(t, 1, gpuMorphActiveSize)
		parts.check(t, 0, 0)
		if js.offset != slot*jointStride || ws.offset != slot*gpuMorphActiveSize {
			t.Fatal("wrong history offsets", js.offset, ws.offset)
		}
	}
	draw()
	for _, im := range []*residentImage{js, ws, parts} {
		im.check(t, 0, 0)
	}
	p.Instances[0].Transform[12]++
	draw()
	parts.check(t, 1, motionStride)
	js.check(t, 0, 0)
	draw()
	parts.check(t, 0, 0)
	js.check(t, 1, jointStride)
	if js.offset != 2*jointStride {
		t.Fatal("old model at wrong offset", js.offset)
	}
}

// 512 characters, each with 64 joints. Count the bytes the queue sees
// independently of mesh sorting, culling and shadow preparation.
func BenchmarkResidentJoints(b *testing.B) {
	for _, mode := range []string{"static", "one", "all"} {
		b.Run(mode, func(b *testing.B) {
			r, p := skinnedCrowd(b, 512)
			id := r.shared.joints
			im := &residentImage{data: bytes.Clone(r.jointData)}
			r.dev = &residentCapture{Device: r.dev, images: map[gfx.BufferID]*residentImage{id: im}}
			b.ReportAllocs()
			for b.Loop() {
				switch mode {
				case "one":
					p.Joints[len(p.Joints)/2][12]++
				case "all":
					for i := range p.Joints {
						p.Joints[i][12]++
					}
				}
				if err := r.uploadJoints(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(im.uploaded)/float64(b.N), "upload-B/frame")
		})
	}
}
