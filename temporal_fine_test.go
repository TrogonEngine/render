package render

import (
	"image"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// Compare corresponding pixels on consecutive frames during a constant
// one-pixel pan. Accumulate contrast too so erasing the lines cannot pass.
func TestVulkanTemporalFineDetails(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	const w, h = 192, 160
	s := newStage(t, w, h, Config{Preset: "Default", AntiAliasing: AATemporal, SampleCoverage: true, NoBackgroundPrewarm: true})
	r, p := s.r, s.p
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{1, 1, 1}}
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	mesh := standardOf(quad)
	for i := range 4 {
		mesh.Vertices[i*12+6] = float32(i % 2)
		mesh.Vertices[i*12+7] = float32(i / 2)
	}
	panel := s.mesh(mesh)
	unit := float32(4) / (w * p.Views[0].Proj[0])
	pose := func(x, y, width, height float32) mgl32.Mat4 {
		return mgl32.Translate3D((x-w/2)*unit, (h/2-y)*unit, -2).Mul4(mgl32.Scale3D(unit*width*.5, unit*height*.5, unit))
	}
	add := func(mat gfx.MaterialID, model mgl32.Mat4) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: panel, Transform: model, Material: mat, Color: white, MotionID: uint64(len(p.Instances) + 1)})
	}
	line := s.unlit(mgl32.Vec4{.5, .5, .5, 1})
	mask := func(strands bool) gfx.MaterialID {
		pix := make([]byte, 32*32*4)
		for y := range 32 {
			for x := range 32 {
				u, v := float64(x)-15.5, float64(y)-15.5
				inside := math.Abs(u-v*.45) < (1-v*v/256)*8
				if strands {
					inside = (x+y/6)%6 < 2
				}
				i := 4 * (y*32 + x)
				pix[i], pix[i+1], pix[i+2] = 255, 255, 255
				if inside {
					pix[i+3] = 255
				}
			}
		}
		tex, err := r.UploadTexture(&gfx.TextureData{Width: 32, Height: 32, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{pix}})
		if err != nil {
			t.Fatal(err)
		}
		d := defaultMaterialDesc()
		d.Features = []string{"UNLIT"}
		d.Alpha, d.Params.AlphaCutoff, d.Textures.BaseColor = gfx.AlphaMask, .5, tex
		id, err := r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	leaf, hair := mask(false), mask(true)
	for x := float32(36); x < 164; x += 16 {
		add(leaf, pose(x, 16, 14, 26))
		add(hair, pose(x, 80, 15, 24))
	}
	add(s.unlit(mgl32.Vec4{0, 0, 0, 1}), pose(96, 112, 180, 30))
	for x := float32(32.25); x < 166; x += 5.25 {
		add(line, pose(x, 48, .7, 24))
		p.Decals = append(p.Decals, gfx.Decal{Material: line, Color: white, Transform: pose(x, 112, 1.2, 24)})
	}
	sphere := s.mesh(testscene.SphereMesh(12, 20))
	d := defaultMaterialDesc()
	d.Params.Metallic, d.Params.Roughness = 1, .06
	metal, err := r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	for x := float32(36); x < 164; x += 24 {
		tr := pose(x, 144, 19, 19)
		tr[10] *= 9.5
		p.Instances = append(p.Instances, gfx.Instance{Mesh: sphere, Transform: tr, Material: metal, Color: white})
	}
	capture := func(mode AntiAliasing) (change, brightness [5]float64) {
		if err := r.SetAntiAliasing(mode); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		var old *image.NRGBA
		for i := range 24 {
			p.Frame++
			p.Views[0].Lens.Cut = i == 0
			p.Views[0].View = mgl32.Translate3D(float32(i)*unit, 0, 0)
			img := s.draw()
			if i >= 8 {
				for row := range 5 {
					for y := row*32 + 6; y < row*32+26; y++ {
						for x := 32 + i; x < 160+i; x++ {
							a := float64(img.NRGBAAt(x, y).R)
							b := float64(old.NRGBAAt(x-1, y).R)
							change[row] += math.Abs(a-b) / (128 * 20 * 16)
							brightness[row] += a / (128 * 20 * 16)
						}
					}
				}
			}
			old = img
		}
		return
	}
	base, lit := capture(AATemporal)
	stable, light := capture(AATemporal4x)
	for i, name := range []string{"leaves", "wires", "hair cards", "decals", "highlights"} {
		t.Logf("%s change %.3f -> %.3f, brightness %.2f -> %.2f", name, base[i], stable[i], lit[i], light[i])
		if light[i] < 1 || light[i] < .7*lit[i] || stable[i] >= base[i] {
			t.Errorf("unstable %s", name)
		}
	}
}
