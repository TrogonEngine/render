package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestShadowCacheSpatialBounds(t *testing.T) {
	// A flat mesh scaled down on X and Z still has a large bounding
	// sphere if the unused Y axis has unit scale. The top-left page of
	// this light should be able to retain its contents.
	m := mesh{half: mgl32.Vec3{1, 0, 1}, center: mgl32.Vec3{0, 1, 0}}
	model := mgl32.Translate3D(.8, 0, -4).Mul4(mgl32.Scale3D(.2, 1, .2))
	box := casterBox(&model, &m)
	vp := gfx.PerspectiveReverseZ(1, 1, .1)
	left := casterPlanes(shadowTileVP(vp, 0, pageScale(512)))
	right := casterPlanes(shadowTileVP(vp, 1, pageScale(512)))
	if box.intersects(&left) || !box.intersects(&right) {
		t.Fatal(box)
	}
	// Shear across the boundary. The transformed corners must still fit.
	model[8] = -.9
	box = casterBox(&model, &m)
	if !box.intersects(&left) || !box.intersects(&right) {
		t.Fatal(box)
	}
	for _, x := range []float32{-1, 1} {
		for _, z := range []float32{-1, 1} {
			corner := model.Mul4x1(mgl32.Vec4{x, 1, z, 1}).Vec3()
			for i := range box.half {
				if abs32(corner[i]-box.center[i]) > box.half[i] {
					t.Fatal("lost corner", corner, box)
				}
			}
		}
	}
}

func TestShadowCacheSpatialBudget(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true, ShadowSize: 128})
	defer closeAll(t, r, d)
	p := pagedSpotScene(t, r, 1)
	for range 1024 {
		item := p.Instances[0]
		item.Transform = mgl32.Translate3D(100, 0, -4)
		p.Instances = append(p.Instances, item)
	}
	check := func(changes, want int) {
		t.Helper()
		for i := range changes {
			p.Instances[i+1].Transform[12]++
		}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if s := r.ShadowCacheStats(); s.Rendered != want || s.Reused != 4-want {
			t.Fatal(changes, s)
		}
	}
	check(0, 4)
	check(shadowChangeBatch, 0)
	check(shadowChangeBatch+1, 0)
	check(1024, 0)
	p.Instances[1024].Transform[12] = 0
	check(0, 4)
	check(0, 0)
}

func TestVirtualShadowClearFallback(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{VirtualShadows: true})
	defer closeAll(t, r, d)
	base := r.cfg.Cascades
	view := viewTargets{slots: 2}
	view.pages[0], view.pages[1] = base, base+1
	for i := range 4 {
		r.shadowCache.layers[base+i].valid = true
	}
	view.shadowVP[base] = mgl32.Ident4()
	r.cache.failed[shadowClearKey()] = gfx.ErrUnsupported
	if preserve, _ := r.shadowPageClears(&view); preserve != 0 {
		t.Fatal("unavailable pipeline must force a layer clear")
	}
	for i := range 4 {
		if r.shadowCache.layers[base+i].valid {
			t.Fatalf("page %d survived a full clear", i)
		}
	}
}
