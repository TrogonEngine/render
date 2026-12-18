package render

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

func TestOceanRebase(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	if _, err := r.NewOcean(OceanConfig{Grid: 513}); err == nil {
		t.Fatal("unbounded mesh")
	}
	o, err := r.NewOcean(OceanConfig{Grid: 31})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	f := OceanFrame{Center: mgl32.Vec3{20, 5, 12}, Origin: [2]float64{1000, -3000}}
	p := packet(nil, 0)
	draw := func() {
		t.Helper()
		p.Instances = p.Instances[:0]
		if err := o.Append(p, f); err != nil {
			t.Fatal(err)
		}
		if len(p.Instances) != 1 || p.Instances[0].Mesh != o.mesh || len(o.axis) != 33 {
			t.Fatal("expected one reusable mesh")
		}
	}
	draw()
	first := bytes.Clone(o.data)
	f.Center[0] -= 64
	f.Origin[0] += 64
	draw()
	if !bytes.Equal(first, o.data) {
		t.Fatal("rebase moved waves")
	}
	f.Seconds += 1
	draw()
	if bytes.Equal(first, o.data) {
		t.Fatal("stationary waves")
	}
	f.Seconds = 0
	f.Bed = func(x, z float32) float32 { return 4.9 }
	draw()
	if bytes.Equal(first, o.data) {
		t.Fatal("bed had no effect on shallow water")
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if err := o.Append(p, f); !errors.Is(err, gfx.ErrClosed) {
		t.Fatal(err)
	}
}

func TestStaticCellCrossFade(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	src, _ := cellFixture(t, r, 1)
	src[0].Transform = mgl32.Ident4()
	c, err := r.NewStaticCell(src, CellLOD{Near: 10, Far: 20, CrossFade: true, Instances: src}, CellLOD{Near: 25, Far: 35, CrossFade: true})
	if err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Sun.Shadows = true
	c.ShadowLOD = true
	for _, d := range []float32{6, 16, 22, 30, 40, 30, 22, 16, 6} {
		p.Instances = p.Instances[:0]
		if _, err := r.AppendCells(p, []CellPlacement{{Cell: c, Offset: mgl32.Vec3{0, 0, -d}}}); err != nil {
			t.Fatal(err)
		}
		a := p.Instances
		switch d {
		case 6, 22:
			if len(a) != 1 || a[0].Fade != 0 {
				t.Fatalf("unexpected blend at %g", d)
			}
		case 16:
			if len(a) != 2 || a[0].Fade <= 0 || a[0].Fade >= 1 || a[0].Fade != -a[1].Fade {
				t.Fatalf("unpaired coverage at %g", d)
			}
		case 30:
			if len(a) != 1 || a[0].Fade <= 0 || a[0].Fade >= 1 {
				t.Fatal("missing retirement fade")
			}
		case 40:
			if len(a) != 0 {
				t.Fatal("retired cell still visible")
			}
		}
	}
}

func TestAtmosphereImage(t *testing.T) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	r, err := New(dev, Config{ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	id, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	p.Instances[0].Transform = mgl32.Translate3D(-.5, -.5, -2)
	p.Sun.Ambient = 1
	p.Environment.NoBloom = true
	p.Environment.NoAO = true
	draw := func() []byte {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		img := make([]byte, 64*32*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	clear := draw()
	// The reverse of a leaf must be present in colour, depth and picking
	// with one set of triangle indices, even with an alpha mask.
	reversed := cube()
	reversed.Indices[1], reversed.Indices[2] = reversed.Indices[2], reversed.Indices[1]
	leaf, err := r.CreateMesh(reversed)
	if err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Mesh = leaf
	if bytes.Equal(clear, draw()) {
		t.Fatal("default material lost face culling")
	}
	desc := defaultMaterialDesc()
	desc.DoubleSided = true
	desc.Alpha = gfx.AlphaMask
	sheet, err := r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := r.material(sheet)
	if m.capture.Cull != gfx.CullNone || m.depthKey(true).Cull != gfx.CullNone {
		t.Fatal("leaf winding mismatch")
	}
	if err := r.cache.Prewarm(m.keys()...); err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Material = sheet
	if !bytes.Equal(clear, draw()) {
		t.Fatal("single indexed leaf missing on reverse side")
	}
	ids, err := r.ReadIDs(p)
	if err != nil {
		t.Fatal(err)
	}
	if ids.Pixels[4*(17*64+28)] == 0 {
		t.Fatal("could not pick the reverse side")
	}
	p.Instances[0].Mesh, p.Instances[0].Material = id, 0
	p.Instances[0].Fade = .4
	if bytes.Equal(clear, draw()) {
		t.Fatal("no pixels faded")
	}
	p.Instances = append(p.Instances, p.Instances[0])
	p.Instances[1].Fade = -.4
	if !bytes.Equal(clear, draw()) {
		t.Fatal("opposite coverage left holes")
	}
	p.Instances = p.Instances[:1]
	p.Instances[0].Fade = 0
	p.Environment.Fog = gfx.VolumetricFog{Density: 1, Color: mgl32.Vec3{1, .03, .02}, Start: 4, Distance: 100}
	fogged := draw()
	i := (17*64 + 28) * 4
	if bytes.Equal(clear, fogged) || !bytes.Equal(clear[i:i+4], fogged[i:i+4]) {
		t.Fatal("fog did not respect foreground depth")
	}
	p.Environment.HalfResolutionAtmosphere = true
	half := draw()
	if bytes.Equal(clear, half) || !bytes.Equal(clear[i:i+4], half[i:i+4]) {
		t.Fatal("half-resolution fog leaked into foreground")
	}
	p.Environment.HalfResolutionAtmosphere = false
	p.Environment.Fog.Start = 0
	if bytes.Equal(draw()[i:i+4], clear[i:i+4]) {
		t.Fatal("foreground did not enter fog")
	}
	p.Environment.Fog = gfx.VolumetricFog{}
	if !bytes.Equal(clear, draw()) {
		t.Fatal("fog persisted after disabling")
	}
	// A cloud above the camera can change the sky even without fog.
	p.Environment.Clouds = gfx.CloudLayer{BaseHeight: 4, Thickness: 40, Density: .5, Coverage: 1}
	cloud := draw()
	if bytes.Equal(clear, cloud) || !bytes.Equal(clear[i:i+4], cloud[i:i+4]) {
		t.Fatal("clouds did not stop at geometry")
	}
	p.Environment.Clouds = gfx.CloudLayer{}
	// A regular built-in material should receive distant haze without a
	// custom sky mesh. Sky pixels must not be fogged a second time.
	profile := HumidAtmosphere(4)
	profile.Apply(&p.Environment, AtmosphereFrame{NoFog: true, NoClouds: true})
	daylight := draw()
	if bytes.Equal(clear[:4], daylight[:4]) {
		t.Fatal("daylight did not draw the sky")
	}
	p.Environment.Daylight.Start = 0
	p.Environment.Daylight.Haze = 2
	hazy := draw()
	if !bytes.Equal(daylight[:4], hazy[:4]) || bytes.Equal(daylight[i:i+4], hazy[i:i+4]) {
		t.Fatal("aerial perspective did not distinguish sky from opaque depth")
	}
	Atmosphere{}.Apply(&p.Environment, AtmosphereFrame{})
	if !bytes.Equal(clear, draw()) {
		t.Fatal("disabled profile left stale sky or haze")
	}
	// Unshadowed smooth fog uses the exact height integral for any step budget.
	p.Environment.Fog = gfx.VolumetricFog{Density: .4, Color: mgl32.Vec3{.07, .24, .8}, BaseHeight: -.1, Falloff: .5, Steps: 1}
	exact := draw()
	p.Environment.Fog.SunShafts = mgl32.Vec3{3, 2, 1}
	p.Environment.Fog.Steps = 48
	if bytes.Equal(exact, clear) || !bytes.Equal(exact, draw()) {
		t.Fatal("height fog depended on the march budget")
	}
	p.Environment.Fog = gfx.VolumetricFog{}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{Wind: gfx.WindBend{Sway: 1}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .6}})
	if err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Material = mat
	still := draw()
	tunnel := gfx.WindTunnel{Start: mgl32.Vec2{-2, -2}, End: mgl32.Vec2{2, -2}, Radius: 1, Speed: 10}
	p.Environment.Wind.Tunnels[0] = tunnel
	if bytes.Equal(still, draw()) {
		t.Fatal("wind tunnel did not move foliage")
	}
	p.Environment.Wind.Tunnels[0].Start[1] = 20
	p.Environment.Wind.Tunnels[0].End[1] = 20
	if !bytes.Equal(still, draw()) {
		t.Fatal("tunnel flowed outside its radius")
	}
	p.Environment.Wind = gfx.Wind{Velocity: mgl32.Vec2{8, 2}, Gust: 1}
	gust := draw()
	p.Environment.Wind.Seconds = 2
	if bytes.Equal(gust, draw()) {
		t.Fatal("gust did not move with time")
	}
	p.Environment.Wind = gfx.Wind{}
	p.Instances[0].Material = 0
	p.Instances = append(p.Instances, p.Instances[0])
	p.Instances[1].Transform = mgl32.Translate3D(-.15, -.35, -1.7)
	off := draw()
	p.Environment.NoAO = false
	p.Environment.AO = gfx.AmbientOcclusion{Strength: 2, Radius: .6, Bias: .02}
	if bytes.Equal(off, draw()) {
		t.Fatal("AO did not shade nearby geometry")
	}
	p.Environment.AO.Bias = 10
	if !bytes.Equal(off, draw()) {
		t.Fatal("AO bias ignored")
	}
	p.Sun.Shadows = true
	p.Environment.Fog = gfx.VolumetricFog{Density: .1, Sun: 1, NoiseScale: .5, Variation: 1}
	p.Sun.ShadowDistance = 32
	plain := draw()
	p.Environment.Fog.SunShafts = mgl32.Vec3{3, 2, 1}
	if bytes.Equal(plain, draw()) {
		t.Fatal("sun shafts had no effect with shadow maps")
	}
	p.Environment.HalfResolutionAtmosphere = true
	p.Instances = nil
	draw()
}

func TestWeatherUniforms(t *testing.T) {
	var zero gpuFrame
	fillWeather(&zero, gfx.Wind{}, gfx.CloudLayer{})
	if zero.WindPhase[3] != 0 || zero.CloudLayer[2] != 0 {
		t.Fatal("inactive weather was enabled")
	}
	w := gfx.Wind{Gust: 2, Seconds: 5}
	w.Tunnels[0] = gfx.WindTunnel{Radius: 9, Speed: 1}
	w.Tunnels[1] = gfx.WindTunnel{Start: mgl32.Vec2{1, 1}, End: mgl32.Vec2{4, 5}, Radius: 2, Speed: 10}
	var f gpuFrame
	fillWeather(&f, w, gfx.CloudLayer{Density: .1, Thickness: 8, Steps: 100, Coverage: 1.5})
	if f.Wind[3] != 1 || f.Wind[2] != 1 || f.WindPhase[3] != 1 || f.WindFlows[0] != (mgl32.Vec4{6, 8, .04, .25}) {
		t.Fatal("bad tunnel packing", f.Wind, f.WindFlows)
	}
	if f.CloudSteps[0] != 48 || f.CloudLayer[3] != 1 || f.CloudFlow[3] != 1800 {
		t.Fatal("cloud defaults or clamps")
	}
}

func TestRidgeField(t *testing.T) {
	r := RidgeField{Scale: 300, Amplitude: 90, Seed: 3}
	var lo, hi float32 = 1e6, -1e6
	for i := -150; i <= 150; i++ {
		x := float64(i) * 16
		y := r.Height(x, 172)
		if y < 0 || y > 110 || y != r.Height((x-256)+256, 172) {
			t.Fatal("unstable ridge", x, y)
		}
		lo, hi = min(lo, y), max(hi, y)
	}
	if hi-lo < 20 {
		t.Fatal("missing terrain variation")
	}
	r.Amplitude = 0
	if r.Height(12, 23) != 0 {
		t.Fatal("could not disable relief")
	}
}

func TestCutoutMips(t *testing.T) {
	tex := &gfx.TextureData{Width: 2, Height: 2, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{
		{1, 2, 3, 255, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, {1, 2, 3, 64},
	}}
	original := bytes.Clone(tex.Mips[0])
	if err := PreserveAlphaCoverage(tex, .39); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, tex.Mips[0]) || !bytes.Equal(tex.Mips[1][:3], []byte{1, 2, 3}) || tex.Mips[1][3] < 100 {
		t.Fatal("missing leaf coverage or damaged RGB")
	}
	tex.Mips[1] = tex.Mips[1][:2]
	if err := PreserveAlphaCoverage(tex, .39); err == nil {
		t.Fatal("accepted malformed mip chain")
	}
}

func TestOceanDetail(t *testing.T) {
	m := oceanDetail()
	if len(m.Mips) != int(gfx.MipCount(m.Width, m.Height)) {
		t.Fatal("missing filtering levels")
	}
	for i, l := range m.Mips {
		if uint64(len(l)) != gfx.LevelBytes(m.Format, m.Width, m.Height, uint32(i)) {
			t.Fatal("bad mip", i)
		}
	}
	last := m.Mips[len(m.Mips)-1]
	for _, v := range last[:2] {
		if v < 122 || v > 133 {
			t.Fatal("biased average wave normal", last)
		}
	}
}

// Switching cameras or scenes must not leave an indoor edge policy on an
// outdoor view. An explicit policy changes no radius, strength or bias.
func TestAOEdgePolicy(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	p := packet(nil, 0)
	for _, edge := range []bool{false, true, false} {
		p.Environment.AO.ClampToEdge = edge
		r.fillCamera(p, mgl32.Ident4(), mgl32.Ident4(), 64, 32, 64, 64)
		want := mgl32.Vec4{.6, 1, .03, 0}
		if edge {
			want[3] = 1
		}
		if r.frame.AoSettings != want {
			t.Fatalf("clamp=%v: got %v want %v", edge, r.frame.AoSettings, want)
		}
	}
}
