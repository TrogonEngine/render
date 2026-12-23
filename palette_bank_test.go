package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func packetCrowd(t testing.TB, r *Renderer, p *gfx.FramePacket) {
	t.Helper()
	const actors, joints = 512, 64

	m := testscene.CubeMesh()
	m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
		m.Skin[i].Joints[0] = joints - 1
	}
	mesh, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Label: "unlit", Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, .25, .5, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range actors {
		palette, _ := p.AddPalette(joints)
		at := mgl32.Translate3D(float32(i%32)-16, float32(i/32)-8, -21).Mul4(mgl32.Scale3D(.24, .24, .24))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Palette: palette, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: at})
	}
}

func cyclePalettes(p *gfx.FramePacket, shift, states int) {
	for i, pal := range p.Palettes {
		pose := mgl32.Translate3D(0, float32((i+shift)%states)/8, 0)
		for j := range p.Joints[pal.First : pal.First+pal.Count] {
			p.Joints[int(pal.First)+j] = pose
		}
	}
}

func TestPacketGather(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AAOff})
	defer closeAll(t, r, d)
	dev := &playbackDevice{Device: d}
	r.dev = dev
	p := packet(nil, 0)
	packetCrowd(t, r, p)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	check := func(want bool, bytes uint64) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		got := r.GPUAnimationStats()
		if got.GPU != want || (got.Dispatches == 1) != want || got.ClipBytes != bytes {
			t.Fatal(got)
		}
	}
	cyclePalettes(p, 0, 16)
	check(true, 16*64*64)
	check(false, 0) // unchanged
	p.Joints[1] = mgl32.Translate3D(0, 8, 0)
	check(false, 0) // sparse
	cyclePalettes(p, 1, 16)
	check(true, 0)
	cyclePalettes(p, 2, 512)
	check(false, 0) // unique
	cyclePalettes(p, 3, 16)
	check(true, 16*64*64)
	cyclePalettes(p, 4, 16)
	dev.fail = true
	if err := r.Render(p); err == nil {
		t.Fatal("failed write accepted")
	}
	check(true, 0)
	cyclePalettes(p, 5, 16)
	// A later validation error must not leave a mirror of a gather that
	// never dispatched. Retrying the same tick has to issue the GPU work.
	p.Instances[0].Palette = 0
	if err := r.Render(p); err == nil || r.GPUAnimationStats().Gathered == 0 || len(r.jointData) != 0 {
		t.Fatal("unsubmitted joint state was retained", err)
	}
	p.Instances[0].Palette = 1
	check(true, 0)
	cyclePalettes(p, 6, 16)
	p.Palettes[1].First--
	check(false, 0) // incompatible layout
}

func TestVulkanPacketGather(t *testing.T) { checkPacketGather(t, gfx.BackendVulkan) }
func TestDX12PacketGather(t *testing.T)   { checkPacketGather(t, gfx.BackendDX12) }
func TestMetalPacketGather(t *testing.T)  { checkPacketGather(t, gfx.BackendMetal) }

func checkPacketGather(t *testing.T, backend gfx.Backend) {
	s, d := newPoseStage(t, backend, 256, 128, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	packetCrowd(t, s.r, s.p)
	got := make([]byte, len(s.p.Joints)*jointStride)
	draw := func(shift int, clipBytes uint64) []byte {
		t.Helper()
		cyclePalettes(s.p, shift, 16)
		img := s.draw().Pix
		d.checkDispatches(t, s.r, false)
		if stats := s.r.GPUAnimationStats(); stats.Dispatches != 1 || stats.Gathered != 512 || stats.ClipBytes != clipBytes || stats.ControlBytes != 16*513 {
			t.Fatal(stats)
		}
		if err := d.ReadBuffer(s.r.shared.joints, 0, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, uploadBytes(s.p.Joints)) {
			t.Fatal("gather did not reproduce every joint", shift)
		}
		return img
	}
	a, b := draw(0, 16*64*jointStride), draw(8, 0)

	s.r.animation.failed = true
	for i, image := range [][]byte{a, b} {
		cyclePalettes(s.p, 8*i, 16)
		before := d.dispatches[s.r.animation.pipe]
		if !bytes.Equal(image, s.draw().Pix) {
			t.Fatal("CPU packet and GPU gather differ", i)
		}
		if s.r.GPUAnimationStats().GPU || d.dispatches[s.r.animation.pipe] != before {
			t.Fatal("expected a direct CPU upload")
		}
	}
	if bytes.Equal(a, b) {
		t.Fatal("expected motion")
	}
}

func BenchmarkVulkanPacketGather(b *testing.B) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		b.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	for _, mode := range []string{"direct", "automatic"} {
		b.Run(mode, func(b *testing.B) {
			s := newStage(b, 256, 128, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
			packetCrowd(b, s.r, s.p)
			s.r.animation.failed = mode == "direct"
			draw := func(i int) {
				cyclePalettes(s.p, i, 16)
				if err := s.r.Render(s.p); err != nil {
					b.Fatal(err)
				}
			}
			wait := func() {
				if err := s.r.dev.Wait(s.r.last); err != nil {
					b.Fatal(err)
				}
			}
			for i := range 12 {
				draw(i)
			}
			wait()
			if got := s.r.GPUAnimationStats(); got.GPU != (mode == "automatic") || got.ClipBytes != 0 {
				b.Fatal(got)
			}
			dev := &poseTransferCounter{Device: s.r.dev, joints: s.r.shared.joints, controls: s.r.animation.input}
			s.r.dev = dev
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				draw(i)
			}
			wait()
			b.StopTimer()
			b.ReportMetric(float64(dev.total)/float64(b.N), "upload-B/frame")
		})
	}
}
