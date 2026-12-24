package render

import (
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// monitorStage is a screen that fills the view and shows what a camera
// sees of a floor somewhere else.
func monitorStage(t *testing.T) (s *lightStage, floor *gfx.Instance, screen gfx.TextureID) {
	t.Helper()
	s = pictured(t)
	screen, err := s.r.CreateViewTexture("screen", 32, 32)
	if err != nil {
		t.Fatal(err)
	}
	d := gfx.MaterialDesc{Label: "screen", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: mgl32.Vec3{1, 1, 1}}}
	d.Textures.Emissive = screen
	mat, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .3}
	s.add(0, 0, 0, 8, 8).Material = mat
	floor = s.add(100, 0, 0, 8, 8)
	floor.Color = mgl32.Vec4{1, 0, 0, 1}
	s.p.Views = append(s.p.Views, gfx.View{Target: gfx.TargetTexture, Texture: screen, Proj: gfx.PerspectiveReverseZ(1, 1, .1),
		View: mgl32.LookAtV(mgl32.Vec3{100, 6, 0}, mgl32.Vec3{100, 0, 0}, mgl32.Vec3{0, 0, -1})})
	return s, floor, screen
}

func red(c [3]byte) bool   { return int(c[0]) > int(c[1])+60 && int(c[0]) > int(c[2])+60 }
func green(c [3]byte) bool { return int(c[1]) > int(c[0])+60 && int(c[1]) > int(c[2])+60 }

// pictured is newLightStage with a plate that has texture coordinates, u to
// the right and v down.
func pictured(t *testing.T, images ...*LightImage) *lightStage {
	t.Helper()
	s := newLightStage(t, false)
	if len(images) > 0 {
		s = pictureStage(t, images...)
	}
	id, err := s.r.CreateMesh(&gfx.MeshData{Label: "picture", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}, Vertices: []float32{
		-.5, 0, .5, 0, 1, 0, 0, 1, 1, 0, 0, 1,
		.5, 0, .5, 0, 1, 0, 1, 1, 1, 0, 0, 1,
		.5, 0, -.5, 0, 1, 0, 1, 0, 1, 0, 0, 1,
		-.5, 0, -.5, 0, 1, 0, 0, 0, 1, 0, 0, 1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.plate = id
	return s
}

// one draws a single frame.
func (s *lightStage) one(t *testing.T) [3]byte {
	t.Helper()
	s.p.Frame++
	if err := s.r.Render(s.p); err != nil {
		t.Fatal(err)
	}
	pix := make([]byte, 64*64*4)
	if err := s.r.ReadView(0, pix); err != nil {
		t.Fatal(err)
	}
	return [3]byte(pix[(32*64+32)*4:])
}

// A screen shows its camera's picture of the same frame, though the camera
// comes later in the packet.
func TestViewTexture(t *testing.T) {
	s, floor, _ := monitorStage(t)
	if c := s.draw(t)(32, 32); !red(c) {
		t.Fatalf("the screen shows %v, want the red floor", c)
	}
	floor.Color = mgl32.Vec4{0, 1, 0, 1}
	if c := s.one(t); !green(c) {
		t.Fatalf("one frame after the floor turned green, the screen shows %v", c)
	}
	// A camera of another size, and one that gives none.
	for _, size := range [][2]uint32{{80, 24}, {0, 0}} {
		s.p.Views[1].Width, s.p.Views[1].Height = size[0], size[1]
		if c := s.draw(t)(32, 32); !green(c) {
			t.Errorf("a camera of size %v shows %v", size, c)
		}
	}
	if s.r.stats.SkippedViews != 0 {
		t.Errorf("%d views were skipped", s.r.stats.SkippedViews)
	}
}

func TestViewTextureInterval(t *testing.T) {
	s, floor, _ := monitorStage(t)
	s.draw(t)
	s.p.Elapsed, s.p.Views[1].Interval = .1, .25
	s.one(t)
	drawn := 0
	for range 10 {
		if floor.Color[0] = 1 - floor.Color[0]; floor.Color[0] == 0 {
			floor.Color[1] = 1
		} else {
			floor.Color[1] = 0
		}
		was := s.r.views[1].frames
		c := s.one(t)
		if s.r.views[1].frames != was {
			drawn++
			if red(c) != (floor.Color[0] == 1) || red(c) == green(c) {
				t.Errorf("a new picture shows %v of a floor of %v", c, floor.Color)
			}
		}
	}
	if drawn != 4 {
		t.Errorf("a second at four pictures a second drew %d", drawn)
	}
	// A still scene is not finished while a picture is due.
	if s.r.portals.waits(1) == s.r.reusableOutputs(s.p) {
		t.Error("a camera that waits for its turn counts as drawn")
	}
}

func TestViewTextureWhenSeen(t *testing.T) {
	s, floor, screen := monitorStage(t)
	s.p.Views[1].WhenSeen = true
	s.draw(t)
	at := &s.p.Instances[0]
	home := at.Transform
	at.Transform = mgl32.Translate3D(0, 50, 0).Mul4(home)
	was := s.r.views[1].frames
	if s.one(t); s.r.views[1].frames != was {
		t.Error("the camera of a screen out of sight still draws")
	}
	floor.Color, at.Transform = mgl32.Vec4{0, 1, 0, 1}, home
	s.p.Views[1].Interval = 1e6
	if c := s.one(t); !green(c) {
		t.Errorf("a screen that comes into sight shows %v, an old picture", c)
	}
	// Only the camera itself sees the screen: that does not count.
	at.Transform = mgl32.Translate3D(100, .1, 0).Mul4(mgl32.Scale3D(3, 1, 3))
	s.p.Views[1].Interval = 0
	was = s.r.views[1].frames
	if s.one(t); s.r.views[1].frames != was {
		t.Error("a camera keeps itself awake")
	}
	s.p.Views[1].WhenSeen = false
	s.draw(t) // it may see its own screen
	if err := s.r.DestroyTexture(screen); err != nil {
		t.Fatal(err)
	}
	if len(s.r.live.list) != 0 {
		t.Error("a destroyed texture stays")
	}
	skipped := s.r.stats.SkippedViews
	if s.one(t); s.r.stats.SkippedViews != skipped+1 {
		t.Error("a camera without a texture is not skipped")
	}
}

// A camera in front of its own screen sees the picture of the frame before,
// so the screens in the screen fill in one per frame.
func TestViewTextureSeesItself(t *testing.T) {
	s, floor, screen := monitorStage(t)
	mat := s.p.Instances[0].Material
	inner := s.add(100, .2, 0, 3.3, 3.3) // half the picture's side
	inner.Material = mat
	s.p.Views[0] = gfx.View{Width: 64, Height: 64, Proj: s.p.Views[1].Proj, View: s.p.Views[1].View}
	floor = &s.p.Instances[1]
	floor.Color = mgl32.Vec4{0, 1, 0, 1}
	s.draw(t)
	floor.Color = mgl32.Vec4{1, 0, 0, 1}
	// At 10 the floor itself, at 22 the floor in the screen, at 27 the
	// floor in the screen in the screen.
	for frame, want := range [][3]bool{{true, true, false}, {true, true, true}} {
		s.one(t)
		pix := make([]byte, 64*64*4)
		if err := s.r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		for i, x := range []int{8, 20, 26} {
			if c := [3]byte(pix[(32*64+x)*4:]); red(c) != want[i] {
				t.Errorf("frame %d: screen %d deep shows %v, want red %t", frame, i, c, want[i])
			}
		}
	}
	_ = screen
}

// A program writes a picture, and the levels follow it.
func TestDynamicTexture(t *testing.T) {
	s := pictured(t)
	id, err := s.r.CreateDynamicTexture("video", 33, 20)
	if err != nil {
		t.Fatal(err)
	}
	d := gfx.MaterialDesc{Label: "video", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: mgl32.Vec3{1, 1, 1}}}
	d.Textures.Emissive = id
	mat, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	s.p.Sun.Ambient = .3
	s.add(0, 0, 0, 8, 8).Material = mat
	if c := s.draw(t)(32, 32); c != ([3]byte{}) {
		t.Errorf("an empty texture shows %v", c)
	}
	fill := func(at func(x, y int) [3]byte) []byte {
		px := make([]byte, 0, 33*20*4)
		for y := range 20 {
			for x := range 33 {
				c := at(x, y)
				px = append(px, c[0], c[1], c[2], 255)
			}
		}
		return px
	}
	if err := s.r.WriteDynamicTexture(id, fill(func(x, y int) [3]byte {
		if x < 16 {
			return [3]byte{255, 0, 0}
		}
		return [3]byte{0, 255, 0}
	})); err != nil {
		t.Fatal(err)
	}
	near := s.draw(t)
	if l, r := near(16, 32), near(48, 32); !red(l) || !green(r) {
		t.Errorf("left %v, right %v, want red and green", l, r)
	}
	// A checkerboard seen from afar is grey only if the levels exist.
	if err := s.r.WriteDynamicTexture(id, fill(func(x, y int) [3]byte {
		v := byte(255 * ((x + y) % 2))
		return [3]byte{v, v, v}
	})); err != nil {
		t.Fatal(err)
	}
	s.p.Instances[0].Transform = mgl32.Scale3D(1.2, 1, 1.2)
	far := s.draw(t)
	for x := 29; x < 35; x++ {
		if c := far(x, 32); c[0] < 90 || c[0] > 220 {
			t.Errorf("the checkerboard far away is %v at %d", c, x)
		}
	}
	if err := s.r.WriteDynamicTexture(id, make([]byte, 4)); err == nil {
		t.Error("a picture of the wrong size is accepted")
	}
	if err := s.r.WriteDynamicTexture(id+1, nil); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Errorf("writing to no texture gives %v", err)
	}
	for _, size := range [][2]uint32{{0, 4}, {4, 0}, {1 << 20, 4}} {
		if _, err := s.r.CreateDynamicTexture("bad", size[0], size[1]); err == nil {
			t.Errorf("a texture of %v is accepted", size)
		}
		if _, err := s.r.CreateViewTexture("bad", size[0], size[1]); err == nil {
			t.Errorf("a view texture of %v is accepted", size)
		}
	}
}
