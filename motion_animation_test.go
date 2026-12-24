package render

import (
	"encoding/binary"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func motionTriangle(skinned bool) *gfx.MeshData {
	m := cube()
	if skinned {
		m.Skin = make([]gfx.Influence, 3)
		for i := range m.Skin {
			m.Skin[i].Weights[0] = 1
		}
	}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0, 1, 2}, Position: [][3]float32{{1, 0, 0}, {1, 0, 0}, {1, 0, 0}}}}
	return m
}

func TestMotionDeformation(t *testing.T) {
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	skin, morph := s.mesh(motionTriangle(true)), s.mesh(motionTriangle(false))
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p.Views[0].Lens.MotionBlur = 1
	p.Morphs = []gfx.MorphWeight{{}}
	p.Instances = []gfx.Instance{{Mesh: skin, MotionID: 1, Transform: mgl32.Translate3D(-1, -.78, -2).Mul4(mgl32.Scale3D(2, 1.55, 1)), Color: mgl32.Vec4{1, 1, 1, 1}}}
	in := &p.Instances[0]
	pal, _ := p.AddPalette(1)
	next, _ := p.AddPalette(1)
	in.Palette = pal
	p.Joints[0], p.Joints[1] = mgl32.Ident4(), mgl32.Ident4()
	step := float32(.125) / p.Views[0].Proj[0]
	velocity := make([]byte, w*h*8)
	check := func(dx, valid uint16) {
		t.Helper()
		p.Frame++
		s.draw()
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, velocity); err != nil {
			t.Fatal(err)
		}
		data := velocity[8*(43*w+39):]
		x, y, flag := binary.LittleEndian.Uint16(data), binary.LittleEndian.Uint16(data[2:])&0x7fff, binary.LittleEndian.Uint16(data[6:])
		if x+1 < dx || x > dx+1 || y > 0x0400 || flag != valid {
			t.Fatalf("frame %d: velocity %04x %04x flag %04x, want %04x 0000 flag %04x", p.Frame, x, y, flag, dx, valid)
		}
	}
	s.draw()
	// Switch palettes and overwrite the old packet. The old position must
	// still come from the submitted frame, even with a stationary model.
	p.Joints[0], p.Joints[1] = mgl32.Translate3D(7, 0, 0), mgl32.Translate3D(step, 0, 0)
	in.Palette = next
	check(0xb000, 0x3c00) // -1/8
	if r.frame.Shutter[0] == 0 || r.views[0].taa.blur[0].group == 0 {
		t.Fatal("still camera ignored object motion blur")
	}
	// Move the joint and activate a target in the opposite direction.
	p.Joints[1] = mgl32.Ident4()
	in.Morphs.Count, p.Morphs[0].Weight = 1, -step
	check(0x3400, 0x3c00) // +1/4
	in.Morphs.Count = 0
	p.Morphs[0].Weight = step
	check(0xb000, 0x3c00) // -1/8 back to the base pose
	in.Mesh, in.Palette = morph, 0
	in.Morphs.Count = 1
	check(0, 0xbc00) // replacement mesh, invalid prior surface
	p.Morphs[0].Weight = -step
	check(0x3400, 0x3c00)
	p.Views[0].Lens.Cut = true
	s.draw()
	if r.frame.MotionActive != 0 || r.frame.Shutter[0] != 0 {
		t.Fatal("motion survived a camera cut")
	}
}

func TestMotionAnimationLifetime(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal4x})
	defer closeAll(t, r, d)
	id, err := r.CreateMesh(motionTriangle(true))
	if err != nil {
		t.Fatal(err)
	}
	desc := defaultMaterialDesc()
	desc.Alpha = gfx.AlphaBlend
	blend, err := r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 2)
	p.Views[0].Lens.MotionBlur = .5
	p.Morphs = []gfx.MorphWeight{{Weight: .1}}
	pal, j := p.AddPalette(1)
	j[0] = mgl32.Ident4()
	for i := range p.Instances {
		in := &p.Instances[i]
		in.Palette, in.MotionID, in.Morphs.Count = pal, uint64(i+1), 1
		in.Transform = mgl32.Translate3D(0, 0, -2)
	}
	p.Instances[1].Material = blend
	draw := func() {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	// The combined skin/morph variant is built asynchronously on first
	// use. Establish one complete frame before inspecting history.
	settle(t, r, p)
	// The blended motion pipeline is requested once history is valid.
	p.Frame++
	settle(t, r, p)
	// Fill both alternating presentation groups before measuring allocations.
	draw()
	draw()
	if len(r.motion.last) != 2 || r.motion.shapes[id] == 0 {
		t.Fatal("wrong animated motion set")
	}
	creates := d.Counts().Creates
	draw()
	draw()
	if d.Counts().Creates != creates {
		t.Fatalf("reallocated motion resources on settled frames %v -> %v, incomplete %v", creates, d.Counts().Creates, r.lastIncomp)
	}
	p.Instances[1].Material, p.Instances[1].MotionID = 0, 1
	if r.Render(p) == nil || len(r.motion.last)+len(r.motion.joints.data)+len(r.motion.weights.data) != 0 {
		t.Fatal("failed frame retained animation")
	}
	if err := r.DestroyMesh(id); err != nil {
		t.Fatal(err)
	}
	if len(r.motion.shapes) != 0 {
		t.Fatal("cached a destroyed mesh")
	}
	if err := r.SetAntiAliasing(AAOff); err != nil {
		t.Fatal(err)
	}
	if r.motion.joints.buf != 0 || r.motion.weights.buf != 0 || r.views[0].taa.blur[0].group != 0 {
		t.Fatal("animation resources retained without temporal AA")
	}
}

// A steady 10 m/s field with no gust moves the whole panel by a known
// distance. It should generate velocity only on the start and stop frames.
func TestMotionWindHistory(t *testing.T) {
	sideBySide(t)
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	d := defaultMaterialDesc()
	d.Wind.Sway = .25 / p.Views[0].Proj[0] / .43
	id, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	panel := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	white := mgl32.Vec4{1, 1, 1, 1}
	extraQuad(panel, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	p.Instances = []gfx.Instance{{Mesh: s.mesh(standardOf(panel)), Material: id, MotionID: 1, Transform: mgl32.Translate3D(0, 0, -2), Color: white}}
	s.draw()
	vel := make([]byte, w*h*8)
	check := func(wind gfx.Wind, want uint16) {
		t.Helper()
		p.Environment.Wind = wind
		p.Frame++
		s.draw()
		if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, vel); err != nil {
			t.Fatal(err)
		}
		b := vel[8*(h/2*w+w/2):]
		val := binary.LittleEndian.Uint16(b)
		if binary.LittleEndian.Uint16(b[6:]) != 0x3c00 || (want == 0 && val&0x7fff > 0x0400) || (want != 0 && (val+1 < want || val > want+1)) {
			t.Fatalf("frame %d expected velocity %04x got %x", p.Frame, want, b[:8])
		}
	}
	wind := gfx.Wind{Velocity: mgl32.Vec2{10, 0}}
	check(wind, 0xb000)
	check(wind, 0)
	check(gfx.Wind{}, 0x3000)
	wind = gfx.Wind{}
	wind.Tunnels[0] = gfx.WindTunnel{Start: mgl32.Vec2{-2, -2}, End: mgl32.Vec2{2, -2}, Radius: 1, Speed: 10}
	check(wind, 0xb000)
	check(wind, 0)
	check(gfx.Wind{}, 0x3000)
}
