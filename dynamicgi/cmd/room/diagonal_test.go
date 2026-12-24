package main

import (
	"image"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
)

func TestVulkanDiagonalPartition(t *testing.T) { checkDiagonalPartition(t, gfx.BackendVulkan) }
func TestDX12DiagonalPartition(t *testing.T)   { checkDiagonalPartition(t, gfx.BackendDX12) }
func TestMetalDiagonalPartition(t *testing.T)  { checkDiagonalPartition(t, gfx.BackendMetal) }

// A vertical partition at x+z=0.8 separates an emissive cube from a white
// floor. Both samples lie in the same grid cell. A check of just x or z
// sees no blocker between the bright origin probe and the far sample.
func checkDiagonalPartition(t *testing.T, backend gfx.Backend) {
	d := openRoom(t, roomOptions{direct: true, rays: "off", gi: "automatic", bounces: 1}, backend)
	r, err := render.New(d, render.Config{ShadowSize: 64, ProbeSize: 16, AntiAliasing: render.AAOff, DynamicGI: render.GIConfig{Enabled: true, Quality: "low", Rays: 128, Bounces: 1, ProbeBudget: 256}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	cube, err := r.CreateMesh(testscene.CubeMesh())
	if err != nil {
		t.Fatal(err)
	}
	lamp, err := r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Emissive: vec{4, 4, 4}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmMaterials(); err != nil {
		t.Fatal(err)
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	p := gfx.FramePacket{
		Views:       []gfx.View{{Target: gfx.TargetOffscreen, Width: 64, Height: 64, Proj: gfx.PerspectiveReverseZ(.2, 1, .1)}},
		Environment: gfx.Environment{NoBloom: true, NoAO: true, Irradiance: &gfx.IrradianceVolume{Min: vec{-3, -.1, -3}, Max: vec{3, 1.9, 3}, Res: [3]int{1, 1, 1}, SH: make([][4][3]float32, 1)}},
		Instances: []gfx.Instance{
			{Mesh: cube, Color: white, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(5, .1, 5))},
			{Mesh: cube, Color: white, Material: lamp, Transform: mgl32.Translate3D(-.8, 2, -.8).Mul4(mgl32.Scale3D(.65, .65, .65))},
		},
	}
	sample := func(t *testing.T, x, z float32) int {
		t.Helper()
		p.Views[0].View = mgl32.LookAtV(vec{x, 3, z}, vec{x, 0, z}, vec{0, 0, -1})
		for range 32 {
			if err := r.Render(&p); err != nil {
				t.Fatal(err)
			}
		}
		if left, active := r.GIProgress(); left != 0 || !active || r.Settled(0).Incomplete {
			t.Fatalf("incomplete GI %d active %t", left, active)
		}
		img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
		if err := r.ReadView(0, img.Pix); err != nil {
			t.Fatal(err)
		}
		if state := r.Settled(0); !state.Settled {
			t.Fatalf("unfinished partition after readback: %+v", state)
		}
		return int(img.NRGBAAt(32, 32).R)
	}

	partition := gfx.Instance{Mesh: cube, Color: white, Transform: mgl32.Translate3D(.4, 2, .4).
		Mul4(mgl32.HomogRotate3DY(math.Pi / 4)).Mul4(mgl32.Scale3D(7, 3, .01))}
	// The nearer perpendicular wall at x-z=0.7 stays in place even
	// when the original partition is removed. Keeping only the closest
	// plane allows light to leak through the farther wall at x+z=0.8.
	corner := gfx.Instance{Mesh: cube, Color: white, Transform: mgl32.Translate3D(.35, 2, -.35).
		Mul4(mgl32.HomogRotate3DY(-math.Pi / 4)).Mul4(mgl32.Scale3D(7, 3, .01))}

	check := func(t *testing.T, sides ...float32) {
		t.Helper()
		p.Instances = append(p.Instances, partition)
		near, far := sample(t, .25, .25), sample(t, .58, .58)
		for _, x := range sides {
			if side := sample(t, x, -x); side > 2 {
				t.Errorf("light leaked through side wall at x=%g: %d", x, side)
			}
		}
		p.Instances = p.Instances[:len(p.Instances)-1]
		open := sample(t, .58, .58)
		t.Logf("diagonal partition: bright %d, dark %d, reopened %d", near, far, open)
		if near < 40 || far > 2 || open < 40 {
			t.Fatal("unexpected illumination at partition")
		}
	}
	t.Run("single", func(t *testing.T) { check(t) })
	t.Run("corner", func(t *testing.T) {
		// Keep the entire emitter on the lit side of both walls.
		p.Instances[1].Transform = mgl32.Translate3D(-1.2, 2, -.55).Mul4(mgl32.Scale3D(.65, .65, .65))
		p.Instances = append(p.Instances[:2], corner)
		check(t, .53)
	})

	t.Run("alcove", func(t *testing.T) {
		// The lamp is centered between two side walls at x-z=±0.7.
		// Both are nearer to the origin probe than the end wall at
		// x+z=0.8. Removing only the end wall should relight the floor.
		opposite := corner
		opposite.Transform = mgl32.Translate3D(-.7, 0, .7).Mul4(corner.Transform)
		p.Instances[1].Transform = mgl32.Translate3D(-.65, 2, -.65).Mul4(mgl32.Scale3D(.32, .65, .32))
		p.Instances = append(p.Instances[:2], corner, opposite)
		check(t, .53, -.53)
	})
}
