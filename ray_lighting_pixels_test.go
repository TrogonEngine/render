package render

import (
	"image"
	"image/color"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/virtualtexture"
)

func TestReflectedLightPixels(t *testing.T) {
	reflectedLightPixels(t, newStage(t, 96, 96, Config{AntiAliasing: AAOff}), false)
}

// A mirror sees a red ball and a light entirely behind the camera. Neither
// the camera's light clusters nor screen-space sampling can light the ball.
func reflectedLightPixels(t *testing.T, s *stage, native bool) {
	t.Helper()
	p := s.p
	p.Environment.RayTracing = true
	p.Environment.Intensity = .001
	p.Environment.Exposure = 1
	white := mgl32.Vec4{1, 1, 1, 1}
	cube := s.mesh(testscene.CubeMesh())
	material := func(params gfx.MaterialParams) gfx.MaterialID {
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: params})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	mirror := material(gfx.MaterialParams{BaseColor: white, Metallic: 1, Roughness: .04})
	p.Instances = []gfx.Instance{
		{Mesh: cube, Material: mirror, Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
		{Mesh: s.mesh(testscene.SphereMesh(24, 32)), Transform: mgl32.Translate3D(0, 0, 7).Mul4(mgl32.Scale3D(2, 2, 2)), Color: mgl32.Vec4{1, .03, .01, 1}},
	}
	draw := func() color.NRGBA {
		p.Frame++
		c := s.draw().NRGBAAt(48, 48)
		if !s.r.views[0].rtOn || s.r.HardwareRayQueriesActive() != native {
			t.Fatalf("expected ray tracing with native=%v", native)
		}
		return c
	}
	dark := draw()
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{2.2, 0, 3.6}, Range: 3.3, Color: white.Vec3(), Intensity: 25, Shadows: true}}
	point := draw()
	t.Logf("dark %v point %v", dark, point)
	if int(point.R)-int(dark.R) < 80 || point.R <= point.G {
		t.Error("off-camera point light did not light the reflected ball")
	}
	// Block the oblique light without blocking the centre ray.
	p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Transform: mgl32.Translate3D(1.75, 0, 3.9).Mul4(mgl32.Scale3D(.36, 1, .04)), Color: white})
	shadow := draw()
	if int(point.R)-int(shadow.R) < 60 {
		t.Errorf("occluder did not darken reflection: %v to %v", point, shadow)
	}
	// Look straight at the very same ball and move only the wall.
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{}, mgl32.Vec3{0, 0, 7}, mgl32.Vec3{0, 1, 0})
	directShadow := draw()
	wall := p.Instances[2].Transform
	p.Instances[2].Transform[12] += 5
	direct := draw()
	p.Views[0].View = mgl32.Ident4()
	reopened := draw()
	t.Logf("direct closed/open %v/%v, reflected closed/open %v/%v", directShadow, direct, shadow, reopened)
	if int(direct.R)-int(directShadow.R) < 60 || reopened != point {
		t.Error("moving wall did not restore direct and mirrored light")
	}
	p.Instances[2].Transform = wall
	p.Lights[0].Shadows = false
	if unblocked := draw(); unblocked != point {
		t.Errorf("unshadowed light changed with blocker outside the mirror ray: %v to %v", point, unblocked)
	}
	p.Lights[0].Shadows = true
	p.Instances = p.Instances[:2]
	l := &p.Lights[0]
	for _, kind := range []gfx.LightType{gfx.LightSpot, gfx.LightRect, gfx.LightDisc} {
		l.Type, l.Width, l.Height = kind, .5, .5
		l.Direction = mgl32.Vec3{-2.2, 0, 1.4}
		on := draw()
		l.Direction = l.Direction.Mul(-1)
		off := draw()
		if int(on.R)-int(off.R) < 70 {
			t.Errorf("light %v facing %v away %v", kind, on, off)
		}
	}
	// A tube shines all around: only out of range is it gone.
	l.Type, l.Height = gfx.LightTube, .1
	draw()
	waitRayLights(s.r)
	on := draw()
	l.Range = .1
	if off := draw(); int(on.R)-int(off.R) < 70 {
		t.Errorf("tube in range %v, out of range %v", on, off)
	}
	p.Lights = nil
	p.Environment.Irradiance = &gfx.IrradianceVolume{
		Min: mgl32.Vec3{-3, -3, 4}, Max: mgl32.Vec3{3, 3, 10}, Res: [3]int{2, 2, 2}, SH: make([][4][3]float32, 8),
	}
	for i := range p.Environment.Irradiance.SH {
		p.Environment.Irradiance.SH[i][0][0] = 3
	}
	if c := draw(); int(c.R)-int(dark.R) < 70 {
		t.Errorf("volume light missing in reflection: %v", c)
	}
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{}, mgl32.Vec3{0, 0, 7}, mgl32.Vec3{0, 1, 0})
	indirect := draw()
	p.Environment.Irradiance = nil
	if off := draw(); int(indirect.R)-int(off.R) < 70 {
		t.Errorf("volume missing in direct view: %v vs %v", indirect, off)
	}
	p.Views[0].View = mgl32.Ident4()
	probe, err := s.r.CreateProbe("reflected room")
	if err != nil {
		t.Fatal(err)
	}
	sky := white.Vec3()
	p.Environment.Sky = gfx.Sky{Zenith: sky, Horizon: sky, Ground: sky}
	p.Environment.Intensity = 1
	p.Probes = []gfx.ProbePlacement{{Probe: probe, Position: mgl32.Vec3{0, 0, 3}, BoxMin: mgl32.Vec3{-3, -3, 2}, BoxMax: mgl32.Vec3{3, 3, 10}, Intensity: .001}}
	draw()
	dim := draw()
	p.Probes[0].Intensity = 2
	bright := draw()
	t.Logf("reflected room probe dim %v bright %v, indirect direct view %v", dim, bright, indirect)
	if int(bright.R)-int(dim.R) < 70 {
		t.Error("room probe not applied at secondary hit")
	}
	p.Probes = nil
	p.Environment.Sky = gfx.Sky{}
	p.Environment.Intensity = .001
	p.Instances[1].Material = material(gfx.MaterialParams{BaseColor: white, Emissive: mgl32.Vec3{0, 0, 1}})
	if c := draw(); int(c.B)-int(dark.B) < 70 {
		t.Errorf("emission missing in reflection: %v", c)
	}
	// A two-color painted panel is visible only in the mirror. Switch
	// UV sets and then change its vertex tint without changing the light.
	tex := uvTexture(t, s, 255, 255)
	panel := func(tint mgl32.Vec4) gfx.MeshID {
		mesh := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
		extraQuad(mesh, 0, 0, mgl32.Vec2{.25, .5}, mgl32.Vec2{.75, .5}, tint)
		return s.mesh(mesh)
	}
	paint := func(uv gfx.TextureSet, glow bool) gfx.MaterialID {
		d := gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Roughness: 1}, DoubleSided: true}
		d.Textures.UV1 = uv
		if glow {
			d.Textures.Emissive = tex
			d.Params.Emissive = white.Vec3()
		} else {
			d.Textures.BaseColor = tex
		}
		id, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	p.Instances[1] = gfx.Instance{Mesh: panel(white), Transform: mgl32.Translate3D(0, 0, 4).Mul4(mgl32.Scale3D(2, 2, 1)), Color: white, Material: paint(0, false)}
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{0, 0, 2.5}, Range: 2.4, Color: white.Vec3(), Intensity: 2}}
	red := draw()
	p.Instances[1].Material = paint(gfx.TexBaseColor, false)
	green := draw()
	if int(red.R)-int(red.G) < 50 || int(green.G)-int(green.R) < 50 {
		t.Errorf("reflected UV0 %v UV1 %v", red, green)
	}
	if again := draw(); again != green {
		t.Errorf("resident texture changed: %v then %v", green, again)
	}
	if err := s.r.RegisterVirtualTextures(); err != nil {
		t.Fatal(err)
	}
	cache, err := virtualtexture.New(virtualtexture.Config{Tile: 16, Pages: 4, Side: 3, Read: func(page virtualtexture.Page, img *image.NRGBA) error {
		for y := -1; y <= 16; y++ {
			for x := -1; x <= 16; x++ {
				c := color.NRGBA{R: 255, A: 255}
				if x >= 8 {
					c = color.NRGBA{G: 255, A: 255}
				}
				if page.Mip != 2 {
					c = color.NRGBA{B: 255, A: 255}
				}
				img.SetNRGBA(x, y, c)
			}
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := cache.BindPBR(s.r, gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Roughness: 1}, Textures: gfx.MaterialTextures{UV1: gfx.TexBaseColor}})
	if err != nil {
		t.Fatal(err)
	}
	defer binding.Close()
	p.Instances[1].Material = binding.Material()
	virtual := draw()
	if int(virtual.G)-int(virtual.R) < 50 {
		t.Errorf("reflected virtual UV1 sampled atlas: %v", virtual)
	}
	if _, err = cache.Update(image.Rect(0, 0, 32, 32), 0, 4); err != nil {
		t.Fatal(err)
	}
	if err = binding.Sync(); err != nil {
		t.Fatal(err)
	}
	if got := draw(); got != virtual {
		t.Errorf("off-screen page churn changed reflection: %v to %v", virtual, got)
	}
	p.Instances[1].Material = paint(gfx.TexBaseColor, false)
	p.Instances[1].Mesh = panel(mgl32.Vec4{1, 0, 1, 1})
	if tinted := draw(); int(green.G)-int(tinted.G) < 60 {
		t.Errorf("vertex tint ignored: %v", tinted)
	}
	p.Lights = nil
	p.Instances[1].Material = paint(gfx.TexEmissive, true)
	if glow := draw(); int(glow.G)-int(glow.R) < 50 {
		t.Errorf("emissive UV1 ignored: %v", glow)
	}
}
