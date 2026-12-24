package render

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// slider is a square of two units with three clips of a second or two: 0
// slides it by one unit to the right and stays there, 1 lifts it by one unit
// and starts over, 2 turns it to face +X at once.
func slider(t testing.TB) *gfx.MeshData {
	t.Helper()
	m := &gfx.MeshData{Label: "slider", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{2, 0, 1, 2, 1, 3}}
	for _, c := range [][2]float32{{-1, -1}, {1, -1}, {-1, 1}, {1, 1}} {
		m.Vertices = append(m.Vertices, c[0], c[1], 0, 0, 0, 1, c[0]*.5+.5, .5-c[1]*.5, 1, 0, 0, 1)
	}
	step := func(dir mgl32.Vec3, normal mgl32.Vec3) func(int, *gfx.VertexStep) error {
		return func(i int, out *gfx.VertexStep) error {
			for v := range out.Positions {
				p := mgl32.Vec3(m.Vertices[v*12:][:3])
				out.Positions[v], out.Normals[v] = p.Add(dir.Mul(float32(i))), normal
			}
			return nil
		}
	}
	b, err := gfx.BakeVertices(m, []gfx.VertexClip{
		{Name: "slide", Steps: 3, Rate: 2, Step: step(mgl32.Vec3{.5, 0, 0}, mgl32.Vec3{0, 0, 1})},
		{Name: "lift", Steps: 4, Rate: 4, Loop: true, Step: step(mgl32.Vec3{0, .25, 0}, mgl32.Vec3{0, 0, 1})},
		{Name: "turn", Steps: 2, Rate: 1, Step: step(mgl32.Vec3{}, mgl32.Vec3{1, 0, 0})},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Baked = b
	return m
}

// Every play shows the step of its clip at the packet's time, mixed with the
// next one and with the second clip, and a mesh that plays nothing rests.
func TestBakedPixels(t *testing.T) {
	const size = 64
	s := newStage(t, size, size, Config{AntiAliasing: AAOff})
	red := mgl32.Vec3{.8, .1, .1}
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(2*float32(math.Atan(1)), 1, .1) // 8 pixels a unit
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(slider(t)), Material: s.unlit(red.Vec4(1)), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -4)}}
	for _, c := range []struct {
		seconds float64
		play    *gfx.ClipPlay
		dx, dy  float32 // units
	}{
		{0, nil, 0, 0},
		{0, &gfx.ClipPlay{Speed: 1}, 0, 0},
		{.5, &gfx.ClipPlay{Speed: 1}, .5, 0},
		{.25, &gfx.ClipPlay{Speed: 1}, .25, 0},            // between two steps
		{9, &gfx.ClipPlay{Speed: 1}, 1, 0},                // it ended
		{0, &gfx.ClipPlay{Start: 1}, 1, 0},                // a phase
		{.25, &gfx.ClipPlay{Speed: 2}, .5, 0},             // a speed
		{1000.5, &gfx.ClipPlay{Clip: 1, Speed: 1}, 0, .5}, // rounds, past an epoch
		{1000.5, &gfx.ClipPlay{Clip: 1, Speed: 1, Start: .25}, 0, .75},
		{.5, &gfx.ClipPlay{Speed: 1, Next: 1, NextSpeed: 1, Blend: .5}, .25, .25},
		{.5, &gfx.ClipPlay{Speed: 1, Next: 1, NextSpeed: 1, Blend: 1}, 0, .5},
	} {
		s.p.Plays, s.p.PlaySeconds, s.p.Instances[0].Play = s.p.Plays[:0], c.seconds, 0
		if c.play != nil {
			s.p.Instances[0].Play = s.p.AddPlay(*c.play)
		}
		img := s.draw()
		var x, y, n float32
		for py := range size {
			for px := range size {
				if img.NRGBAAt(px, py).R > 100 {
					x, y, n = x+float32(px)+.5, y+float32(py)+.5, n+1
				}
			}
		}
		x, y = (x/n-size/2)/8, (size/2-y/n)/8
		if mgl32.Abs(x-c.dx) > .07 || mgl32.Abs(y-c.dy) > .07 || n < 230 || n > 280 {
			t.Errorf("at %v s with %+v: %v pixels around %v,%v, want 256 around %v,%v", c.seconds, c.play, n, x, y, c.dx, c.dy)
		}
	}
}

// The normals of the clip light the mesh, and its shadow follows it.
func TestBakedLightAndShadow(t *testing.T) {
	const size = 96
	s := newStage(t, size, size, Config{AntiAliasing: AAOff})
	p := s.p
	white, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "white", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.8, .8, .8, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	mesh := s.mesh(slider(t))
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{3, 3, 3}, Shadows: true}
	p.Instances = []gfx.Instance{{Mesh: mesh, Material: white, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, -6)}}
	face := func(play gfx.ClipPlay) uint8 {
		p.Plays, p.Instances[0].Play = p.Plays[:0], 1
		p.AddPlay(play)
		return s.draw().NRGBAAt(size/2, size/2).R
	}
	toward, away := face(gfx.ClipPlay{}), face(gfx.ClipPlay{Clip: 2})
	if toward < 100 || away*2 > toward {
		t.Errorf("a face towards the sun is %d, one whose normals look aside is %d", toward, away)
	}

	// A wall behind it. The sun comes from the left, so that the shadow is
	// beside the square, and moves with the clip while the camera is still.
	p.Sun.Direction = mgl32.Vec3{1, 0, -1}.Normalize()
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.mesh(boxMesh()), Material: white, Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(0, 0, -10).Mul4(mgl32.Scale3D(30, 30, 1))})
	shadow := func(seconds float64) float32 {
		p.PlaySeconds, p.Plays = seconds, p.Plays[:0]
		p.AddPlay(gfx.ClipPlay{Clip: 1, Speed: 1})
		img := s.draw()
		var y, n float32
		lit := img.NRGBAAt(4, 4).R
		for py := range size {
			if img.NRGBAAt(size/2+32, py).R < lit/2 {
				y, n = y+float32(py), n+1
			}
		}
		if n == 0 {
			t.Fatal("no shadow on the wall")
		}
		return y / n
	}
	if low, high := shadow(0), shadow(.5); low-high < 1.5 {
		t.Errorf("the shadow stays at %v while the clip lifts the square (%v)", low, high)
	}
}

// The motion vector of a play is the way it went since the last frame.
func TestBakedMotion(t *testing.T) {
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal})
	r, p := s.r, s.p
	p.Views[0].Lens.MotionBlur = 1
	p.Instances = []gfx.Instance{{Mesh: s.mesh(slider(t)), MotionID: 1, Transform: mgl32.Translate3D(0, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}
	velocity := make([]byte, w*h*8)
	at := func(seconds float64, play gfx.ClipPlay) (x, y float32) {
		p.Frame++
		p.Plays, p.PlaySeconds = p.Plays[:0], seconds
		p.AddPlay(gfx.ClipPlay{Clip: 2}) // the same play is elsewhere in the next packet
		if p.Frame%2 == 0 {
			p.AddPlay(gfx.ClipPlay{Clip: 1})
		}
		p.Instances[0].Play = p.AddPlay(play)
		s.draw()
		if p.Frame == 1 {
			return 0, 0 // there is no motion yet
		}
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, velocity); err != nil {
			t.Fatal(err)
		}
		d := velocity[8*(h/2*w+w/2):]
		return halfFloat(binary.LittleEndian.Uint16(d)), halfFloat(binary.LittleEndian.Uint16(d[2:]))
	}
	unit := p.Views[0].Proj[0] / 4 // half the width is 1
	play := gfx.ClipPlay{Speed: 1}
	at(0, play)
	for _, seconds := range []float64{.125, .25} {
		x, y := at(seconds, play)
		if want := .125 * unit; mgl32.Abs(mgl32.Abs(x)-want) > want*.05 || mgl32.Abs(y) > 1e-4 {
			t.Errorf("at %v s the motion is %v,%v, want %v,0", seconds, x, y, want)
		}
	}
	if x, y := at(.25, play); mgl32.Abs(x) > 1e-4 || mgl32.Abs(y) > 1e-4 {
		t.Errorf("a play that stands still moves by %v,%v", x, y)
	}
	if x, _ := at(300, play); mgl32.Abs(mgl32.Abs(x)-.75*unit) > .05*unit {
		t.Errorf("past an epoch the motion is %v, want %v", x, .75*unit)
	}
}

// The CPU decodes what the shader decodes, for ray tracing.
func TestBakedRays(t *testing.T) {
	m := slider(t)
	_, words, err := packBaked(m, 4)
	if err != nil {
		t.Fatal(err)
	}
	p := &gfx.FramePacket{PlaySeconds: 1000.5}
	p.AddPlay(gfx.ClipPlay{Clip: 1, Speed: 1, Next: 2, Blend: .5})
	d := newRTDeform(m, words, nil)
	var poses rtPoses
	if !poses.deformVertices(d, rayPoseInput{active: playActive(p, 1, m.Baked.Clips)}) {
		t.Fatal("not deformed")
	}
	if at := poses.vertices[3].Vec3(); at.Sub(mgl32.Vec3{1, 1.25, 0}).Len() > 1e-3 {
		t.Errorf("a vertex is at %v", at)
	}
	v := d.vertices[3].baked(3, words, playActive(p, 1, m.Baked.Clips))
	if n := (mgl32.Vec3{1, 0, 1}).Normalize(); v.normal.Sub(n).Len() > 1e-3 {
		t.Errorf("a normal is %v, want %v", v.normal, n)
	}
}

func TestBakedRefuses(t *testing.T) {
	r, err := New(null.New(null.Config{}), Config{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m := slider(t)
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	p := &gfx.FramePacket{Views: []gfx.View{{Width: 8, Height: 8, View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1)}},
		Instances: []gfx.Instance{{Mesh: id, Transform: mgl32.Translate3D(0, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}}
	for name, c := range map[string]struct {
		play  uint32
		plays []gfx.ClipPlay
	}{
		"no such play": {2, []gfx.ClipPlay{{}}},
		"no such clip": {1, []gfx.ClipPlay{{Clip: 3}}},
		"no such next": {1, []gfx.ClipPlay{{Next: 3}}},
		"not a number": {1, []gfx.ClipPlay{{Speed: float32(math.NaN())}}},
	} {
		p.Instances[0].Play, p.Plays = c.play, c.plays
		if err := r.Render(p); err == nil {
			t.Errorf("%s: drawn", name)
		}
	}
	both := *m
	both.Skin = make([]gfx.Influence, 4)
	for i := range both.Skin {
		both.Skin[i].Weights[0] = 1
	}
	if _, err := r.CreateMesh(&both); err == nil {
		t.Error("a skinned mesh with a baked motion was taken")
	}
}
