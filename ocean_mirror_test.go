package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestOceanSurfaceAndReflectionLifetime(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	for _, n := range []uint32{1, 63, 4097} {
		if _, err := r.NewOcean(OceanConfig{ReflectionSize: n}); err == nil {
			t.Fatal("unexpected mirror size", n)
		}
	}
	for _, n := range []uint32{0, 256} {
		o, err := r.NewOcean(OceanConfig{ReflectionSize: n, Grid: 64, Radius: 70, Amplitude: .64})
		if err != nil {
			t.Fatal(err)
		}
		m, _ := r.material(o.mat)
		if (m.mirror == nil) != (n == 0) {
			t.Fatal("mirror must be opt-in")
		}
		var target gfx.TextureID
		if n != 0 {
			target = m.mirror.color
		}
		if _, ok := o.HeightAt(0, 0); ok {
			t.Fatal("sample before first frame")
		}
		f := OceanFrame{Center: mgl32.Vec3{3, 9, -8}, Seconds: 2.3}
		if err := o.Append(&gfx.FramePacket{}, f); err != nil {
			t.Fatal(err)
		}
		w := len(o.axis)
		point := func(k int) mgl32.Vec3 { return readStreamVec(o.data[k*meshVertexStride:]).Add(f.Center) }
		k := w * w / 2
		for _, corner := range []int{k + 1, k + w} {
			sample := point(k).Mul(.26).Add(point(corner).Mul(.37)).Add(point(k + w + 1).Mul(.37))
			if y, ok := o.HeightAt(sample[0], sample[2]); !ok || mgl32.Abs(y-sample[1]) > 1e-4 {
				t.Fatalf("wrong triangle height %v: %v %v", sample, y, ok)
			}
		}
		if _, ok := o.HeightAt(300, 300); ok {
			t.Fatal("sample beyond ocean")
		}
		before := point(k)
		f.Waterline = func(x, z float32) float32 { return x - f.Center[0] }
		if err := o.Append(&gfx.FramePacket{}, f); err != nil {
			t.Fatal(err)
		}
		got := readStreamFloat(o.data[k*meshVertexStride+11*4:])
		if point(k) != before || mgl32.Abs(got-f.Waterline(before[0], before[2])) > 1e-5 {
			t.Fatalf("contact must follow the displaced sample without moving it: %v / %v, distance %v", before, point(k), got)
		}
		if err := o.Close(); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.textures[target]; target != 0 && ok {
			t.Fatal("leaked mirror")
		}
	}
}

func TestMirrorClipsAtWaterline(t *testing.T) {
	f := gpuFrame{View: mgl32.LookAtV(mgl32.Vec3{0, 2, 0}, mgl32.Vec3{0, 0, -5}, mgl32.Vec3{0, 1, 0}), Proj: gfx.PerspectiveReverseZ(1, 2, .1), CameraPos: mgl32.Vec4{0, 2, 0, 0}}
	vp := f.Proj.Mul4(f.View)
	reflectCamera(&f, -.25, 512)
	for _, y := range []float32{-1, -.25, .3, 1} {
		p := f.ViewProj.Mul4x1(mgl32.Vec4{1, y, -7, 1})
		q := vp.Mul4x1(mgl32.Vec4{1, -.5 - y, -7, 1})
		if mgl32.Abs(p[0]-mirrorScale*q[0])+mgl32.Abs(p[1]-mirrorScale*q[1])+mgl32.Abs(p[3]-q[3]) > 1e-4 || (p[2] > p[3]+1e-5) != (y < -.25) {
			t.Fatal("reflection or clipping at", y, p, q)
		}
	}
}

func TestVulkanOceanMirror(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 192, 108, Config{AntiAliasing: AAOff, DisableRayTracing: true})
	o, err := s.r.NewOcean(OceanConfig{ReflectionSize: 256, Radius: 80, Grid: 96, Amplitude: .05})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.35, 0}, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{0, 1, 0})
	cube := gfx.Instance{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{4, 0, 0, 1}), Color: mgl32.Vec4{1, 1, 1, 1}}
	for _, x := range []float32{-2, 0, 2} {
		cube.Transform = mgl32.Translate3D(x, 1, -6).Mul4(mgl32.Scale3D(.67, 1, .67))
		p.Instances = append(p.Instances, cube)
	}
	if err := o.Append(p, OceanFrame{}); err != nil {
		t.Fatal(err)
	}
	before := s.draw()
	p.Instances[1].ReflectInWater = true
	after := s.draw()
	changed, outside := 0, 0
	for y := 60; y < 108; y++ {
		for x := 0; x < 192; x++ {
			if int(after.NRGBAAt(x, y).R)-int(before.NRGBAAt(x, y).R) > 18 {
				if x >= 78 && x < 114 {
					changed++
				} else {
					outside++
				}
			}
		}
	}
	if changed < 50 || outside > 10 {
		t.Fatalf("selective reflection changed %d central pixels and %d outside", changed, outside)
	}
}

func TestChannelReflection(t *testing.T) {
	s := newStage(t, 96, 64, Config{AntiAliasing: AAOff, DisableRayTracing: true})
	o, err := s.r.NewOcean(OceanConfig{ReflectionSize: 128, Grid: 64, Radius: 70, Amplitude: .05})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 2, 0}, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{0, 1, 0})
	d := defaultMaterialDesc()
	d.Alpha = gfx.AlphaBlend
	d.Params.BaseColor[3] = .6
	pane, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	p.Instances = []gfx.Instance{{ReflectInWater: true, Mesh: s.mesh(testscene.CubeMesh()), Material: pane, Transform: mgl32.Translate3D(0, 1, -6), Color: mgl32.Vec4{1, 1, 1, 1}}}
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{0, 1, -3}, Intensity: 50, Range: 12, Color: mgl32.Vec3{1, 0, 0}}}
	f := OceanFrame{Channel: []WaterNode{{Center: mgl32.Vec2{0, -8}, Level: .5, Width: 4}, {Center: mgl32.Vec2{0, -2}, Width: 4}}}
	if err = o.Append(p, f); err != nil {
		t.Fatal(err)
	}
	s.draw()
	mat, _ := s.r.material(o.mat)
	if mat.mirror.heights != (mgl32.Vec2{0, .5}) || mat.mirror.upper == nil || s.r.views[0].waterLights.len() != 1 {
		t.Fatal("missing channel lighting")
	}
	count := func() int {
		n := 0
		for _, pass := range s.r.cmds.Passes {
			if pass.Label == "ocean.reflection" {
				n++
			}
		}
		return n
	}
	if count() != 2 {
		t.Fatal("missing second capture", count())
	}
	p.Instances = p.Instances[:1]
	if err = o.Append(p, OceanFrame{}); err != nil {
		t.Fatal(err)
	}
	s.draw()
	if count() != 1 {
		t.Fatal("flat water captured twice")
	}
}
