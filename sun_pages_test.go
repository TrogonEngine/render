package render

import (
	"bytes"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
	"os"
	"testing"
)

func TestVulkanSunPages(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 128, 128, Config{Cascades: 3, VirtualShadows: true, VirtualSunShadows: true, GPUShadowCulling: true, GPUShadowInvalidation: true, AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: white.Vec3(), Shadows: true, ShadowDistance: 45, Angle: -1}
	mesh := s.mesh(testscene.CubeMesh())
	add := func(x, y, z, w, h float32) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Color: white, Transform: mgl32.Translate3D(x, y, z).Mul4(mgl32.Scale3D(w, h, w))})
	}
	add(0, -.1, 0, 25, .1)
	add(-1, 6, -1, .35, .35)
	for len(p.Instances) < gpuCasterMinBatch {
		add(100, 6, -1, .2, .2)
	}
	draw := func(x float32) []byte { p.Frame++; p.Instances[1].Transform[12] = x; return s.draw().Pix }
	left := draw(-1)
	if !bytes.Equal(left, draw(-1)) || s.r.ShadowCacheStats().Reused != 12 || s.r.VirtualShadowStats().SunPages != 12 {
		t.Fatal("not cached", s.r.ShadowCacheStats(), s.r.VirtualShadowStats())
	}
	gone := draw(100)
	checkPageCommands(t, s.r, 12, 3)
	if bytes.Equal(left, gone) {
		t.Fatal("missing shadow")
	}
	right := draw(1)
	checkPageCommands(t, s.r, 12, 3)
	if bytes.Equal(right, gone) || bytes.Equal(right, left) {
		t.Fatal("wrong quadrant")
	}
	if !bytes.Equal(left, draw(-1)) {
		t.Fatal("stale depth")
	}
	checkPageCommands(t, s.r, 12, 6)
	// A distant change only intersects the outer pages.
	p.Instances[2].Transform[12] = 28
	draw(-1)
	if s.r.GPUShadowStats().ConditionalPages != 12 {
		t.Fatal(s.r.GPUShadowStats())
	}
	o := s.r.SceneOptions()
	o.GPUShadowInvalidation = false
	if err := s.r.SetSceneOptions(o); err != nil {
		t.Fatal(err)
	}
	draw(-1)
	if !bytes.Equal(gone, draw(100)) || s.r.ShadowCacheStats().Reused != 9 {
		t.Fatal("direct partial clear", s.r.ShadowCacheStats())
	}
	o.VirtualSunShadows = false
	if err := s.r.SetSceneOptions(o); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(left, draw(-1)) || !bytes.Equal(right, draw(1)) {
		t.Fatal("paged sun differs from full maps")
	}
}

func TestVulkanSunPageWind(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 128, 128, Config{Cascades: 3, VirtualSunShadows: true, AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: white.Vec3(), Shadows: true, ShadowDistance: 45, Angle: -1}
	mesh := s.mesh(testscene.CubeMesh())
	desc := defaultMaterialDesc()
	desc.Wind = gfx.WindBend{Sway: .3, Flutter: .09}
	mat, err := s.r.CreateMaterial(&desc)
	if err != nil {
		t.Fatal(err)
	}
	p.Instances = []gfx.Instance{
		{Mesh: mesh, Color: white, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(25, .1, 25))},
		{Mesh: mesh, Material: mat, Color: white, Transform: mgl32.Translate3D(-1, 6, -1).Mul4(mgl32.Scale3D(.3, .3, .3))},
	}
	p.Environment.Wind.Velocity = mgl32.Vec2{10, 0}
	s.draw()
	s.draw()
	if st := s.r.ShadowCacheStats(); st.Reused != 12 {
		t.Fatal("stationary", st)
	}
	p.Environment.Wind.Seconds = 2
	changed := s.draw().Pix
	if st := s.r.ShadowCacheStats(); st.Reused != 9 || st.Rendered != 3 {
		t.Fatal("wind", st)
	}
	s.r.cfg.NoShadowCache = true
	if !bytes.Equal(changed, s.draw().Pix) {
		t.Fatal("wind shadow did not match complete redraw")
	}
}
