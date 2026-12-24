package render

import (
	"encoding/binary"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestMotionGlass(t *testing.T) {
	sideBySide(t)
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	d := defaultMaterialDesc()
	d.Alpha = gfx.AlphaBlend
	d.Params.GlassIOR = 1.5
	d.Params.BaseColor[3] = .5
	id, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	panel := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(panel, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := s.mesh(standardOf(panel))
	p.Instances = []gfx.Instance{{Mesh: mesh, Material: id, MotionID: 1, Transform: mgl32.Translate3D(0, 0, -2), Color: white}}
	s.draw()
	for range 3 {
		p.Frame++
		s.draw()
	}
	vel := make([]byte, w*h*8)
	check := func(visible bool) {
		t.Helper()
		p.Instances[0].Transform[12] += .25 / p.Views[0].Proj[0]
		p.Frame++
		s.draw()
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, vel); err != nil {
			t.Fatal(err)
		}
		b := vel[8*(h/2*w+w/2):]
		dx, tag := binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[6:])
		// Half-precision motion -1/8 NDC and sqrt(0.05) in the depth tag.
		if visible && (dx < 0xafff || dx > 0xb001 || tag < 0x3326 || tag > 0x3329) {
			t.Errorf("missing pane velocity %04x depth tag %04x", dx, tag)
		}
		if !visible && tag != 0 {
			t.Errorf("occluded or faint pane overwrote background: %04x", tag)
		}
	}
	check(true)
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Transform: mgl32.Translate3D(0, 0, -1), Color: white})
	check(false)
	p.Instances = p.Instances[:1]
	p.Instances[0].Color[3] = .1
	check(false)
}

func TestMotionParticles(t *testing.T) {
	sideBySide(t)
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	p, r := s.p, s.r
	white := mgl32.Vec4{1, 1, 1, 1}
	a := gfx.Billboard{MotionID: 5, Position: mgl32.Vec3{0, 0, -2}, HalfSize: mgl32.Vec2{.6, .6}, Color: white}
	b := a
	b.MotionID, b.Position[0] = 7, 2
	p.Billboards = []gfx.Billboard{a, b}
	for range 3 {
		p.Frame++
		s.draw()
	}
	vel := make([]byte, w*h*8)
	check := func(dx, tag uint16) {
		t.Helper()
		p.Frame++
		s.draw()
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, vel); err != nil {
			t.Fatal(err)
		}
		data := vel[8*(h/2*w+w/2):]
		x, v := binary.LittleEndian.Uint16(data), binary.LittleEndian.Uint16(data[6:])
		if (dx != 0 && (x+1 < dx || x > dx+1)) || (tag != 0 && tag != 0xbc00 && (v+1 < tag || v > tag+1)) || ((tag == 0 || tag == 0xbc00) && v != tag) {
			t.Fatalf("frame %d got %04x %04x want %04x %04x", p.Frame, x, v, dx, tag)
		}
	}
	a.Position[0] = .25 / p.Views[0].Proj[0]
	p.Billboards[0], p.Billboards[1] = b, a
	check(0xb000, 0x3328)
	p.Billboards[1].MotionID = 9
	check(0, 0xbc00)
	p.Billboards[1].Position[0] = 0
	check(0x3000, 0x3328)
	p.Billboards[0].MotionID = 9
	check(0, 0xbc00)
	p.Billboards[0] = b
	check(0, 0xbc00)
	tex, err := r.UploadTexture(&gfx.TextureData{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{255, 255, 255, 0}}})
	if err != nil {
		t.Fatal(err)
	}
	p.Looks = []gfx.ParticleLook{{Texture: tex}}
	p.Billboards[1].Look = 1
	check(0, 0)
}

func TestOverlappingMotion(t *testing.T) {
	sideBySide(t)
	const w, h = 64, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, DisableRayTracing: true})
	d := defaultMaterialDesc()
	d.Alpha = gfx.AlphaBlend
	d.Params.GlassIOR = 1.5
	d.Params.BaseColor[3] = .5
	mat, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	panel := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(panel, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := s.mesh(standardOf(panel))
	p := s.p
	for i := range 2 {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, MotionID: uint64(i + 1), Transform: mgl32.Translate3D(0, 0, -2), Color: white})
	}
	for range 4 {
		p.Frame++
		s.draw()
	}
	p.Instances[0].Transform[12] = .25 / p.Views[0].Proj[0]
	p.Instances[1].Transform[12] = -p.Instances[0].Transform[12]
	p.Frame++
	s.draw()
	pixels := make([]byte, w*h*8)
	if err := s.r.dev.ReadTextureRegion(s.r.views[0].taa.velocity, w, h, pixels); err != nil {
		t.Fatal(err)
	}
	center := pixels[8*(h/2*w+w/2):]
	if x, tag := halfValue(center), halfValue(center[6:]); mgl32.Abs(x) > .001 || tag < .22 || tag > .23 {
		t.Fatal("opposite velocities", x, tag)
	}
}
