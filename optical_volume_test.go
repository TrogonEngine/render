package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestFogSelection(t *testing.T) {
	for _, invalid := range []int{-1, MaxVolumetricLights + 1} {
		d := null.New(null.Config{})
		defer d.Close()
		if _, err := New(d, Config{VolumetricLights: invalid}); err == nil {
			t.Fatalf("accepted %d beams", invalid)
		}
	}
	lights := make([]gfx.Light, MaxVolumetricLights+5)
	for i := range lights {
		lights[i] = gfx.Light{Color: mgl32.Vec3{1, 0, 0}, Intensity: 1, Volumetric: 1, Range: 10}
	}
	lights[0].Volumetric = 0
	lights[1].Position[2] = 500
	lights[2].Type = gfx.LightDisc
	lights[len(lights)-1].Intensity = 2
	for _, n := range []int{1, 4, 5, MaxVolumetricLights} {
		f := gpuFrame{}
		fillFog(&f, gfx.VolumetricFog{Density: .02})
		ids := fillFogLamps(&f, lights, n, 0)
		if f.FogLampCount != uint32(n) || ids[0] != len(lights)-1 {
			t.Fatalf("budget %d: %v count %d", n, ids, f.FogLampCount)
		}
		for j := 1; j < n; j++ {
			if ids[j] != j+2 {
				t.Fatalf("unstable ties at %d: %v", j, ids)
			}
		}
	}
}

func TestShadowedFogBeams(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("requires a desktop GPU")
	}
	s := newStage(t, 96, 96, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	p := s.p
	p.Environment.Fog = gfx.VolumetricFog{Density: .14, Steps: 48, Distance: 8}
	white := mgl32.Vec4{1, 1, 1, 1}
	cube := s.mesh(testscene.CubeMesh())
	p.Instances = []gfx.Instance{{Mesh: cube, Color: white, Material: s.unlit(mgl32.Vec4{0, 0, 0, 1}), Transform: mgl32.Translate3D(0, 0, -8).Mul4(mgl32.Scale3D(6, 6, .1))}}
	spot := gfx.Light{Type: gfx.LightSpot, Position: mgl32.Vec3{2, 0, -4}, Direction: mgl32.Vec3{-1, 0, 0}, Color: mgl32.Vec3{0, 1, 0}, Intensity: 8, Range: 5, Inner: .35, Outer: .52, Volumetric: .5, Shadows: true}
	for range 8 {
		p.Lights = append(p.Lights, spot)
	}
	spot.Color = mgl32.Vec3{1, 0, 0}
	spot.Volumetric = .4
	p.Lights = append(p.Lights, spot)
	read := func() uint8 { p.Frame++; return s.draw().NRGBAAt(48, 48).R }
	open := read()
	f := &s.r.frame
	if f.FogLampCount != 9 || f.FogSlots[2][0] == 0 {
		t.Fatalf("ninth beam has no shadow map: %d %v", f.FogLampCount, f.FogSlots)
	}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Color: white, Transform: mgl32.Translate3D(1.2, 0, -4).Mul4(mgl32.Scale3D(.1, 1, 1))})
	blocked := read()
	p.Lights[8].Shadows = false
	restored := read()
	t.Logf("ninth beam red channel open %d blocked %d unshadowed %d", open, blocked, restored)
	if int(min(open, restored))-int(blocked) < 25 || f.FogSlots[2][0] != 0 {
		t.Fatal("ninth beam did not track its blocker")
	}
}

// The source is entirely behind the eye. A rough receiver should pick
// up red outside the sharp silhouette and keep a dimmer centre.
func TestGlossyReflection(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("requires a desktop GPU")
	}
	s := newStage(t, 96, 96, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	p.Environment.RayTracing = true
	p.Environment.Intensity = .001
	white := mgl32.Vec4{1, 1, 1, 1}
	cube := s.mesh(testscene.CubeMesh())
	p.Instances = []gfx.Instance{
		{Mesh: cube, Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(3, 3, .1)), Color: white},
		{Mesh: cube, Transform: mgl32.Translate3D(0, 0, 2).Mul4(mgl32.Scale3D(1, 1, .1)), Color: white, Material: s.surface(gfx.MaterialParams{BaseColor: white, Emissive: mgl32.Vec3{4, 0, 0}})},
	}
	draw := func(rough float32) (int, int) {
		p.Instances[0].Material = s.surface(gfx.MaterialParams{BaseColor: white, Metallic: 1, Roughness: rough})
		p.Frame++
		img := s.draw()
		if !s.r.views[0].rtOn {
			t.Fatal("missing ray pass")
		}
		var centre, ring int
		for y := 36; y < 60; y++ {
			for x := 36; x < 60; x++ {
				centre += int(img.NRGBAAt(x, y).R)
				ring += int(img.NRGBAAt(x+24, y).R)
			}
		}
		return centre / 576, ring / 576
	}
	sharp, edge := draw(.04)
	rough, spill := draw(.54)
	matte, sky := draw(.9)
	t.Logf("centre and edge, mirror %d/%d rough %d/%d matte %d/%d", sharp, edge, rough, spill, matte, sky)
	if sharp <= rough || rough <= matte+5 || spill <= sky+3 || spill <= edge {
		t.Fatal("missing rough lobe")
	}
}

func TestFrostedPanes(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("requires a desktop GPU")
	}
	s := newStage(t, 96, 96, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := s.mesh(testscene.QuadMesh())
	pane := func(x, z float32, material gfx.MaterialID) gfx.Instance {
		return gfx.Instance{Mesh: quad, Color: white, Material: material, Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)).Mul4(mgl32.Scale3D(4, 1, 4))}
	}
	glass := gfx.MaterialParams{BaseColor: white, GlassIOR: 1.5, Thickness: .8}
	s.p.Instances = []gfx.Instance{pane(-4, -6, s.unlit(white)), pane(4, -6, s.unlit(mgl32.Vec4{0, 0, 1, 1})), pane(0, -4, s.surface(glass)), pane(0, -2, s.surface(glass))}
	clear := s.draw().NRGBAAt(50, 48)
	glass.Roughness = .8
	s.p.Instances[3].Material = s.surface(glass)
	frost := s.draw().NRGBAAt(50, 48)
	t.Log("two panes clear and frosted", clear, frost)
	if int(frost.R)-int(clear.R) < 30 || frost.B < 180 {
		t.Fatal("rough pane lost rear transmission")
	}
}
