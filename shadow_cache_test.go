package render

import (
	"bytes"
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func shadowScene(t testing.TB, r *Renderer, n int) *gfx.FramePacket {
	t.Helper()
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, n)
	p.Sun.Shadows = true
	p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 2, -3}, Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 10, Range: 50, Shadows: true}}
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i%64)-32, 0, -float32(i/64)-2)
	}
	return p
}

func TestShadowCacheLayers(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{Cascades: 2, GPUShadowCulling: true})
	defer closeAll(t, r, d)
	p := shadowScene(t, r, 512)
	draw := func(rendered, reused int) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		passes := 0
		for _, pass := range d.LastSubmit().Passes {
			if pass.Depth.Target == r.shared.shadowMap {
				passes++
			}
		}
		if stats := r.ShadowCacheStats(); stats != (ShadowCacheStats{rendered, reused}) || passes != rendered || int(r.GPUShadowStats().Layers) != rendered {
			t.Fatalf("%d passes, %+v %+v", passes, stats, r.GPUShadowStats())
		}
	}
	draw(3, 0)
	draw(0, 3)
	p.Lights[0].Intensity++
	draw(0, 3)
	p.Lights[0].Position[0]++
	draw(1, 2)
	p.Sun.Direction = mgl32.Vec3{1, -1, 0}
	draw(2, 1)
	// This distant caster intersects only the outer cascade.
	p.Instances[1].Transform[12]++
	draw(1, 2)
	draw(0, 3)
	other, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Instances {
		p.Instances[i].Mesh = other
	}
	draw(3, 0)
	// Both views share a single atlas. A second camera changes only the
	// cascades. The next frame has to replace that camera's cascades.
	p.Views = append(p.Views, p.Views[0])
	p.Views[1].View = mgl32.Translate3D(8, 0, 0)
	draw(2, 4)
	draw(4, 2)
}

func TestShadowCacheRetry(t *testing.T) {
	r, d := iblRenderer(t, 16)
	p := shadowScene(t, r, 1)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Transform[12]++
	d.failSubmit = true
	if err := r.Render(p); !errors.Is(err, errIBL) {
		t.Fatal(err)
	}
	d.failSubmit = false
	if err := r.Render(p); err != nil || r.ShadowCacheStats().Rendered != r.cascades()+1 {
		t.Fatal(err, r.ShadowCacheStats())
	}
}

func TestShadowCacheCapture(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{Cascades: 2})
	defer closeAll(t, r, d)
	p := shadowScene(t, r, 1)
	pr, err := r.CreateProbe("room")
	if err != nil {
		t.Fatal(err)
	}
	p.Probes = []gfx.ProbePlacement{{Probe: pr, BoxMin: mgl32.Vec3{-1, -1, -1}, BoxMax: mgl32.Vec3{1, 1, 1}}}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if err := r.CaptureProbe(pr); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(p); err != nil || r.ShadowCacheStats() != (ShadowCacheStats{1, 2}) {
		t.Fatal(err, r.ShadowCacheStats())
	}
}

func TestShadowCacheMutableCasters(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{Cascades: 1})
	defer closeAll(t, r, d)
	p := shadowScene(t, r, 1)
	for _, kind := range []string{"wind", "mask", "dynamic"} {
		mat := defaultMaterialDesc()
		m := cube()
		switch kind {
		case "wind":
			mat.Wind.Sway = .1
		case "mask":
			mat.Alpha = gfx.AlphaMask
		}
		var err error
		if p.Instances[0].Mesh, err = r.createMesh(m, kind != "dynamic"); err != nil {
			t.Fatal(err)
		}
		if p.Instances[0].Material, err = r.CreateMaterial(&mat); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := r.Render(p); err != nil || r.ShadowCacheStats().Rendered != 2 {
				t.Fatal(kind, err, r.ShadowCacheStats())
			}
		}
	}
}

func TestShadowCachePixels(t *testing.T) {
	r, p := indoorCorner(t, 128, 64)
	p.Sun.Shadows = true
	p.Sun.Direction = mgl32.Vec3{.4, -1, -.5}
	p.Sun.ShadowDistance = 6
	p.Sun.Ambient = .05
	p.Environment.NoAO = true
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: m, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(-.5, .1, -1)})
	draw := func() []byte {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		img := make([]byte, 128*64*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	for range 2 {
		r.cfg.NoShadowCache = false
		fresh := draw()
		if !bytes.Equal(fresh, draw()) || r.ShadowCacheStats().Reused != r.cascades() {
			t.Fatal("cache mismatch", r.ShadowCacheStats())
		}
		r.cfg.NoShadowCache = true
		if !bytes.Equal(fresh, draw()) || r.ShadowCacheStats().Rendered != r.cascades() {
			t.Fatal("uncached mismatch", r.ShadowCacheStats())
		}
		p.Instances[1].Transform[12] += .3
	}
}

func BenchmarkShadowCache(b *testing.B) {
	for _, mode := range []string{"redraw", "reuse"} {
		b.Run(mode, func(b *testing.B) {
			r, d := newRenderer(b, null.Config{}, Config{NoShadowCache: mode == "redraw"})
			defer closeAll(b, r, d)
			p := shadowScene(b, r, 4096)
			for range 3 {
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(r.ShadowCacheStats().Rendered), "layers/frame")
		})
	}
}

// The mesh, instance and descriptor offsets stay fixed across animation.
// Only the matrices and packed weights distinguish the changed poses.
func posedShadowScene(t testing.TB, r *Renderer, n int) *gfx.FramePacket {
	t.Helper()
	m := many(1)
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i] = gfx.Influence{Joints: [4]uint16{1}, Weights: [4]float32{1}}
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, n)
	p.Sun.Shadows = true
	for i := range p.Instances {
		at, joints := p.AddPalette(2)
		joints[0], joints[1] = mgl32.Ident4(), mgl32.Ident4()
		p.Instances[i].Palette = at
		p.Instances[i].Morphs = p.AddMorphs([]float32{.25})
		p.Instances[i].Transform = mgl32.Translate3D(float32(i%64)-32, 0, -float32(i/64)-2)
	}
	return p
}

func TestShadowCachePoses(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{Cascades: 2, GPUShadowCulling: true})
	defer closeAll(t, r, d)
	p := posedShadowScene(t, r, 259)
	mat := defaultMaterialDesc()
	mat.NoCastShadows = true
	id, err := r.CreateMaterial(&mat)
	if err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Material = id
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	draw := func(rendered int) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		want := ShadowCacheStats{Rendered: rendered, Reused: 2 - rendered}
		if r.ShadowCacheStats() != want || int(r.GPUShadowStats().Layers) != want.Rendered {
			t.Fatalf("shadow maps %+v, GPU %+v, want %+v", r.ShadowCacheStats(), r.GPUShadowStats(), want)
		}
	}
	draw(2)
	draw(0)
	// A separate character which does not cast should not disturb the atlas.
	p.Joints[1][12]++
	p.Morphs[0].Weight = .75
	draw(0)
	p.Joints[257][12]++
	draw(1)
	draw(0)
	p.Morphs[128].Weight = -.25
	draw(1)
	draw(0)
	// Aliasing and restoring a palette or a range must also refresh the maps.
	p.Instances[128].Palette = p.Instances[127].Palette
	draw(1)
	p.Joints[257][12]++
	draw(0)
	p.Instances[128].Palette = 129
	draw(1)
	// Sharing a morph record shifts the following packed offsets too.
	p.Instances[128].Morphs = p.Instances[127].Morphs
	draw(2)
	draw(0)
	if n := testing.AllocsPerRun(20, func() {
		if err := r.Render(p); err != nil {
			panic(err)
		}
	}); n != 0 {
		t.Errorf("warm pose allocations %v", n)
	}
}

func TestShadowCachePoseRetry(t *testing.T) {
	r, d := iblRenderer(t, 16)
	p := posedShadowScene(t, r, 1)
	draw := func(fresh bool) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if (r.ShadowCacheStats().Rendered == r.cascades()) != fresh {
			t.Fatal(fresh, r.ShadowCacheStats())
		}
	}
	draw(true)
	draw(false)
	p.Joints[1][12]++
	d.failSubmit = true
	if err := r.Render(p); !errors.Is(err, errIBL) {
		t.Fatal(err)
	}
	d.failSubmit = false
	draw(true)
	draw(false)
	p.Morphs[0].Weight = -.25
	mirror := &animationMirror{Device: r.dev, r: r, fail: r.morphs.buf, buffers: make(map[gfx.BufferID][]byte)}
	r.dev = mirror
	if err := r.Render(p); !errors.Is(err, errSpanWrite) {
		t.Fatal(err)
	}
	mirror.fail = 0
	draw(true)
	draw(false)
	for _, name := range []string{shadowShader + ".skin", shadowShader + ".morph", shadowMask + ".skin.morph"} {
		r.shadowCache.customShader = false
		r.shadowCache.reloaded(name)
		if !r.shadowCache.customShader {
			t.Fatal("untracked shader reload", name)
		}
	}
	draw(true)
	draw(true)
}

func TestShadowCachePosePixels(t *testing.T) {
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff})
	p := s.p
	p.Sun = gfx.DirectionalLight{Color: mgl32.Vec3{1, 1, 1}, Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true, ShadowDistance: 12}
	wall := s.mesh(testscene.CubeMesh())
	caster := testscene.CubeMesh()
	caster.Skin = make([]gfx.Influence, len(caster.Vertices)/caster.Format.Floats())
	var shape gfx.MorphTarget
	for i := range caster.Skin {
		caster.Skin[i].Weights[0] = 1
		shape.Vertices = append(shape.Vertices, uint32(i))
		shape.Position = append(shape.Position, [3]float32{-5, 0, 0})
	}
	caster.Morphs = []gfx.MorphTarget{shape}
	pal, joints := p.AddPalette(1)
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{
		{Mesh: wall, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, .1)), Color: white},
		{Mesh: s.mesh(caster), Transform: mgl32.Translate3D(-2.9, 0, -3), Palette: pal, Morphs: p.AddMorphs([]float32{.05}), Color: white},
	}
	if err := s.r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	draw := func(x, w float32, rendered int) uint8 {
		t.Helper()
		joints[0] = mgl32.Translate3D(x, 0, 0)
		p.Morphs[0].Weight = w
		img := s.draw()
		if s.r.ShadowCacheStats().Rendered != rendered {
			t.Fatal("pose edit missed", s.r.ShadowCacheStats())
		}
		if !bytes.Equal(img.Pix, s.draw().Pix) || s.r.ShadowCacheStats().Reused != s.r.cascades() {
			t.Fatal("pose did not reuse matching shadows", s.r.ShadowCacheStats())
		}
		return img.NRGBAAt(32, 32).R
	}
	dark, lit, again, moved := draw(0, .05, 3), draw(-5, .05, 2), draw(0, .05, 2), draw(0, 1, 3)
	if int(lit)-int(dark) < 100 || again != dark || moved != lit {
		t.Fatalf("center pixel %d -> %d -> %d -> %d", dark, lit, again, moved)
	}
}

func BenchmarkShadowCachePoses(b *testing.B) {
	for _, mode := range []string{"redraw", "reuse", "one-edit"} {
		b.Run(mode, func(b *testing.B) {
			r, d := newRenderer(b, null.Config{}, Config{NoShadowCache: mode == "redraw", ShadowSize: 64, ProbeSize: 16})
			defer closeAll(b, r, d)
			p := posedShadowScene(b, r, 4096)
			for range 3 {
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if mode == "one-edit" {
					p.Joints[1][12] = 1 - p.Joints[1][12]
				}
				if err := r.Render(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(r.ShadowCacheStats().Rendered), "layers/frame")
		})
	}
}
