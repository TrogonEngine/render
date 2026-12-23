package render

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

const plainSurface = "fn surface(p: Particle) -> Surface {\n    return painted(p.color);\n}\n"

func TestPrewarmParticleLooks(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	looks := []gfx.ParticleLook{{Light: .7}, {Light: .3}, {Blend: gfx.ParticleAdditive}}
	if err := r.PrewarmParticleLooks(looks...); err != nil {
		t.Fatal(err)
	}
	for i := range looks {
		if _, ok := r.cache.peek(r.lookKey(&looks[i])); !ok {
			t.Fatalf("missing pipeline for look %d", i)
		}
	}
}

// Billboards are drawn in depth order, with one draw for each run that
// shares a pipeline, whatever their parameters.
func TestParticleRuns(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{ShadowSize: 64, ProbeSize: 16})
	defer closeAll(t, r, dev)
	if err := r.AddParticleShader("mine", plainSurface); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Looks = []gfx.ParticleLook{
		{Shader: gfx.ParticleShaderOf("mine"), Params: mgl32.Vec4{1, 2, 3, 4}}, {Shader: gfx.ParticleShaderOf("mine")}, {Shader: gfx.ParticleShaderOf("mine"), Blend: gfx.ParticleAdditive},
		{Light: .5, Scatter: 1, Round: 0}, {Shader: gfx.ParticleShaderOf("never added")},
	}
	for i, look := range []uint32{1, 2, 3, 4, 5, 0, 99} { // back to front
		p.Billboards = append(p.Billboards, gfx.Billboard{Position: mgl32.Vec3{0, 0, -2}, Look: look, Center: mgl32.Vec3{0, 0, float32(i)}, Age: .25, Seconds: 2, Seed: .5, Spin: 1})
	}
	r.instData = make([]byte, len(p.Billboards)*instanceStride)
	r.order = r.order[:0]
	r.packQuads(p, &instanceUploads{}, 0)
	mine := particlePrefix + "mine"
	want := []quadRun{
		{key: particleKey(mine, false, gfx.ParticleAlpha), first: 0, size: 2}, {key: particleKey(mine, false, gfx.ParticleAdditive), first: 2, size: 1},
		{key: particleKey(quadShader, true, gfx.ParticleAlpha), first: 3, size: 1}, {key: particleKey(quadShader, false, gfx.ParticleAlpha), first: 4, size: 3},
	}
	if len(r.quadRuns) != len(want) {
		t.Fatalf("runs %+v", r.quadRuns)
	}
	for i, run := range r.quadRuns {
		if want[i].look = r.looks.white; run != want[i] {
			t.Errorf("run %d: %+v, want %+v", i, run, want[i])
		}
	}
	word := func(i, offset int) uint32 { return binary.LittleEndian.Uint32(r.instData[i*instanceStride+offset:]) }
	if math.Float32frombits(word(0, 72)) != 4 || math.Float32frombits(word(0, 76)) != .25 || math.Float32frombits(word(0, 88)) != 1 || word(0, 92) != 0 {
		t.Error("parameters or life are misplaced")
	}
	if word(2, 92) != 1<<31 || word(3, 92) != 128|255<<8 {
		t.Errorf("shading %#x, %#x", word(2, 92), word(3, 92))
	}
	// A frame draws one more draw per run and view, without allocating.
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	waitSettled(t, r.Pipelines())
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if a := testing.AllocsPerRun(50, func() {
		if err := r.Render(p); err != nil {
			panic(err)
		}
	}); a != 0 {
		t.Error("allocations", a)
	}
}

// Custom and lit particles on the software device: the light and its shadow
// reach them, errors keep the author's line and the last good text.
func TestParticleShaders(t *testing.T) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendSoftware})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dev.Close() }()
	r, err := New(dev, Config{Logger: quietLogger(), AntiAliasing: AAOff, ShadowSize: 64, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	const w, h = 32, 32
	p := packet(nil, 0)
	p.Views[0].Width, p.Views[0].Height = w, h
	p.Views[0].View, p.Views[0].Proj = mgl32.Ident4(), gfx.PerspectiveReverseZ(1, 1, .1)
	p.Views[0].Clear = gfx.Color{}
	p.Environment = gfx.Environment{NoBloom: true}
	p.Sun = gfx.DirectionalLight{}
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2}, HalfSize: mgl32.Vec2{1.5, 1.5}, Color: mgl32.Vec4{1, 1, 1, 1}, Look: 1}}
	draw := func() []byte {
		t.Helper()
		pix := make([]byte, w*h*4)
		for range 2 {
			p.Frame++
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.ReadView(0, pix); err != nil {
			t.Fatal(err)
		}
		return pix
	}
	at := func(pix []byte, x, y int) [3]byte { return [3]byte(pix[(y*w+x)*4:]) }

	bad := strings.Replace(plainSurface, "painted(p.color)", "painted(p.colour)", 1)
	if err := r.AddParticleShader("mine", bad); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("a wrong first text: %v", err)
	}
	if err := r.AddParticleShader("mine", "\n"+plainSurface+"}"); err == nil || !strings.Contains(err.Error(), "mine:5") {
		t.Errorf("a wrong line: %v", err)
	}
	p.Looks = []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("mine"), Params: mgl32.Vec4{0, 1, 0, 0}}}
	// The built-in disc stands in: white at the centre.
	if c := at(draw(), 16, 16); c[0] < 150 {
		t.Errorf("no stand-in: %v", c)
	}
	if err := r.AddParticleShader("mine", "fn surface(p: Particle) -> Surface {\n    return painted(vec4<f32>(p.params.rgb, step(p.uv.x, 0.0)));\n}"); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		pix := draw()
		if l, rr := at(pix, 10, 16), at(pix, 24, 16); l[1] < 200 || l[0] > 60 || rr != ([3]byte{}) {
			t.Errorf("%s: left %v, right %v", when, l, rr)
		}
	}
	check("fixed")
	if err := r.AddParticleShader("mine", bad); err == nil {
		t.Error("a wrong reload was accepted")
	}
	check("after a wrong reload")
	if r.AddParticleShader("", plainSurface) == nil {
		t.Error("a shader without a name was accepted")
	}

	// A ball lit from the right by a point light.
	p.Looks[0] = gfx.ParticleLook{Light: 1, Round: 1}
	p.Lights = []gfx.Light{{Type: gfx.LightPoint, Position: mgl32.Vec3{2, 0, -1.5}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 8, Range: 20}}
	pix := draw()
	if l, c := at(pix, 10, 16), at(pix, 21, 16); int(c[0]) < int(l[0])+40 {
		t.Errorf("lit from the right: left %v, right %v", l, c)
	}
	// Smoke scatters: its far side is lit too.
	p.Looks[0].Scatter = 1
	if l, c := at(draw(), 10, 16), at(pix, 10, 16); int(l[0]) < int(c[0])+20 {
		t.Errorf("scattered %v, solid %v", l, c)
	}
	// Without any light a lit particle is black, and one that glows is not.
	p.Lights = nil
	if c := at(draw(), 16, 16); c != ([3]byte{}) {
		t.Errorf("unlit: %v", c)
	}
	p.Looks[0] = gfx.ParticleLook{}
	if c := at(draw(), 16, 16); c[0] < 150 {
		t.Errorf("glowing: %v", c)
	}
}
