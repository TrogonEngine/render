package render

import (
	"bytes"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
	"math"
	"os"
	"testing"
)

func TestWaterChannel(t *testing.T) {
	f := OceanFrame{Channel: []WaterNode{{mgl32.Vec2{-30, 0}, 3, 3}, {mgl32.Vec2{-20, 0}, 4, 2}, {mgl32.Vec2{-10, 0}, 8, 2}, {mgl32.Vec2{}, 5, 0}}}
	if err := f.validate(); err != nil {
		t.Fatal(err)
	}
	if f.Surface(-30, 0) != 3 || f.Surface(-15, 0) != 2 || f.Surface(0, 0) != 0 {
		t.Fatal("levels")
	}
	for i := -3000; i < 1000; i++ {
		x := float32(i) * .01
		if math.Abs(float64(f.Surface(x+.01, 0)-f.Surface(x, 0))) > .01 {
			t.Fatal("seam", x)
		}
	}
	f.Wakes = []Wake{{Radius: .4, Amplitude: .2, Age: 1}}
	if f.Surface(1.4, 0) <= .05 {
		t.Fatal("ring")
	}
	f.Wakes[0].Velocity = mgl32.Vec2{2, 0}
	if f.Surface(-1, .35) < .1 || f.Surface(1, 0) != 0 {
		t.Fatal("wake")
	}
	var w WeatherCycle
	if err := w.Advance(15, Forecast{Rain: 1, Snow: .5, Temperature: -1}); err != nil || w.Puddles == 0 || w.Snow == 0 || w.Wetness != 1 {
		t.Fatal(err, w)
	}
	if err := w.Advance(600, Forecast{Temperature: 25}); err != nil || w.Snow > 0 {
		t.Fatal("melt", w)
	}
}
func TestVulkanCoast(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 128, 128, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, DisableRayTracing: true, DynamicGI: GIConfig{Enabled: true, Quality: "low", Rays: 8, ProbeBudget: 4, Bounces: 1}})
	o, err := s.r.NewOcean(OceanConfig{Radius: 64, Grid: 64, Amplitude: .1})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	p := s.p
	white := mgl32.Vec4{1, 1, 1, 1}
	floor := gfx.Instance{Mesh: s.mesh(testscene.QuadMesh()), Color: white, Transform: mgl32.Translate3D(0, -3, 0).Mul4(mgl32.Scale3D(25, 1, 25))}
	rock := gfx.Instance{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, -1, -5).Mul4(mgl32.Scale3D(2, 2, 2)), Color: white}
	p.Environment.Irradiance = &gfx.IrradianceVolume{Res: [3]int{1, 1, 1}, SH: make([][4][3]float32, 1)}
	var cycle WeatherCycle
	var prev []byte
	var underwater, wet bool
	for i := range 25 {
		a := float32(i) / 24
		storm := max(0, 1-3*mgl32.Abs(a-.45))
		hour := 5 + 14*a
		forecast := Forecast{Hour: hour, Seconds: float64(i) * .25, Rain: storm, Storm: storm, Temperature: 12, Wind: mgl32.Vec2{2, 1}}
		if err := cycle.Advance(2, forecast); err != nil {
			t.Fatal(err)
		}
		p.Instances = []gfx.Instance{floor, rock}
		p.GPUEmitters = nil
		p.Tick = uint64(i) * 15
		p.Frame++
		p.Elapsed = .25
		eye := mgl32.Vec3{0, 1.25 - 2.6*float32(math.Sin(float64(a)*math.Pi)), 2 - a*2}
		p.Views[0].View = mgl32.LookAtV(eye, eye.Add(mgl32.Vec3{0, -.12, -1}), mgl32.Vec3{0, 1, 0})
		cycle.Apply(p, forecast, [2]float64{}, 0)
		f := OceanFrame{Center: mgl32.Vec3{0, 0, eye[2]}, Seconds: forecast.Seconds, Bed: func(x, z float32) float32 { return -3 }, Channel: []WaterNode{{mgl32.Vec2{-16, -2}, 3, 1}, {mgl32.Vec2{-9, -2}, 4, .6}, {mgl32.Vec2{-5, -2}, 5, .6}, {mgl32.Vec2{-3, -2}, 4, 0}}, Wakes: []Wake{{Position: mgl32.Vec2{-2 + 4*a, -3}, Radius: .7, Age: 2, Amplitude: .09, Velocity: mgl32.Vec2{2, 0}}}}
		f.Immerse(p, eye)
		if err := o.Append(p, f); err != nil {
			t.Fatal(err)
		}
		pic := s.draw()
		if bytes.Equal(prev, pic.Pix) {
			t.Fatal("frozen coast", i)
		}
		prev = pic.Pix
		if s.r.frame.Immersion[3] == 1 {
			underwater = true
			if i == 12 {
				c := pic.NRGBAAt(64, 64)
				p.Environment.Climate.Submerged = 0
				unfiltered := s.draw().NRGBAAt(64, 64)
				if c == unfiltered {
					t.Fatal("absorption", c)
				}
				t.Log("underwater and dry comparison", c, unfiltered)
			}
		}
		wet = wet || s.r.frame.Climate[0] > .8 && len(p.GPUEmitters) > 0
		if _, active := s.r.GIProgress(); !active {
			t.Fatal("GI inactive")
		}
	}
	if !underwater || !wet || s.r.frame.Immersion[3] != 0 {
		t.Fatal(underwater, wet)
	}
	t.Log("25 frames, 05:00 to 19:00, peak storm, immersion and exit", cycle)
}

func TestRainAndRetainedWater(t *testing.T) {
	w := WeatherCycle{Wetness: .9, Puddles: .78}
	var packet gfx.FramePacket
	for _, rain := range []float32{.62, 0} {
		w.Apply(&packet, Forecast{Hour: 16, Rain: rain, Seconds: 2}, [2]float64{}, 0)
		var f gpuFrame
		fillClimate(&f, packet.Environment.Climate)
		if f.WaterLight[1] != rain || f.Climate[2] != w.Puddles || f.Climate[3] != 2 {
			t.Fatalf("rain, standing water or clock lost: %v %v", f.WaterLight, f.Climate)
		}
	}
}
