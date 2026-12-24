package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// fogStage looks at a white wall ten metres away.
func fogStage(t *testing.T) *stage {
	t.Helper()
	if b := os.Getenv("GOD3_GFX_BACKEND"); b == "" || b == "software" {
		t.Skip("takes minutes on the software backend")
	}
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	s.p.Views[0].Lens.Cut = true // no light of the frame before
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1}),
		Color: mgl32.Vec4{1, 1, 1, 1}, Transform: placed(mgl32.Vec3{0, 0, -10.5}, mgl32.Vec3{20, 20, 1})}}
	return s
}

func placed(at, size mgl32.Vec3) mgl32.Mat4 {
	return mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))
}

func (s *stage) fog(shape gfx.FogShape, at, size mgl32.Vec3, density float32) *gfx.FogVolume {
	s.p.FogVolumes = append(s.p.FogVolumes, gfx.FogVolume{Shape: shape, Transform: placed(at, size), Density: density})
	return &s.p.FogVolumes[len(s.p.FogVolumes)-1]
}

func near(t *testing.T, what string, got, want, off float32) {
	t.Helper()
	if d := got - want; !(d >= -off && d <= off) {
		t.Errorf("%s: %.4f, want %.4f", what, got, want)
	}
}

// A volume that scatters nothing lets through what Beer and Lambert say,
// for each shape, and hides nothing beside it.
func TestFogVolumeThickness(t *testing.T) {
	s := fogStage(t)
	plain := s.draw()
	if s.r.views[0].fogVolumes.atlas != 0 {
		t.Fatal("without volumes there is a grid")
	}
	white := s.hdr()[32*64+32][0]
	if plain.NRGBAAt(2, 32) != plain.NRGBAAt(32, 32) || white < .9 {
		t.Fatalf("the wall is %v", white)
	}
	for shape := range gfx.NumFogShapes {
		s.p.FogVolumes = s.p.FogVolumes[:0]
		s.fog(shape, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{4, 4, 4}, .3)
		s.draw()
		hdr := s.hdr()
		near(t, "through the middle", hdr[32*64+32][0]/white, float32(math.Exp(-1.2)), .06)
		near(t, "beside it", hdr[32*64+1][0]/white, 1, .001)
		if s.r.stats.FogVolumes.Drawn != 1 {
			t.Errorf("drawn %+v", s.r.stats.FogVolumes)
		}
	}
	// Overlapping volumes add up.
	s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{4, 4, 4}, .3)
	s.draw()
	near(t, "through two", s.hdr()[32*64+32][0]/white, float32(math.Exp(-2.4)), .04)
	// In the camera's own volume.
	s.p.FogVolumes = s.p.FogVolumes[:0]
	s.fog(gfx.FogBox, mgl32.Vec3{}, mgl32.Vec3{8, 8, 8}, .3)
	s.draw()
	near(t, "from inside", s.hdr()[32*64+32][0]/white, float32(math.Exp(-1.2)), .06)
	// Behind the wall.
	s.p.FogVolumes = s.p.FogVolumes[:0]
	s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -16}, mgl32.Vec3{4, 4, 4}, 3)
	s.draw()
	near(t, "behind the wall", s.hdr()[32*64+32][0]/white, 1, .02)
}

// What is blended has the fog in front of it over it and no more.
func TestFogVolumeOverBlended(t *testing.T) {
	s := fogStage(t)
	s.p.Instances[0].Material = s.unlit(mgl32.Vec4{0, 0, 0, 1})
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "pane", Alpha: gfx.AlphaBlend, Features: []string{"UNLIT"},
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .999}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	pane := gfx.Instance{Mesh: s.p.Instances[0].Mesh, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}}
	for _, quads := range []bool{false, true} {
		for _, c := range []struct {
			z    float32
			want float64
		}{{-3, 0}, {-9, 1.2}, {-6, .6}} {
			s.p.Instances, s.p.Billboards = s.p.Instances[:1], nil
			if quads {
				s.p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, c.z}, HalfSize: mgl32.Vec2{2, 2}, Color: mgl32.Vec4{1, 1, 1, 1}}}
			} else {
				pane.Transform = placed(mgl32.Vec3{0, 0, c.z}, mgl32.Vec3{4, 4, .01})
				s.p.Instances = append(s.p.Instances, pane)
			}
			s.p.FogVolumes = nil
			s.draw()
			clear := s.hdr()[32*64+32][0]
			s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{4, 4, 4}, .3)
			s.draw()
			if clear < .5 {
				t.Fatalf("quads %v: nothing at %v", quads, c.z)
			}
			near(t, "blended", s.hdr()[32*64+32][0]/clear, float32(math.Exp(-c.want)), .08)
		}
	}
}

// The sun, the moon, a point light and a tube light a volume, and a wall in
// the way of the light leaves it dark. So does the frame's own fog.
func TestFogLights(t *testing.T) {
	for _, volume := range []bool{true, false} {
		for name, set := range map[string]func(p *gfx.FramePacket){
			"sun": func(p *gfx.FramePacket) {
				p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-1, 0, 0}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true}
			},
			"moon": func(p *gfx.FramePacket) {
				p.Moon = gfx.DirectionalLight{Direction: mgl32.Vec3{-1, 0, 0}, Color: mgl32.Vec3{1, 1, 1}, Shadows: true}
			},
			"point": func(p *gfx.FramePacket) {
				p.Lights = []gfx.Light{{Position: mgl32.Vec3{4, 0, -6}, Color: mgl32.Vec3{1, 1, 1}, Intensity: 20, Range: 20, Volumetric: 1, Shadows: true}}
			},
			"tube": func(p *gfx.FramePacket) {
				p.Lights = []gfx.Light{{Type: gfx.LightTube, Position: mgl32.Vec3{4, 0, -6}, Direction: mgl32.Vec3{-1, 0, 0}, Width: 1, Height: .1,
					Color: mgl32.Vec3{1, 1, 1}, Intensity: 20, Range: 20, Volumetric: 1, Shadows: true}}
			},
		} {
			s := fogStage(t)
			s.p.Instances[0].Material = s.unlit(mgl32.Vec4{0, 0, 0, 1})
			s.p.Environment.Sky = gfx.Sky{}
			s.p.Environment.Intensity = 1e-6
			if volume {
				s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{4, 4, 4}, .3).Color = mgl32.Vec3{1, 1, 1}
			} else {
				s.p.Environment.Fog = gfx.VolumetricFog{Density: .1, Steps: 48, Distance: 9, Color: mgl32.Vec3{1e-6, 0, 0}, Sun: 1}
			}
			s.draw()
			dark := meanFog(s)
			set(s.p)
			s.draw()
			lit := meanFog(s)
			s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: s.p.Instances[0].Mesh, Material: s.p.Instances[0].Material,
				Color: mgl32.Vec4{1, 1, 1, 1}, Transform: placed(mgl32.Vec3{3, 0, -5}, mgl32.Vec3{.1, 30, 30})})
			s.draw()
			shaded := meanFog(s)
			if lit < dark+.01 || shaded-dark > .35*(lit-dark) {
				t.Errorf("volume %v, %s: dark %.4f lit %.4f behind a wall %.4f", volume, name, dark, lit, shaded)
			}
		}
	}
}

// meanFog is the brightness in the middle of the picture, tone-mapped.
func meanFog(s *stage) float32 {
	img, sum := s.read(), float32(0)
	for y := 24; y < 40; y++ {
		for x := 24; x < 36; x++ {
			c := img.NRGBAAt(x, y)
			sum += float32(c.G) / 255 / (16 * 12)
		}
	}
	return sum
}

// A still picture stays still while the grid's samples move, and the
// history follows the camera.
func TestFogVolumeSteady(t *testing.T) {
	s := fogStage(t)
	s.p.Views[0].Lens.Cut = false
	v := s.fog(gfx.FogSphere, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{5, 5, 5}, .5)
	v.Color, v.Noise, v.NoiseSize, v.Edge = mgl32.Vec3{.5, .5, .5}, .8, 1, .5
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-1, -1, 0}, Color: mgl32.Vec3{1, 1, 1}}
	s.draw()
	for range 24 {
		s.draw()
	}
	var low, high = float32(2), float32(0)
	for range 9 {
		s.draw()
		c := s.hdr()[32*64+32][0]
		low, high = min(low, c), max(high, c)
	}
	if high-low > .03 {
		t.Errorf("a still picture goes from %v to %v", low, high)
	}
	// A pan of a few degrees a frame leaves no trail beside the volume.
	for i := range 6 {
		s.p.Views[0].View = mgl32.HomogRotate3DY(float32(i) * .08)
		s.draw()
	}
	moving := s.hdr()
	s.p.Views[0].Lens.Cut = true
	s.draw()
	still := s.hdr()
	var off float32
	for i := range moving {
		off += float32(math.Abs(float64(moving[i][0]-still[i][0]))) / float32(len(moving))
	}
	if off > .03 {
		t.Errorf("after a pan the picture is off by %v", off)
	}
}

func TestFogVolumeRank(t *testing.T) {
	s := fogStage(t)
	for i := range gfx.MaxFogVolumes + 7 {
		s.fog(gfx.FogSphere, mgl32.Vec3{0, 0, -2 - .05*float32(i)}, mgl32.Vec3{.5, .5, .5}, .01)
	}
	s.fog(gfx.FogBox, mgl32.Vec3{0, 0, 40}, mgl32.Vec3{1, 1, 1}, 1)                   // behind the camera
	s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -900}, mgl32.Vec3{1, 1, 1}, 1)                 // too far
	s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -3}, mgl32.Vec3{1, 0, 1}, 1)                   // flat
	s.fog(gfx.FogBox, mgl32.Vec3{0, 0, -3}, mgl32.Vec3{1, 1, 1}, float32(math.NaN())) // no number
	s.draw()
	if got := s.r.stats.FogVolumes; got.Drawn != gfx.MaxFogVolumes || got.Overflow != 7 {
		t.Errorf("%+v", got)
	}
	s.p.Environment.FogVolumes.Distance = -1
	if s.r.Render(s.p) == nil {
		t.Error("a negative distance is accepted")
	}
}

// A tube with Volumetric set lights fog. The other area lights do not, and
// the reach of the volumes counts without other fog.
func TestFogLampsOfVolumes(t *testing.T) {
	light := func(typ gfx.LightType, z float32) gfx.Light {
		return gfx.Light{Type: typ, Position: mgl32.Vec3{0, 0, z}, Direction: mgl32.Vec3{0, 0, 1}, Color: mgl32.Vec3{1, 1, 1},
			Intensity: 3, Range: 10, Width: 1, Height: .1, Volumetric: 1}
	}
	lights := []gfx.Light{light(gfx.LightRect, 0), light(gfx.LightTube, 0), light(gfx.LightPoint, 80), light(gfx.LightTube, 200)}
	f := gpuFrame{}
	if fillFogLamps(&f, lights, 4, 0); f.FogLampCount != 0 {
		t.Errorf("%d lamps without fog", f.FogLampCount)
	}
	ids := fillFogLamps(&f, lights, 4, 100)
	if f.FogLampCount != 2 || ids[0] != 1 || ids[1] != 2 || f.FogLamps[0].DirectionType[3] != -1 || f.FogLamps[0].ColorShadow[0] != 3 {
		t.Errorf("%d lamps %v %v", f.FogLampCount, ids[:2], f.FogLamps[0])
	}
}
