package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestAutomaticGISettings(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	defaults := GIConfig{Quality: "medium", Rays: 64, Bounces: 3, Sweeps: 32, ProbeBudget: 32}
	if r.DynamicGI() != defaults || r.autoGI.src.Meshes != nil {
		t.Fatal("unexpected default cost", r.DynamicGI())
	}
	for _, bad := range []GIConfig{{Rays: 7}, {Rays: 4097}, {Bounces: 9}, {Sweeps: -1}, {Sweeps: 33}, {ProbeBudget: -1}, {Quality: "wrong"}} {
		if r.SetDynamicGI(bad) == nil || r.DynamicGI() != defaults {
			t.Fatalf("accepted %+v", bad)
		}
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if r.SetDynamicGI(GIConfig{Enabled: true}) == nil {
		t.Fatal("enabled without retained mesh")
	}
	if err := r.DestroyMesh(id); err != nil {
		t.Fatal(err)
	}
	if err := r.SetDynamicGI(GIConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(packet(nil, 0)); err != nil {
		t.Fatal(err)
	}
	if n, active := r.GIProgress(); active || n != 0 {
		t.Fatal("empty null frame reported active", n)
	}
}

func TestAutomaticGIAssets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{RetainGISources: true})
	defer closeAll(t, r, dev)
	m := cube()
	mesh, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	src := &r.autoGI.src
	m.Vertices[0], m.Indices[0] = 9, 1
	if src.Meshes[mesh].Vertices[0] != 0 || src.Meshes[mesh].Indices[0] != 0 {
		t.Fatal("borrowed mutable mesh")
	}
	pixel := []byte{10, 80, 255, 255}
	tex, err := r.UploadTexture(&gfx.TextureData{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pixel}})
	if err != nil {
		t.Fatal(err)
	}
	pixel[0] = 255
	if src.Textures[tex].Mips[0][0] != 10 {
		t.Fatal("borrowed mutable texture")
	}
	d := defaultMaterialDesc()
	d.Alpha = gfx.AlphaBlend
	d.Params.GlassIOR = 1.5
	d.Textures.BaseColor = tex
	mat, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	d.Textures.BaseColor = 0
	if src.Materials[mat].Textures.BaseColor != tex {
		t.Fatal("borrowed material")
	}
	if err := r.SetDynamicGI(GIConfig{Enabled: true, Specular: true}); err != nil {
		t.Fatal(err)
	}
	if r.SetGIAbsorption(mat, mgl32.Vec3{float32(math.NaN())}) == nil {
		t.Fatal("accepted NaN")
	}
	if err := r.SetGIAbsorption(mat, mgl32.Vec3{1, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if src.Absorption[mat][0] != 1 {
		t.Fatal("absorption not registered")
	}
	if err := r.Render(packet([]gfx.MeshID{mesh}, 1)); err != nil {
		t.Fatal(err)
	}
	if _, active := r.GIProgress(); active {
		t.Fatal("unsupported device")
	}
	if err := r.DestroyMaterial(mat); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyTexture(tex); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyMesh(mesh); err != nil {
		t.Fatal(err)
	}
	if len(src.Meshes)+len(src.Materials)+len(src.Textures)+len(src.Absorption) != 0 {
		t.Fatal("retained destroyed assets")
	}
}

func TestAutomaticGIGrid(t *testing.T) {
	p := packet(nil, 0)
	for quality, res := range map[string][3]int{"low": {7, 4, 7}, "medium": {11, 6, 11}, "high": {17, 9, 17}} {
		v := giGrid(p, quality)
		if v.Res != res {
			t.Fatal(quality, v.Res)
		}
		p.Views[0].View = mgl32.Translate3D(1, 0, 0)
		if giGrid(p, quality).Min != v.Min {
			t.Fatal("camera motion reset grid")
		}
	}
	baked := &gfx.IrradianceVolume{Max: mgl32.Vec3{2, 1, 2}, Res: [3]int{2, 1, 2}, SH: make([][4][3]float32, 4)}
	baked.SH[3][0][0] = 9
	p.Environment.Irradiance = baked
	v := giGrid(p, "medium")
	if v.Min != baked.Min || v.Max != baked.Max || v.SH != nil {
		t.Fatal("incorrect room bounds or doubled baseline")
	}
	last := v.Res[0]*v.Res[1]*v.Res[2] - 1
	if seedProbe(&v, baked, last)[0][0] != 9 || seedProbe(&v, baked, 0)[0][0] != 0 {
		t.Fatal("seed mapping")
	}
}

func TestAutomaticGISettleAndUnload(t *testing.T) {
	if !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("select Vulkan, DX12 or Metal")
	}
	r := cloudRenderer(t)
	checkComputeBackend(t, r.Caps())
	if err := r.SetDynamicGI(GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}); err != nil {
		t.Fatal(err)
	}
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	stale, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	d := defaultMaterialDesc()
	material, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{stale, id, id}, 3)
	p.Instances[1].Material = material
	room := &gfx.IrradianceVolume{Res: [3]int{1, 1, 1}, SH: make([][4][3]float32, 1)}
	p.Environment.Irradiance = room
	if err := r.DestroyMesh(stale); err != nil {
		t.Fatal(err)
	}
	if err := r.DestroyMaterial(material); err != nil {
		t.Fatal(err)
	}
	for left := 31; left >= 0; left-- {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if p.Environment.Irradiance != room || len(p.Instances) != 3 {
			t.Fatal("renderer changed packet")
		}
		if n, active := r.GIProgress(); !active || n != left {
			t.Fatal("unexpected progress", n, active)
		}
		if s := r.Settled(0); s.PendingProbes != left || left > 0 && s.Settled {
			t.Fatal("wrong probe count", s)
		}
	}
	if !r.autoGI.src.Sky || r.autoGI.src.Sweeps != 32 {
		t.Fatal("automatic sky or default sweep count was not forwarded")
	}
	if err := r.SetDynamicGI(GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1, Sweeps: 2, DisableSky: true}); err != nil {
		t.Fatal(err)
	}
	for left := 1; left >= 0; left-- {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if n, active := r.GIProgress(); !active || n != left || r.autoGI.src.Sky {
			t.Fatalf("two sweeps with sky disabled: pending %d active %t sky %t", n, active, r.autoGI.src.Sky)
		}
	}
	if err := r.SetDynamicGI(GIConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if _, active := r.GIProgress(); active || r.gi.vol != room || r.gi.filtered {
		t.Fatal("did not return to room lighting")
	}
}

func TestAutomaticGIOceanPositions(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{RetainGISources: true})
	defer closeAll(t, r, dev)
	ocean, err := r.NewOcean(OceanConfig{Grid: 16, WindAngle: -2})
	if err != nil {
		t.Fatal(err)
	}
	id := ocean.mesh
	g := &r.autoGI
	if !g.src.Deform {
		t.Fatal("automatic GI did not request GPU deformation")
	}
	p := packet(nil, 0)
	for i := range 2 {
		p.Instances = p.Instances[:0]
		if err := ocean.Append(p, OceanFrame{Seconds: float64(i)}); err != nil {
			t.Fatal(err)
		}
		stream := g.src.Positions[id]
		if stream.Buffer == 0 || stream.Stride != meshVertexStride || stream.Revision != uint64(i+1) || !stream.IgnoreTint {
			t.Fatal(stream)
		}
		original := p.Instances
		g.hostPositions(p)
		if p.Instances[0].Color != (mgl32.Vec4{1, 1, 1, 1}) || original[0].Color == p.Instances[0].Color {
			t.Fatal("incorrect ocean tint")
		}
		if !bytes.Equal(uploadBytes(g.src.Meshes[id].Vertices), ocean.data) {
			t.Fatal("host tree would use stale wave heights")
		}
		p.Instances = original
	}
	if err := ocean.Close(); err != nil {
		t.Fatal(err)
	}
	if g.src.Positions[id].Buffer != 0 || g.live[id] != nil {
		t.Fatal("retained a destroyed ocean")
	}
}

func TestIndirectPacketIsolation(t *testing.T) {
	var p gfx.FramePacket
	p.GIProxies = []gfx.Instance{{Mesh: 1}}
	p.Instances = []gfx.Instance{{Mesh: 2}}
	p.Lights = []gfx.Light{{Intensity: 2}}
	p.AddPalette(2)
	q, err := indirectPacket(&p)
	if err != nil || q.Instances[0].Mesh != 1 || len(q.Joints)+len(q.Palettes) != 0 || q.Lights[0].Intensity != 2 || len(p.Joints) != 2 || p.Instances[0].Mesh != 2 {
		t.Fatalf("proxy selection: %v", err)
	}
	var s Scene
	s.Replace(&p)
	p.GIProxies[0].Palette = 1
	if _, err := indirectPacket(&p); err == nil {
		t.Fatal("accepted animated proxy")
	}
	p.Reset()
	if len(p.GIProxies) != 0 || s.packet.GIProxies[0].Palette != 0 {
		t.Fatal("proxy storage shared or stale")
	}
	s.Replace(&p)
	if len(s.packet.GIProxies) != 0 {
		t.Fatal("disabled proxies still resident")
	}
}

// Only the indirect geometry emits. The camera sees a plain white receiver.
// A seed, a CPU light list or a stale storage binding cannot explain both
// the on-device coefficients and the colour change on the receiver.
func checkAutomaticGI(t *testing.T) {
	const count = 7 // low quality splits the longest axis into six intervals
	cfg := GIConfig{Enabled: true, Quality: "low", Rays: 16, Bounces: 1, Sweeps: 2, ProbeBudget: count, DisableSky: true}
	s, d := newParityStage(t, 64, 64, Config{DynamicGI: cfg, AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	white := mgl32.Vec4{1, 1, 1, 1}
	center := mgl32.Vec3{0, 0, -3}
	seed := &gfx.IrradianceVolume{Min: center.Sub(mgl32.Vec3{.25, 0, 0}), Max: center.Add(mgl32.Vec3{.25, 0, 0}), Res: [3]int{1, 1, 1}, SH: make([][4][3]float32, 1)}
	seed.SH[0][0][2] = 3
	p.Environment.Irradiance = seed
	p.Environment.Intensity = .001
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.QuadMesh()), Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)), Color: white}}
	p.GIProxies = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: white}}
	for channel := range 2 {
		mat := defaultMaterialDesc()
		mat.Params.Emissive[channel] = 1
		id, err := r.CreateMaterial(&mat)
		if err != nil {
			t.Fatal(err)
		}
		p.GIProxies[0].Material = id
		prior := d.dispatches[d.probes]
		for range 2 {
			p.Frame++
			s.draw()
		}
		if pending, active := r.GIProgress(); !active || pending != 0 || !r.gi.filtered || r.gi.vol == seed || r.autoGI.hostDeformation || p.Environment.Irradiance != seed {
			t.Fatalf("automatic GI pending %d active %t filtered %t host %t", pending, active, r.gi.filtered, r.autoGI.hostDeformation)
		}
		if d.probes == 0 || d.dispatches[d.probes]-prior != 2 || d.tree == 0 || d.dispatches[d.tree] == 0 {
			t.Fatalf("probe sweeps %d, GPU tree builds %d", d.dispatches[d.probes]-prior, d.dispatches[d.tree])
		}
		// Filtered probes use twelve float32 SH coefficients followed
		// by a separate array of twelve-word visibility/history records.
		data := make([]byte, 96*count)
		if err := d.ReadBuffer(r.gi.buf, 0, data); err != nil {
			t.Fatal(err)
		}
		word := func(record, k int) float32 {
			return math.Float32frombits(binary.LittleEndian.Uint32(data[48*record+4*k:]))
		}
		for i := range count {
			if visits := word(count+i, 3); visits != 2 {
				t.Fatalf("probe %d visits %g", i, visits)
			}
			for c := range 3 {
				want := float32(0)
				if c == channel {
					want = float32(math.Sqrt(4 * math.Pi))
				}
				if dc := word(i, c*4); !finite(dc) || mgl32.Abs(dc-want) > .001 {
					t.Fatalf("channel %d probe %d DC %g, want %g", c, i, dc, want)
				}
			}
		}
		pixel := s.read().NRGBAAt(32, 32)
		t.Logf("emission %v receiver %v", mat.Params.Emissive, pixel)
		rgb := [3]uint8{pixel.R, pixel.G, pixel.B}
		if rgb[channel] < 130 || rgb[1-channel] > 30 || rgb[2] > 30 {
			t.Fatal("receiver did not consume traced probes", pixel)
		}
	}
	if err := r.SetDynamicGI(GIConfig{}); err != nil {
		t.Fatal(err)
	}
	p.Frame++
	if pixel := s.draw().NRGBAAt(32, 32); pixel.B < 130 || pixel.R > 30 || pixel.G > 30 {
		t.Fatal("receiver did not return to authored probes", pixel)
	}
}
