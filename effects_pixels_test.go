package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// softwareView draws p's view 0, w by h, twice on the software renderer r
// and reads it back.
func softwareView(t *testing.T, r *Renderer, p *gfx.FramePacket) func(x, y int) [3]byte {
	t.Helper()
	w, h := int(p.Views[0].Width), int(p.Views[0].Height)
	pix := make([]byte, w*h*4)
	for range 2 {
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		waitSettled(t, r.Pipelines()) // the soft copy compiles on first use
	}
	if err := r.ReadView(0, pix); err != nil {
		t.Fatal(err)
	}
	return func(x, y int) [3]byte { return [3]byte(pix[(y*w+x)*4:]) }
}

func effectsRenderer(t *testing.T) *Renderer {
	t.Helper()
	r := cloudRenderer(t)
	if err := r.SetAntiAliasing(AAOff); err != nil {
		t.Fatal(err)
	}
	return r
}

// dominant names the strongest channel of a pixel, or w when all three are
// bright and close.
func dominant(c [3]byte) byte {
	lo, hi := min(c[0], c[1], c[2]), max(c[0], c[1], c[2])
	switch {
	case hi < 60:
		return '0'
	case int(lo)*10 > int(hi)*7:
		return 'w'
	case hi == c[0]:
		return 'r'
	case hi == c[1]:
		return 'g'
	}
	return 'b'
}

// A textured look shows its atlas's frames: picked by age over the life, by
// seconds at a rate, looped or held on the last, cross-faded, and by seed.
func TestParticleAtlasFrames(t *testing.T) {
	r := effectsRenderer(t)
	tex, err := r.UploadTexture(atlasTexture())
	if err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	v := &p.Views[0]
	v.Width, v.Height = 32, 32
	v.View, v.Proj = mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 1, .1)
	p.Environment = gfx.Environment{NoBloom: true}
	p.Sun = gfx.DirectionalLight{}
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2}, HalfSize: mgl32.Vec2{1.5, 1.5}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: 1}}
	look := gfx.ParticleLook{Texture: tex, Atlas: [2]uint16{2, 2}}
	for _, c := range []struct {
		name               string
		book               gfx.Flipbook
		age, seconds, seed float32
		want               byte
	}{
		{"first frame", gfx.Flipbook{}, 0, 0, 0, 'r'},
		{"over the life", gfx.Flipbook{}, .3, 0, 0, 'g'},
		{"over the life, third", gfx.Flipbook{}, .6, 0, 0, 'b'},
		{"over the life, last", gfx.Flipbook{}, .99, 0, 0, 'w'},
		{"two frames over the life", gfx.Flipbook{Frames: 2}, .99, 0, 0, 'g'},
		{"by rate", gfx.Flipbook{Rate: 2}, 0, 1.1, 0, 'b'},
		{"by rate, held", gfx.Flipbook{Rate: 2}, 0, 2.6, 0, 'w'},
		{"by rate, looped", gfx.Flipbook{Rate: 2, Loop: true}, 0, 2.6, 0, 'g'},
		{"random start", gfx.Flipbook{Random: true}, 0, 0, .55, 'b'},
		{"blended halfway", gfx.Flipbook{Rate: 1, Blend: true}, 0, .5, 0, 'y'},
	} {
		l := look
		l.Flipbook = c.book
		p.Looks = []gfx.ParticleLook{l}
		q := &p.Billboards[0]
		q.Age, q.Seconds, q.Seed = c.age, c.seconds, c.seed
		px := softwareView(t, r, p)(16, 16)
		got := dominant(px)
		if c.want == 'y' {
			if px[0] < 60 || px[1] < 60 || px[2] > px[0]/3 {
				t.Errorf("%s: %v, want red and green", c.name, px)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s: %v is %c, want %c", c.name, px, got, c.want)
		}
	}
	// A destroyed texture draws as none: the built-in disc, white.
	if err := r.DestroyTexture(tex); err != nil {
		t.Fatal(err)
	}
	p.Looks[0].Flipbook = gfx.Flipbook{}
	if c := softwareView(t, r, p)(16, 16); dominant(c) != 'w' {
		t.Errorf("without its texture: %v", c)
	}
}

// A soft particle fades out near the wall behind it, and not far from it.
func TestSoftParticles(t *testing.T) {
	r := effectsRenderer(t)
	wall, err := r.CreateMesh(&gfx.MeshData{Label: "wall", Vertices: []float32{
		-5, -5, -3, 0, 0, 1, 5, -5, -3, 0, 0, 1, 5, 5, -3, 0, 0, 1, -5, 5, -3, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{wall}, 1)
	p.Instances[0].Transform = mgl32.Ident4()
	v := &p.Views[0]
	v.Width, v.Height = 32, 32
	v.View, v.Proj = mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 1, .1)
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true}
	p.Sun = gfx.DirectionalLight{} // the wall is black
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2.9}, HalfSize: mgl32.Vec2{2, 2}, Color: mgl32.Vec4{1, 0, 0, 1}, Look: 1}}
	red := func(look gfx.ParticleLook, z float32) int {
		t.Helper()
		p.Looks = []gfx.ParticleLook{look}
		p.Billboards[0].Position[2] = z
		return int(softwareView(t, r, p)(16, 16)[0])
	}
	hard, near, far := red(gfx.ParticleLook{}, -2.9), red(gfx.ParticleLook{Soft: 1}, -2.9), red(gfx.ParticleLook{Soft: 1}, -1.5)
	if hard < 200 || near > hard/2 || far < hard-10 {
		t.Errorf("hard %d, soft 10 cm from the wall %d, soft 1.5 m from it %d", hard, near, far)
	}
	// Premultiplied and additive particles fade too.
	for _, b := range []gfx.ParticleBlend{gfx.ParticleAdditive, gfx.ParticlePremultiplied} {
		if c := red(gfx.ParticleLook{Soft: 1, Blend: b}, -2.9); c > hard/2 {
			t.Errorf("blend %d near the wall: %d", b, c)
		}
	}
}

// areaScene is a white floor seen from 6 m above, its centre in the middle
// of a 64 by 64 view, +X to the right and +Z down, lit by one light.
func areaScene(t *testing.T, r *Renderer, l gfx.Light) func(x, y int) [3]byte {
	t.Helper()
	floor, err := r.CreateMesh(floorMesh())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{floor}, 1)
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, 2)
	v := &p.Views[0]
	v.Width, v.Height = 64, 64
	v.Proj = gfx.PerspectiveReverseZ(1.2, 1, .1)
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 6, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true}
	p.Sun = gfx.DirectionalLight{}
	p.Lights = []gfx.Light{l}
	return softwareView(t, r, p)
}

func luma(c [3]byte) int { return int(c[0]) + int(c[1]) + int(c[2]) }

// A rectangle light over a floor lights it brightest below it, in its own
// shape, and only on its front unless it is two-sided; a disc lights it
// too, and an area light past its range nothing.
func TestAreaLights(t *testing.T) {
	r := effectsRenderer(t)
	down := gfx.Light{Type: gfx.LightRect, Position: mgl32.Vec3{0, .6, 0}, Direction: mgl32.Vec3{0, -1, 0},
		Color: mgl32.Vec3{1, 1, 1}, Intensity: .5, Range: 10, Width: 3, Height: .3}
	at := areaScene(t, r, down)
	// 32, 32 is the centre; 10 pixels are about 1.4 m.
	centre, side, ahead, far := luma(at(32, 32)), luma(at(42, 32)), luma(at(32, 42)), luma(at(32, 60))
	if centre < 150 || centre <= side || centre <= ahead || far > ahead {
		t.Errorf("centre %d, 1.4 m along the light %d, across it %d, far %d", centre, side, ahead, far)
	}
	if side < ahead+40 {
		t.Errorf("a long light along X: along it %d, across it %d", side, ahead)
	}
	turned := down
	turned.Up = mgl32.Vec3{1, 0, 0}
	at = areaScene(t, r, turned)
	if s, a := luma(at(42, 32)), luma(at(32, 42)); a < s+40 {
		t.Errorf("turned along Z: across %d, along %d", s, a)
	}
	// Facing up, a one-sided light leaves the floor dark; a two-sided one
	// lights it as it did facing down.
	up := down
	up.Direction = mgl32.Vec3{0, 1, 0}
	if c := luma(areaScene(t, r, up)(32, 32)); c > 10 {
		t.Errorf("one-sided light facing away: %d", c)
	}
	up.TwoSided = true
	if c := luma(areaScene(t, r, up)(32, 32)); c < centre-30 || c > centre+30 {
		t.Errorf("two-sided light facing away: %d, facing the floor %d", c, centre)
	}
	disc := down
	disc.Type, disc.Width = gfx.LightDisc, 1
	at = areaScene(t, r, disc)
	if c, s, a := luma(at(32, 32)), luma(at(42, 32)), luma(at(32, 42)); c < 100 || s < a-20 || s > a+20 {
		t.Errorf("disc: centre %d, along X %d, along Z %d", c, s, a)
	}
	short := down
	short.Range = .3
	if c := luma(areaScene(t, r, short)(32, 32)); c > 10 {
		t.Errorf("out of range: %d", c)
	}
}

// Area lights are binned by their extent: a wide light reaches clusters
// its centre's range alone would not.
func TestAreaLightClusters(t *testing.T) {
	view := mgl32.LookAtV(mgl32.Vec3{0, 3, 6}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	proj := gfx.PerspectiveReverseZ(1, 16.0/9, 0.1)
	count := func(l gfx.Light) int {
		var lb lightBuffers
		lb.reset()
		lb.setView(view, proj)
		lb.add(&l, -1, lightSpan(&l, view, proj, .1))
		return lb.bins[0].hitCount()
	}
	point := gfx.Light{Position: mgl32.Vec3{0, 1, 0}, Range: 1, Intensity: 1, Color: mgl32.Vec3{1, 1, 1}}
	wide := point
	wide.Type, wide.Width, wide.Height, wide.Direction, wide.TwoSided = gfx.LightRect, 6, .5, mgl32.Vec3{0, -1, 0}, true
	oneSided := wide
	oneSided.TwoSided = false
	p, w, o := count(point), count(wide), count(oneSided)
	if w <= p || o >= w || o == 0 {
		t.Errorf("clusters: point %d, wide two-sided %d, one-sided %d", p, w, o)
	}
	if lightReach(&wide) < 3 {
		t.Errorf("reach %v", lightReach(&wide))
	}
}

// Textured, soft and flipbook particles and area lights draw without
// allocating, after their first frame.
func TestEffectsFrameAllocations(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{LightImages: []*LightImage{{Size: 16, FPS: 30, Smooth: true, Frames: [][]float32{flat(16, 1, 0, 0), flat(16, 0, 1, 0)}}}})
	defer closeAll(t, r, dev)
	floor, err := r.CreateMesh(floorMesh())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	for _, variant := range append([]string{"light-extras"}, effectsVariants...) {
		prepareEffectsVariant(t, r, variant)
		p := effectsScene(floor, 500, 16, variant)
		waitSettled(t, r.Pipelines())
		for range 3 {
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			waitSettled(t, r.Pipelines())
		}
		if a := testing.AllocsPerRun(20, func() {
			for i := range p.Billboards {
				p.Billboards[i].Age = min(p.Billboards[i].Age+.01, .99)
			}
			if err := r.Render(p); err != nil {
				panic(err)
			}
		}); a != 0 {
			t.Errorf("%s: %v allocations per frame", variant, a)
		}
	}
	delete(effectsTexture, r)
}
