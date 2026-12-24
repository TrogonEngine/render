package render

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

// stage draws small scenes on a real device: the software one, or that of
// GOD3_GFX_BACKEND.
type stage struct {
	t    testing.TB
	r    *Renderer
	p    *gfx.FramePacket
	w, h int
}

func newStage(t testing.TB, w, h int, cfg Config) *stage {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	return newStageOnDevice(t, dev, w, h, cfg)
}

func newStageOnDevice(t testing.TB, dev gfx.Device, w, h int, cfg Config) *stage {
	t.Helper()
	cfg.Logger, cfg.ShadowSize, cfg.ProbeSize = quietLogger(), 256, 16
	r, err := New(dev, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = dev.Close() })
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := &gfx.FramePacket{Environment: gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}}
	p.Views = []gfx.View{{Width: uint32(w), Height: uint32(h), View: mgl32.Ident4(),
		Proj: gfx.PerspectiveReverseZ(1, float32(w)/float32(h), .1)}}
	return &stage{t, r, p, w, h}
}

func (s *stage) mesh(m *gfx.MeshData) gfx.MeshID {
	id, err := s.r.CreateMesh(m)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

// unlit is a material that shows its colour as it is.
func (s *stage) unlit(c mgl32.Vec4) gfx.MaterialID {
	id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "unlit", Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: c, Roughness: 1}})
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

// draw renders one settled frame.
func (s *stage) draw() *image.NRGBA {
	s.t.Helper()
	for range 2000 {
		if err := s.r.Render(s.p); err != nil {
			s.t.Fatal(err)
		}
		if !s.r.lastIncomp {
			break
		}
		waitSettled(s.t, s.r.Pipelines())
	}
	return s.read()
}

func (s *stage) read() *image.NRGBA {
	s.t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, s.w, s.h))
	if err := s.r.ReadView(0, img.Pix); err != nil {
		s.t.Fatal(err)
	}
	return img
}

// shown is the 8-bit value of a linear colour after tone mapping.
func shown(c float32) uint8 {
	x := float64(c)
	x = min(max(x*(2.51*x+.03)/(x*(2.43*x+.59)+.14), 0), 1)
	if x <= .0031308 {
		x *= 12.92
	} else {
		x = 1.055*math.Pow(x, 1/2.4) - .055
	}
	return uint8(x*255 + .5)
}

func wantPixel(t testing.TB, what string, img *image.NRGBA, x, y int, want mgl32.Vec3) {
	t.Helper()
	c := img.NRGBAAt(x, y)
	for i, got := range [3]uint8{c.R, c.G, c.B} {
		if d := int(got) - int(shown(want[i])); d < -2 || d > 2 {
			t.Errorf("%s: pixel %d,%d is %v, want channel %d to be %d", what, x, y, c, i, shown(want[i]))
			return
		}
	}
}

// cover integrates the fog's density along a ray by steps.
func cover(f gfx.Fog, eye, dir mgl32.Vec3, dist float64) float32 {
	const n = 20000
	depth, from := 0., float64(f.Start)
	if dist <= from {
		return 0
	}
	for i := range n {
		d := from + (dist-from)*(float64(i)+.5)/n
		y := float64(eye[1]) + float64(dir[1])*d
		depth += float64(f.Density) * math.Exp(-float64(f.Falloff)*(y-float64(f.Height))) * (dist - from) / n
	}
	most := f.MaxOpacity
	if most == 0 {
		most = 1
	}
	return min(float32(1-math.Exp(-depth)), most)
}

func mix3(a, b mgl32.Vec3, t float32) mgl32.Vec3 { return a.Mul(1 - t).Add(b.Mul(t)) }

func TestFog(t *testing.T) {
	const w, h = 32, 32
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	wall := mgl32.Vec3{.8, .1, .1}
	box := s.mesh(solid())
	s.p.Instances = []gfx.Instance{{Mesh: box, Material: s.unlit(wall.Vec4(1)), Color: mgl32.Vec4{1, 1, 1, 1}}}
	if err := s.r.AddParticleShader("plain", plainSurface); err != nil {
		t.Fatal(err)
	}
	s.p.Looks = []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("plain")}, {Shader: gfx.ParticleShaderOf("plain"), Blend: gfx.ParticleAdditive}}
	fogs := map[string]gfx.Fog{
		"even":    {Density: .05},
		"height":  {Density: .08, Falloff: .3, Height: 1},
		"start":   {Density: .1, Falloff: .1, Start: 6},
		"beyond":  {Density: .5, Start: 100},
		"limited": {Density: 2, MaxOpacity: .6},
	}
	for _, pitch := range []float32{0, .5, -.5} {
		look := mgl32.Rotate3DX(pitch).Mul3x1(mgl32.Vec3{0, 0, -1})
		eye := mgl32.Vec3{0, 2, 0}
		s.p.Views[0].View = mgl32.LookAtV(eye, eye.Add(look), mgl32.Vec3{0, 1, 0})
		turn := mgl32.HomogRotate3DX(pitch)
		for name, fog := range fogs {
			fog.Color = mgl32.Vec3{.2, .4, .6}
			s.p.Fog = fog
			const dist = 10
			// A wall of 2 m squarely in view: its centre is on the axis.
			at := eye.Add(look.Mul(dist))
			s.p.Instances[0].Transform = mgl32.Translate3D(at[0], at[1], at[2]).Mul4(turn).Mul4(mgl32.Translate3D(-1, -1, -1)).Mul4(mgl32.Scale3D(2, 2, 1))
			s.p.Billboards = nil
			img := s.draw()
			x, y := w/2, h/2
			// The ray of that pixel's centre, almost the axis.
			p := mgl32.Vec3{.5 / w * 2 / s.p.Views[0].Proj[0], -.5 / h * 2 / s.p.Views[0].Proj[5], -1}.Normalize()
			dir := mgl32.TransformNormal(p, turn)
			want := mix3(wall, fog.Color, cover(fog, eye, dir, dist))
			wantPixel(t, name, img, x, y, want)
			// The background is endless.
			corner := mgl32.Vec3{(1.0/w - 1) / s.p.Views[0].Proj[0], (1 - 1.0/h) / s.p.Views[0].Proj[5], -1}.Normalize()
			dir = mgl32.TransformNormal(corner, turn)
			if fog.Falloff == 0 || dir[1] < -.01 || dir[1] > .01 {
				wantPixel(t, name+" background", img, 0, 0, mix3(mgl32.Vec3{}, fog.Color, cover(fog, eye, dir, 2000)))
			}
			// A particle in front of the wall takes the fog before it, and one
			// that adds light only loses its own.
			near := eye.Add(look.Mul(5))
			s.p.Billboards = []gfx.Billboard{{Position: near, Center: near, HalfSize: mgl32.Vec2{.5, .5}, Color: mgl32.Vec4{.1, .7, .1, 1}, Look: 1}}
			dir = mgl32.TransformNormal(p, turn)
			through := cover(fog, eye, dir, 5)
			wantPixel(t, name+" particle", s.draw(), x, y, mix3(mgl32.Vec3{.1, .7, .1}, fog.Color, through))
			s.p.Billboards[0].Look = 2
			wantPixel(t, name+" light", s.draw(), x, y, want.Add(mgl32.Vec3{.1, .7, .1}.Mul(1-through)))
		}
	}
	// Towards the sun the fog glows.
	s.p.Instances, s.p.Billboards = nil, nil
	s.p.Views[0].View = mgl32.Ident4()
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, 1}, Color: mgl32.Vec3{1, .5, .25}}
	s.p.Fog = gfx.Fog{Density: 1, Sun: .5, Color: mgl32.Vec3{.1, .1, .1}}
	wantPixel(t, "sun", s.draw(), w/2, h/2, mgl32.Vec3{.6, .35, .225})
	// Values that make no sense are no fog.
	nan := float32(math.NaN())
	for _, bad := range []gfx.Fog{{Density: nan}, {Density: -1}, {Density: 1, Height: nan}, {Density: 1, Falloff: float32(math.Inf(1))}} {
		s.p.Fog = bad
		wantPixel(t, "bad fog", s.draw(), w/2, h/2, mgl32.Vec3{})
	}
}

func TestDecals(t *testing.T) {
	sideBySide(t)
	const w, h = 64, 64
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	white := mgl32.Vec4{1, 1, 1, 1}
	floor := mgl32.Vec3{.5, .5, .5}
	box := s.mesh(solid())
	// A 4 m square block seen from straight above, its top at y = 0, and a
	// step of 1 m on its right half.
	s.p.Instances = []gfx.Instance{
		{Mesh: box, Material: s.unlit(floor.Vec4(1)), Color: white, Transform: mgl32.Translate3D(-2, -1, -2).Mul4(mgl32.Scale3D(4, 1, 4))},
		{Mesh: box, Material: s.unlit(floor.Vec4(1)), Color: white, Transform: mgl32.Translate3D(1, 0, -2)},
	}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 10, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.45, 1, .1)
	pixel := func(x, z, y float32) (int, int) {
		c := s.p.Views[0].Proj.Mul4(s.p.Views[0].View).Mul4x1(mgl32.Vec4{x, y, z, 1})
		return int((c[0]/c[3]*.5 + .5) * w), int((.5 - c[1]/c[3]*.5) * h)
	}
	check := func(what string, img *image.NRGBA, x, z, y float32, want mgl32.Vec3) {
		t.Helper()
		px, py := pixel(x, z, y)
		wantPixel(t, what, img, px, py, want)
	}
	// Two texels: red on the left, green on the right, half transparent.
	tex, err := s.r.UploadTexture(&gfx.TextureData{Label: "halves", Width: 2, Height: 2, Format: gfx.FormatRGBA8Unorm,
		Mips: [][]byte{{255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255, 255, 255, 255, 255}}})
	if err != nil {
		t.Fatal(err)
	}
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "decal", Features: []string{"UNLIT"},
		Params: gfx.MaterialParams{BaseColor: white, Roughness: 1}, Textures: gfx.MaterialTextures{BaseColor: tex}})
	if err != nil {
		t.Fatal(err)
	}
	down := mgl32.HomogRotate3DX(-math.Pi / 2) // the projector's -Z points down, its top to -Z
	s.p.Decals = []gfx.Decal{{Transform: down.Mul4(mgl32.Scale3D(2, 2, .5)), Material: mat, Color: mgl32.Vec4{1, 1, 1, .5}}}
	img := s.draw()
	half := func(c mgl32.Vec3) mgl32.Vec3 { return mix3(floor, c, .5) }
	check("top left", img, -.8, -.8, 0, half(mgl32.Vec3{1, 0, 0}))
	check("top right", img, .8, -.8, 0, half(mgl32.Vec3{0, 1, 0}))
	check("bottom left", img, -.8, .8, 0, half(mgl32.Vec3{0, 0, 1}))
	check("outside", img, -1.2, 0, 0, floor)
	check("the step above the box", img, 1.5, -1.5, 1, floor)
	if got := s.r.Stats().Decals; got != (gfx.DecalStats{Drawn: 1}) {
		t.Errorf("stats %+v", got)
	}
	// A mirrored box shows its picture mirrored, and is still drawn.
	s.p.Decals[0].Transform = down.Mul4(mgl32.Scale3D(-2, 2, .5))
	check("mirrored", s.draw(), -.8, -.8, 0, half(mgl32.Vec3{0, 1, 0}))
	// From inside its box too.
	s.p.Decals[0].Transform = down.Mul4(mgl32.Scale3D(2, 2, 40))
	check("from inside", s.draw(), -.8, -.8, 0, half(mgl32.Vec3{1, 0, 0}))

	// The order decides, not the place in the packet.
	plain := func(c mgl32.Vec3, order int32) gfx.Decal {
		return gfx.Decal{Transform: down.Mul4(mgl32.Scale3D(2, 2, .5)), Material: s.unlit(c.Vec4(1)), Color: white, Order: order}
	}
	s.p.Decals = []gfx.Decal{plain(mgl32.Vec3{.9, 0, 0}, 5), plain(mgl32.Vec3{0, .9, 0}, 2), plain(mgl32.Vec3{0, 0, .9}, 5)}
	check("order", s.draw(), 0, .5, 0, mgl32.Vec3{0, 0, .9})

	// A surface turned away fades: at the full angle nothing is left, within
	// three quarters of it everything.
	for _, c := range []struct{ tilt, share float32 }{{0, 1}, {.5, 1}, {.9, (cos(.9) - cos(1)) / (cos(.75) - cos(1))}, {1.1, 0}} {
		d := plain(mgl32.Vec3{.9, 0, 0}, 0)
		d.MaxAngle = 1
		d.Transform = mgl32.HomogRotate3DX(c.tilt).Mul4(down).Mul4(mgl32.Scale3D(2, 2, 2))
		s.p.Decals = []gfx.Decal{d}
		check("tilt", s.draw(), 0, 0, 0, mix3(floor, mgl32.Vec3{.9, 0, 0}, c.share))
	}

	// What cannot be drawn is left out; past the limit the rest is counted.
	bad := plain(mgl32.Vec3{.9, 0, 0}, 0)
	bad.Transform = mgl32.Scale3D(1, 0, 1)
	nan := plain(mgl32.Vec3{.9, 0, 0}, 0)
	nan.Transform[12] = float32(math.NaN())
	gone := plain(mgl32.Vec3{.9, 0, 0}, 0)
	gone.Material = 12345
	far := plain(mgl32.Vec3{.9, 0, 0}, 0)
	far.Transform = mgl32.Translate3D(100, 0, 0).Mul4(far.Transform)
	s.p.Decals = []gfx.Decal{bad, nan, gone, far}
	check("nothing", s.draw(), 0, .5, 0, floor)
	if got := s.r.Stats().Decals; got != (gfx.DecalStats{}) {
		t.Errorf("stats %+v", got)
	}
	s.p.Decals = s.p.Decals[:0]
	last := plain(mgl32.Vec3{.9, 0, 0}, 0)
	for range gfx.MaxDecals + 3 {
		s.p.Decals = append(s.p.Decals, last)
	}
	s.draw()
	if got := s.r.Stats().Decals; got != (gfx.DecalStats{Drawn: gfx.MaxDecals, Overflow: 3}) {
		t.Errorf("stats %+v", got)
	}
}

// solid is a cube from 0 to 1.
func solid() *gfx.MeshData {
	m := testscene.CubeMesh()
	for i := 0; i < len(m.Vertices); i += gfx.MeshVertexFloats {
		for k := range 3 {
			m.Vertices[i+k] = (m.Vertices[i+k] + 1) / 2
		}
	}
	return m
}

// paint is a splash of white with soft edges, 64 by 64.
func paint() []byte {
	out := make([]byte, 0, 64*64*4)
	for y := range 64 {
		for x := range 64 {
			dx, dy := float64(x)-31.5, float64(y)-31.5
			a := math.Atan2(dy, dx)
			edge := 22 + 4*math.Sin(5*a) + 3*math.Sin(11*a+1)
			alpha := min(max((edge-math.Hypot(dx, dy))/2, 0), 1)
			out = append(out, 255, 255, 255, byte(alpha*255))
		}
	}
	return out
}

func cos(x float32) float32 { return float32(math.Cos(float64(x))) }

// A lit decal of the same material as the surface below it takes the same
// light: it cannot be told apart.
func TestDecalLight(t *testing.T) {
	const w, h = 48, 48
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	white := mgl32.Vec4{1, 1, 1, 1}
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "lit", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.6, .5, .3, 1}, Roughness: .5, Metallic: .3}})
	if err != nil {
		t.Fatal(err)
	}
	box := s.mesh(solid())
	s.p.Instances = []gfx.Instance{
		{Mesh: box, Material: mat, Color: white, Transform: mgl32.Translate3D(-3, -1, -3).Mul4(mgl32.Scale3D(6, 1, 6))},
		{Mesh: box, Material: mat, Color: white, Transform: mgl32.Translate3D(-.5, .5, -.5)}, // casts a shadow
	}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.4, -1, -.2}, Color: mgl32.Vec3{1, .9, .8}, Ambient: .2, Shadows: true}
	s.p.Lights = []gfx.Light{{Position: mgl32.Vec3{1.5, 1, 1.5}, Color: mgl32.Vec3{.3, .5, 1}, Intensity: 2, Range: 6, Shadows: true}}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{2, 5, 6}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	before := s.draw()
	s.p.Decals = []gfx.Decal{{Transform: mgl32.HomogRotate3DX(-math.Pi / 2).Mul4(mgl32.Scale3D(5, 5, .2)), Material: mat, Color: white}}
	after := s.draw()
	worst, changed := 0, 0
	for i := range before.Pix {
		d := int(before.Pix[i]) - int(after.Pix[i])
		worst = max(worst, d, -d)
		if d != 0 {
			changed++
		}
	}
	if s.r.Stats().Decals.Drawn != 1 || worst > 6 {
		t.Errorf("the decal differs by up to %d of 255 (%d values)", worst, changed)
	}
}

// A packet without fog, decals or a lens records no extra pass, and one
// with them draws without allocating.
func TestAtmosphereCost(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	labels := func() map[string]bool {
		out := map[string]bool{}
		for _, pass := range r.cmds.Passes {
			out[pass.Label] = true
		}
		return out
	}
	settle(t, r, p)
	extra := []string{"fog", "decals", "exposure", "dof"}
	for _, name := range extra {
		if labels()[name] {
			t.Errorf("a plain packet drew %q", name)
		}
	}
	plain := r.Stats().Device.Memory.Total()
	p.Fog = gfx.Fog{Density: .1}
	p.Decals = []gfx.Decal{{Transform: p.Views[0].View.Inv().Mul4(mgl32.Translate3D(0, 0, -3)), Color: mgl32.Vec4{1, 1, 1, 1}}}
	p.Views[0].Lens = gfx.Lens{AutoExposure: true, Vignette: .5, Grain: .1, FStop: 2, FocusDistance: 3}
	settle(t, r, p)
	for _, name := range extra {
		if !labels()[name] {
			t.Errorf("%q was not drawn", name)
		}
	}
	if r.Stats().Pipelines.InFrame != 0 {
		t.Error("a pipeline was built inside a frame")
	}
	if r.Stats().Device.Memory.Total() <= plain {
		t.Error("the lens has no targets")
	}
	if a := testing.AllocsPerRun(50, func() {
		if err := r.Render(p); err != nil {
			panic(err)
		}
	}); a != 0 {
		t.Error("allocations", a)
	}
}

// The pictures of the README: the test scene with each effect off and on.
func TestAtmospherePictures(t *testing.T) {
	dir := os.Getenv("TROGON_ATMOSPHERE_OUT")
	if dir == "" {
		t.Skip("TROGON_ATMOSPHERE_OUT is not set")
	}
	s := newStage(t, 960, 540, Config{AntiAliasing: AAAuto})
	if err := s.r.SetPreset("High"); err != nil {
		t.Fatal(err)
	}
	m, err := testscene.Upload(s.r)
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = testscene.AppendInstances(nil, m)
	s.p.Environment = gfx.Environment{Sky: gfx.Sky{Zenith: mgl32.Vec3{.12, .25, .6}, Horizon: mgl32.Vec3{.7, .75, .8}, Ground: mgl32.Vec3{.2, .18, .15}}}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.5, -.6, .6}, Color: mgl32.Vec3{2.2, 1.8, 1.3}, Shadows: true}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{4.5, 2.2, 8}, mgl32.Vec3{0, .6, 0}, mgl32.Vec3{0, 1, 0})
	save := func(name string) {
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, s.draw()); err != nil {
			t.Fatal(err)
		}
	}
	save("plain")
	s.p.Fog = gfx.Fog{Color: mgl32.Vec3{.45, .52, .6}, Density: .12, Falloff: .6, Sun: .5}
	save("fog")
	s.p.Fog = gfx.Fog{}
	tex, err := s.r.UploadTexture(&gfx.TextureData{Label: "paint", Width: 64, Height: 64, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{paint()}})
	if err != nil {
		t.Fatal(err)
	}
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "paint", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .35}, Textures: gfx.MaterialTextures{BaseColor: tex}})
	if err != nil {
		t.Fatal(err)
	}
	for i, at := range []mgl32.Vec3{{2.5, .5, 3.2}, {-1.5, .5, 4}, {0, .5, 1}} {
		s.p.Decals = append(s.p.Decals, gfx.Decal{Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.HomogRotate3DY(float32(i))).
			Mul4(mgl32.HomogRotate3DX(-1.2)).Mul4(mgl32.Scale3D(2.2, 2.2, 3)), Material: mat, Color: [3]mgl32.Vec4{{.9, .2, .1, 1}, {.1, .5, .9, 1}, {.9, .7, .1, 1}}[i]})
	}
	save("decals")
	s.p.Decals = nil
	s.p.Views[0].Lens = gfx.Lens{FStop: .6, FocusDistance: 6.5}
	save("focus")
	s.p.Views[0].Lens = gfx.Lens{Vignette: .8, Grain: .4}
	save("vignette-grain")
	s.p.Sun.Color = s.p.Sun.Color.Mul(.03)
	s.p.Environment.Intensity = .03
	s.p.Views[0].Lens = gfx.Lens{}
	save("night")
	s.p.Views[0].Lens = gfx.Lens{AutoExposure: true}
	save("night-exposed")
}
