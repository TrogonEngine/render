package render

import (
	"bytes"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
	"os"
	"testing"
)

func TestMotionStream(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal})
	defer closeAll(t, r, dev)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 3)
	p.Instances[0].MotionID = 10
	p.Instances[2].MotionID = 12
	for i := range p.Instances {
		p.Instances[i].Transform = mgl32.Translate3D(float32(i)*.05, 0, -2)
	}
	draw := func() {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	p.Instances[0], p.Instances[2] = p.Instances[2], p.Instances[0]
	draw()
	draw()
	if len(r.motion.batches) != 1 || len(r.motion.data) != 2*motionStride || r.views[0].taa.velocity == 0 {
		t.Fatal("motion was not batched sparsely")
	}
	for i := range 2 {
		b := r.motion.data[i*motionStride:]
		if !bytes.Equal(b[:64], b[instanceStride:motionStride]) {
			t.Fatal("ID mapping changed on reorder")
		}
	}
	before := dev.Counts().Creates
	draw()
	draw()
	if before != dev.Counts().Creates {
		t.Fatal("motion resources reallocated on warm frames")
	}
	p.Instances[0].Transform[14] = -4
	p.Instances[2].MotionID = p.Instances[0].MotionID
	if r.Render(p) == nil || len(r.motion.last) != 0 {
		t.Fatal("ambiguous history survived")
	}
	if r.instValid != 0 {
		t.Fatal("unsubmitted transforms marked as uploaded")
	}
	p.Instances[2].MotionID = 10
	draw()
	if r.instValid == 0 {
		t.Fatal("corrected packet was not uploaded")
	}
	if err := r.SetAntiAliasing(AAOff); err != nil {
		t.Fatal(err)
	}
	if r.motion.buf != 0 || r.views[0].taa.velocity != 0 {
		t.Fatal("motion resources retained after disabling temporal AA")
	}
}

func TestUpscalePolicy(t *testing.T) {
	for _, c := range []Config{{Upscaler: "unknown"}, {Upscaler: UpscaleFSR1, ResolutionScale: 1}, {Upscaler: UpscaleFSR1, ResolutionScale: 2}} {
		if c.validateUpscaler() == nil {
			t.Fatal("accepted invalid upscaler", c)
		}
	}
	r, dev := newRenderer(t, null.Config{}, Config{Upscaler: UpscaleFSR1})
	defer closeAll(t, r, dev)
	if r.sceneScale() != .75 {
		t.Fatal("default FSR input size")
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	for range 2 {
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
	}
	before := dev.Counts().Creates
	if err := r.Render(p); err != nil || dev.Counts().Creates != before {
		t.Fatal("steady state", err)
	}
}

func TestUpscaleImage(t *testing.T) {
	sideBySide(t)
	b := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if b == "" {
		b = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: b})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	const w, h = 111, 67
	draw := func(up Upscaler, aa AntiAliasing) []byte {
		t.Helper()
		r, err := New(dev, Config{Upscaler: up, ResolutionScale: .5, AntiAliasing: aa, TargetBucket: 32, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		}()
		mesh, err := r.CreateMesh(cube())
		if err != nil {
			t.Fatal(err)
		}
		p := packet([]gfx.MeshID{mesh}, 1)
		p.Views[0].Width, p.Views[0].Height = w, h
		p.Views[0].Proj = gfx.PerspectiveReverseZ(1, float32(w)/h, .1)
		p.Instances[0].Transform = mgl32.Translate3D(-1.15, -.78, -2).Mul4(mgl32.Scale3D(2.3, 1.55, 1))
		p.Sun.Ambient = 1
		p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			p.Frame++
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
		}
		img := make([]byte, w*h*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		if r.Stats().InternalWidth != 56 || r.Stats().InternalHeight != 34 {
			t.Fatal("scene was not downscaled")
		}
		if (r.views[0].edges.low != 0) != (up == UpscaleFSR1) {
			t.Fatal("missing or unnecessary upscale pass")
		}
		return img
	}
	ref := draw(UpscaleBilinear, AAOff)
	for _, mode := range []AntiAliasing{AAOff, AATemporal, AAFXAA} {
		got := draw(UpscaleFSR1, mode)
		if bytes.Equal(got, ref) {
			t.Fatal("no upscale difference", mode)
		}
		if got[4*(44*w+32)] < 150 {
			t.Fatal("lost geometry", mode)
		}
		for y := range h {
			for _, x := range []int{0, 1, w - 2, w - 1} {
				i := 4 * (y*w + x)
				if !bytes.Equal(got[i:i+4], ref[:4]) {
					t.Fatal("padded texel bleed", mode, x, y)
				}
			}
		}
	}
}
