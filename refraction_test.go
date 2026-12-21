package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func (s *stage) surface(p gfx.MaterialParams) gfx.MaterialID {
	s.t.Helper()
	d := gfx.MaterialDesc{Params: p}
	if p.GlassIOR != 0 {
		d.Alpha = gfx.AlphaBlend
	}
	id, err := s.r.CreateMaterial(&d)
	if err != nil {
		s.t.Fatal(err)
	}
	return id
}

func TestVulkanSceneRefraction(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	for _, aa := range []AntiAliasing{AAOff, AAMSAA4x} {
		s := newStage(t, 128, 128, Config{DisableRayTracing: true, NoBackgroundPrewarm: true, AntiAliasing: aa})
		quad := s.mesh(testscene.QuadMesh())
		white := mgl32.Vec4{1, 1, 1, 1}
		pane := func(x, z, width, angle float32, mat gfx.MaterialID) gfx.Instance {
			return gfx.Instance{Mesh: quad, Material: mat, Color: white, Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.HomogRotate3DY(angle)).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)).Mul4(mgl32.Scale3D(width, 1, 5))}
		}
		// White on the left and blue on the right. The angled slab bends
		// a ray from just right of centre across the boundary.
		s.p.Instances = []gfx.Instance{pane(-3, -6, 3, 0, s.unlit(white)), pane(3, -6, 3, 0, s.unlit(mgl32.Vec4{0, 0, 1, 1}))}
		clear := s.draw().NRGBAAt(67, 64)
		if clear.R > 5 || clear.B < 200 || s.r.views[0].refraction != 0 {
			t.Fatal("baseline", clear)
		}
		p := gfx.MaterialParams{BaseColor: white, GlassIOR: 1.333, Thickness: 1}
		s.p.Instances = append(s.p.Instances, pane(0, -2, 1, .65, s.surface(p)))
		water := s.draw().NRGBAAt(67, 64)
		p.GlassIOR = 1.52
		p.Absorption = mgl32.Vec3{0, 5, 5}
		s.p.Instances[2].Material = s.surface(p)
		glass := s.draw().NRGBAAt(67, 64)
		t.Log("AA, clear, water, glass", aa, clear, water, glass)
		if min(water.R, water.G, water.B, glass.R) < 180 || max(glass.G, glass.B) > 40 {
			t.Fatal("incorrect transmission")
		}
		// A green object in front of the pane lies at the shifted UV.
		p.Absorption = mgl32.Vec3{}
		s.p.Instances[2].Material = s.surface(p)
		s.p.Instances = append(s.p.Instances, pane(-.15, -1, .15, 0, s.unlit(mgl32.Vec4{0, 1, 0, 1})))
		if c := s.draw().NRGBAAt(67, 64); c.G > 40 || c.R > 40 || c.B > 40 {
			t.Fatal("refracted foreground", c)
		}
		s.p.Instances = s.p.Instances[:2]
		if x := s.draw().NRGBAAt(67, 64); x != clear {
			t.Fatal("stale transmission", x)
		}
		for _, pass := range s.r.cmds.Passes {
			if pass.Label == "refraction" {
				t.Fatal("unneeded snapshot")
			}
		}
	}
}

func TestVulkanSurfaceLayers(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 96, 96, Config{DisableRayTracing: true, NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	white := mgl32.Vec3{1, 1, 1}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.QuadMesh()), Transform: mgl32.Translate3D(0, 0, -2).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)), Color: white.Vec4(1)}}
	s.p.Sun.Color = white.Mul(.3)
	s.p.Sun.Direction = mgl32.Vec3{-.5, 0, -.866}
	read := func(p gfx.MaterialParams) int {
		s.p.Instances[0].Material = s.surface(p)
		return int(s.draw().NRGBAAt(48, 48).R)
	}
	p := gfx.MaterialParams{BaseColor: white.Vec4(1), Roughness: .55}
	dry := read(p)
	p.Wetness = 1
	wet := read(p)
	p.Wetness, p.Metallic, p.Anisotropy = 0, 1, .85
	a := read(p)
	s.p.Sun.Direction = mgl32.Vec3{0, -.5, -.866}
	b := read(p)
	p.Anisotropy = -.85
	c := read(p)
	t.Log("dry, wet, brushed across, along, rotated", dry, wet, a, b, c)
	if dry-wet < 12 || math.Abs(float64(a-b)) < 25 || math.Abs(float64(a-c)) > 10 {
		t.Fatal("surface response")
	}
	p.Metallic, p.Anisotropy, p.Roughness = 0, 0, .95
	s.p.Sun.Direction = mgl32.Vec3{-.995, 0, -.1}
	plain := read(p)
	p.Sheen = 1
	cloth := read(p)
	p.Sheen = 0
	s.p.Sun.Direction = mgl32.Vec3{0, 0, -1}
	matte := read(p)
	p.Clearcoat = 1
	coat := read(p)
	t.Log("plain, cloth, matte, clearcoat", plain, cloth, matte, coat)
	if cloth-plain < 4 || coat-matte < 10 {
		t.Fatal("cloth or coating")
	}
	s.p.Sun.Direction = mgl32.Vec3{0, 0, 1}
	p.Clearcoat, p.Thickness, p.Subsurface = 0, .002, mgl32.Vec3{.003, .0007, .00015}
	thin := read(p)
	pixel := s.draw().NRGBAAt(48, 48)
	p.Thickness = .01
	thick := read(p)
	t.Log("backlit ear, thicker red", pixel, thick)
	if pixel.R <= pixel.G || pixel.G <= pixel.B || thin-thick < 25 {
		t.Fatal("subsurface diffusion")
	}
}
