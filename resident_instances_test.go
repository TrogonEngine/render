package render

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestResidentCamera(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{GPUInstances: true, AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 513)
	checkViewSubmit(t, r, p, 1, true)
	if got := r.GPUInstanceStats(); got != (GPUInstanceStats{Batches: 1, Candidates: 513, Dispatches: 2}) {
		t.Fatalf("first frame %+v", got)
	}
	p.Views[0].View[12] = -80
	checkViewSubmit(t, r, p, 1, true)
	if got := r.GPUInstanceStats(); got.Reused != 513 || got.Dispatches != 2 {
		t.Fatalf("camera move %+v", got)
	}
	p.Sun.Ambient += .1
	checkViewSubmit(t, r, p, 1, true)
	if got := r.GPUInstanceStats(); got.Reused != 513 || got.Dispatches != 0 || got.ReusedViews != 1 {
		t.Fatalf("lighting change %+v", got)
	}
	p.Instances[0].Color[0] = .2
	checkViewSubmit(t, r, p, 2, true)
	if got := r.GPUInstanceStats(); got.Reused != 0 || got.Dispatches != 2 {
		t.Fatalf("color swap %+v", got)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if got := r.GPUInstanceStats(); got.Dispatches != 0 || got.ReusedViews != 1 {
		t.Fatalf("identical records %+v", got)
	}
	old := r.resident.stream.out
	p = packet([]gfx.MeshID{id}, 2049)
	checkViewSubmit(t, r, p, 3, true)
	if old == 0 || old == r.resident.stream.out || r.views[0].instanceGroup == 0 {
		t.Fatal("stale storage after resize")
	}
	p = packet([]gfx.MeshID{id}, 1)
	for range instanceTrimFrames {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	if r.resident.stream.out != 0 || r.views[0].instanceGroup != 0 {
		t.Fatal("unused camera storage retained")
	}
}

func TestResidentPluginPublication(t *testing.T) {
	dev := null.NewPlugin(null.Config{})
	rp := NewPlugin(Config{Logger: quietLogger(), NoBackgroundPrewarm: true, RedrawOnChange: true})
	app := core.NewApp(dev, rp)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
	}()
	if err := rp.Renderer().PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	pk := app.MustResource[*gfx.Packets]()
	for i, want := range []int{1, 1, 1, 2} {
		if i != 1 {
			*pk.Back() = *packet(nil, 0)
			pk.Back().Tick = uint64(i)
			pk.Back().Revision = uint64(i)
			if i == 3 {
				pk.Back().Sun.Ambient++
			}
			pk.Publish()
		}
		if err := app.FrameDraw(); err != nil {
			t.Fatal(err)
		}
		if got := dev.Device().Stats().Submits; int(got) != want {
			t.Fatalf("got %d submissions, want %d, err=%v", got, want, rp.Err())
		}
	}
}

func TestVulkanResidentCamera(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	render := func(gpu bool) [][]byte {
		s := newStage(t, 128, 128, Config{GPUInstances: gpu, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		id := s.mesh(testscene.CubeMesh())
		mat := s.unlit(mgl32.Vec4{1, 1, 1, 1})
		p := s.p
		for i := range 515 {
			x := float32(i * 20)
			color := mgl32.Vec4{1, 0, 0, 1}
			if i == 1 {
				color = mgl32.Vec4{0, 1, 0, 1}
			}
			p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Material: mat, Color: color, Transform: mgl32.Translate3D(x, 0, -4)})
		}
		_ = s.draw()
		var frames [][]byte
		for i, x := range []float32{0, 20, -100, 0} {
			p.Views[0].View = mgl32.Translate3D(-x, 0, 0)
			checkViewSubmit(t, s.r, p, 1, true)
			if gpu {
				stats := s.r.GPUInstanceStats()
				if stats.Candidates != 515 || i != 0 && (stats.Reused != 515 || stats.Dispatches != 2) {
					t.Fatalf("camera %d: %+v", i, stats)
				}
				var rec [casterDrawBytes]byte
				if err := s.r.dev.(gfx.BufferReader).ReadBuffer(s.r.resident.stream.args, 0, rec[:]); err != nil {
					t.Fatal(err)
				}
				want := uint32(1)
				if i == 2 {
					want = 0
				}
				if got := binary.LittleEndian.Uint32(rec[4:]); got != want {
					t.Fatalf("camera %d: indirect count %d, want %d", i, got, want)
				}
			}
			frames = append(frames, s.read().Pix)
		}
		return frames
	}
	got, want := render(true), render(false)
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("camera %d differs from direct rendering", i)
		}
	}
	if bytes.Equal(got[0], got[1]) || bytes.Equal(got[0], got[2]) || !bytes.Equal(got[0], got[3]) {
		t.Fatal("camera did not reveal the expected objects")
	}
}

// Compare against BenchmarkPropFrame on the same 100,000 visible props.
// The null device measures CPU work and transfer sizes only.
func BenchmarkResidentCamera(b *testing.B) {
	r, d := newRenderer(b, null.Config{}, Config{GPUInstances: true, AntiAliasing: AAOff})
	defer closeAll(b, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		b.Fatal(err)
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		b.Fatal(err)
	}
	p := propPacket(id, 1)
	if _, err := r.RenderIfChanged(p, 1); err != nil {
		b.Fatal(err)
	}
	writes := &instanceWrites{Device: r.dev, r: r}
	r.dev = writes
	b.ReportAllocs()
	for b.Loop() {
		p.Views[0].View[12] = .01 - p.Views[0].View[12]
		if drawn, err := r.RenderIfChanged(p, 1); !drawn || err != nil {
			b.Fatal(drawn, err)
		}
	}
	if got := r.GPUInstanceStats(); got.Dispatches != 2 || got.Reused != uint32(len(p.Instances)) {
		b.Fatal(got)
	}
	b.ReportMetric(float64(writes.bytes)/float64(b.N), "upload-B/frame")
}

type rejectCameraStorage struct{ gfx.Device }

func (d rejectCameraStorage) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Label == "camera.args" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(desc)
}

func TestResidentCameraFallback(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true, GPUShadowCulling: true, AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	r.dev = rejectCameraStorage{r.dev}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 512)
	p.Sun.Shadows = true
	for i := range p.Instances {
		p.Instances[i].Transform[14] = -4
	}
	for i := range 2 {
		p.Views[0].View[12] = float32(i)
		checkViewSubmit(t, r, p, 1, true)
		if !r.resident.stream.failed || r.GPUInstanceStats().Candidates != 0 || r.GPUShadowStats().Candidates != 512 {
			t.Fatal(r.GPUInstanceStats(), r.GPUShadowStats())
		}
		direct := false
		for _, cmd := range d.LastSubmit().Cmds {
			if cmd.Op == gfx.OpDrawIndexed && cmd.Instances == 512 {
				direct = true
			}
		}
		if !direct {
			t.Fatal("missing direct camera draw after allocation failure")
		}
	}
}
