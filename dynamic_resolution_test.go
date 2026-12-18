package render

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

const frameBudget = 16 * time.Millisecond

func dynamicController(t *testing.T, r *Renderer) *DynamicResolution {
	t.Helper()
	d, err := NewDynamicResolution(r, frameBudget)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func feedCost(t *testing.T, d *DynamicResolution, cost time.Duration, n int) int {
	t.Helper()
	changes := 0
	for range n {
		before := d.Scale()
		changed, err := d.Update(cost)
		if err != nil {
			t.Fatal(err)
		}
		if changed != (d.Scale() != before) {
			t.Fatal("incorrect scale transition", before, d.Scale(), changed)
		}
		if changed {
			changes++
		}
	}
	return changes
}

func TestDynamicResolution(t *testing.T) {
	z := newResizer(t, Config{TargetBucket: 16})
	defer closeAll(t, z.r, z.dev)
	d := dynamicController(t, z.r)
	draw := func(scale float32, w, h uint32) {
		t.Helper()
		z.draw(321, 189)
		s := z.r.Stats()
		if d.Scale() != scale || s.InternalWidth != w || s.InternalHeight != h || s.OutputWidth != 321 || s.OutputHeight != 189 {
			t.Fatalf("scale %v, scene %dx%d, output %dx%d", d.Scale(), s.InternalWidth, s.InternalHeight, s.OutputWidth, s.OutputHeight)
		}
	}
	draw(1, 321, 189)
	depth := z.r.views[0].depth
	feedCost(t, d, time.Hour, 1)
	for range 80 {
		feedCost(t, d, frameBudget-time.Millisecond, 1)
		feedCost(t, d, frameBudget+time.Millisecond, 1)
	}
	if z.r.views[0].depth != depth {
		t.Fatal("brief stall or noise replaced targets")
	}
	if n := testing.AllocsPerRun(100, func() { _, _ = d.Update(frameBudget) }); n != 0 {
		t.Fatal("steady allocations", n)
	}

	const slow, fast = frameBudget * 2, frameBudget / 4
	if n := feedCost(t, d, slow, 10); n != 1 {
		t.Fatal("slow frames", n)
	}
	draw(.75, 241, 142)
	if n := feedCost(t, d, slow, 28); n != 0 {
		t.Fatal("changed during cooldown")
	}
	if n := feedCost(t, d, slow, 120); n != 1 {
		t.Fatal("minimum scale", n)
	}
	draw(.5, 161, 95)
	if n := feedCost(t, d, frameBudget/2, 100); n != 0 {
		t.Fatal("raised without sufficient pixel budget")
	}
	if n := feedCost(t, d, fast, 60); n != 1 {
		t.Fatal("first recovery", n)
	}
	draw(.75, 241, 142)
	if n := feedCost(t, d, fast, 120); n != 1 || !z.r.autoScale {
		t.Fatal("did not return to preset", n)
	}
	draw(1, 321, 189)
}

func TestDynamicResolutionPolicy(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	d := dynamicController(t, r)
	feedCost(t, d, frameBudget*2, 8)
	if err := r.SetPreset("Low"); err != nil {
		t.Fatal(err)
	}
	feedCost(t, d, frameBudget/4, 100)
	if d.Scale() != .75 || !r.autoScale {
		t.Fatal("did not respect Low preset", d.Scale())
	}
	if err := r.SetPreset("Default"); err != nil || d.Scale() != 1 {
		t.Fatal("lost automatic scaling", err)
	}
	if err := r.SetResolutionScale(.75); err != nil {
		t.Fatal(err)
	}
	feedCost(t, d, frameBudget*2, 8)
	if d.Scale() != .5 {
		t.Fatal("did not reduce manual scale")
	}
	feedCost(t, d, frameBudget/4, 180)
	if d.Scale() != .75 || r.autoScale {
		t.Fatal("exceeded manual ceiling")
	}
	if n := feedCost(t, d, frameBudget*2, 30); n != 1 {
		t.Fatal("missing manual downscale", n)
	}
	if err := d.Restore(); err != nil || d.Scale() != .75 || r.autoScale {
		t.Fatal("manual restore", err)
	}
	if err := r.SetResolutionScale(0); err != nil {
		t.Fatal(err)
	}
	if err := d.Restore(); err != nil || !r.autoScale {
		t.Fatal("overwrote new user setting", err)
	}
}

func TestDynamicResolutionErrors(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	if _, err := NewDynamicResolution(r, 0); err == nil {
		t.Fatal("zero budget")
	}
	d := dynamicController(t, r)
	if _, err := d.Update(-time.Second); err == nil {
		t.Fatal("negative duration")
	}
	r.inFrame = true
	_, err := d.Update(frameBudget)
	restoreErr := d.Restore()
	r.inFrame = false
	if err == nil || restoreErr == nil {
		t.Fatal("accepted in-frame change")
	}
	var ran []string
	if err := r.RegisterPass(gfx.PassOverlay, namedPass{"overlay", &ran, nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDynamicResolution(r, frameBudget); err == nil {
		t.Fatal("incompatible post pass")
	}
	feedCost(t, d, frameBudget*2, 7)
	if changed, err := d.Update(2 * frameBudget); err == nil || changed || d.Scale() != 1 || !r.autoScale {
		t.Fatal("failed downscale changed policy", err)
	}
	closeAll(t, r, dev)
	if _, err := d.Update(frameBudget); !errors.Is(err, gfx.ErrClosed) {
		t.Fatal("closed renderer", err)
	}
	if err := d.Restore(); !errors.Is(err, gfx.ErrClosed) {
		t.Fatal("closed restore", err)
	}
}

func TestDynamicResolutionLimits(t *testing.T) {
	limits := gfx.BaselineLimits()
	limits.MaxStorageBufferBindingSize = 512 * 512 * 3
	r, dev := newRenderer(t, null.Config{Limits: limits}, Config{})
	defer closeAll(t, r, dev)
	d := dynamicController(t, r)
	feedCost(t, d, frameBudget*2, 60)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	p.Views = append(p.Views, p.Views[0])
	p.Views[1].Width, p.Views[1].Height = 1024, 1024
	p.Environment.RayTracing = true
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	depth := r.views[1].depth
	if depth == 0 || d.Scale() != .5 {
		t.Fatal("missing half-size view")
	}
	var err error
	for range 100 {
		if _, err = d.Update(frameBudget / 4); err != nil {
			break
		}
	}
	if !errors.Is(err, gfx.ErrUnsupported) || d.Scale() != .5 || r.views[1].depth != depth {
		t.Fatal("oversized upscale", err)
	}
	if err := d.Restore(); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal("oversized restore", err)
	}
	p.Views[1].Width, p.Views[1].Height = 512, 512
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if err := d.Restore(); err != nil || d.Scale() != 1 || !r.autoScale {
		t.Fatal("restore after resize", err)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
}

// A single edge changes coverage at half resolution. The output and
// the interiors on either side must survive the change, with a byte-exact
// return to the first image once the budget permits.
func TestDynamicResolutionImage(t *testing.T) {
	const w, h = 97, 63
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, TargetBucket: 32})
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(solid()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1}), Color: mgl32.Vec4{.5, .5, .5, 1},
		Transform: mgl32.Translate3D(-20, -10, -11).Mul4(mgl32.Scale3D(20, 20, 1))}}
	d := dynamicController(t, s.r)
	base := s.draw()
	feedCost(t, d, frameBudget*2, 60)
	reduced := s.draw()
	if d.Scale() != .5 || bytes.Equal(base.Pix, reduced.Pix) {
		t.Fatal("no change in rendered edge")
	}
	wantPixel(t, "wall", reduced, 2, h/2, mgl32.Vec3{.5, .5, .5})
	wantPixel(t, "background", reduced, w-2, h/2, mgl32.Vec3{})
	feedCost(t, d, frameBudget/4, 200)
	if d.Scale() != 1 || !bytes.Equal(base.Pix, s.draw().Pix) {
		t.Fatal("native frame did not recover")
	}
}
