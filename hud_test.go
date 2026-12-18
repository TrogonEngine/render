package render

import (
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"image"
	"testing"
)

func TestSurfaceHUD(t *testing.T) {
	r, dev := newRenderer(t, null.Config{SurfaceWidth: 1280, SurfaceHeight: 720}, Config{})
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(dev.SurfaceFormat()); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 3)
	p.Views[0].Target = gfx.TargetSurface
	draw := func(img *image.RGBA, dpi float32) {
		t.Helper()
		if err := r.SetSurfaceHUD(img, dpi); err != nil {
			t.Fatal(err)
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if (r.frame.Hud[2] > 0) != (img != nil) {
			t.Fatal(r.frame.Hud)
		}
	}
	a := image.NewRGBA(image.Rect(0, 0, 440, 52))
	b := image.NewRGBA(a.Rect)
	draw(a, 1)
	if r.frame.Hud[0] != 420 || r.frame.Hud[1] != 634 {
		t.Fatal(r.frame.Hud)
	}
	before := dev.Counts().Creates
	draw(b, 1)
	draw(nil, 1)
	draw(a, 1)
	if before != dev.Counts().Creates {
		t.Fatal("recreated HUD resources")
	}
	group := r.views[0].hudGroup
	draw(image.NewRGBA(image.Rect(0, 0, 880, 104)), 1)
	if r.views[0].hudGroup == group || r.hud.image.Rect.Dx() != 880 || 1/r.frame.Hud[2] != 880 {
		t.Fatal("the HUD has not grown")
	}
	draw(a, 1)
	p.Environment.HalfResolutionAtmosphere = true
	p.Environment.Fog.Density = .04
	draw(a, 1)
	draw(nil, 1)
	draw(b, 1)
	if v := r.views[0].volume; v.hud == 0 || v.post == 0 || v.hud == v.post {
		t.Fatal("atmosphere needs separate HUD and plain resolve bindings")
	}
	for _, size := range [][2]uint32{{1280, 800}, {2560, 1080}, {1024, 768}, {3840, 2160}, {300, 180}} {
		dev.SetSurfaceSize(size[0], size[1])
		draw(b, 2.25)
		rect := r.frame.Hud
		if rect[0] < 0 || rect[1] < 0 || rect[0]+1/rect[2] > float32(size[0]) || rect[1]+1/rect[3] > float32(size[1]) || r.views[0].hudGroup == 0 {
			t.Fatal(size, rect)
		}
	}
	if err := r.SetAntiAliasing(AASpatial); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(dev.SurfaceFormat()); err != nil {
		t.Fatal(err)
	}
	draw(b, 1)
	draw(nil, 1)
	draw(a, 1)
	if e := r.views[0].edges; e.color == 0 || e.hud == 0 || e.plain == 0 || e.hud == e.plain {
		t.Fatal("spatial resolve needs separate HUD and plain bindings")
	}
	if err := r.SetAntiAliasing(AAOff); err != nil {
		t.Fatal(err)
	}
	if r.views[0].edges != (edgeTargets{}) {
		t.Fatal("retained unused spatial targets")
	}
}
