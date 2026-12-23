package render_test

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

func TestSurfaceGraphPixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	r, err := render.New(dev, render.Config{ShadowSize: 128, ProbeSize: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m, err := testscene.Upload(r)
	if err != nil {
		t.Fatal(err)
	}
	normal, err := r.UploadTexture(&gfx.TextureData{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{128, 128, 255, 255}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*gfx.SurfaceGraph{{Stochastic: true, Triplanar: true, Detail: .3}, {Parallax: .03, ToonSteps: 6, Outline: .1}, {DirectionalLightmap: true}} {
		s.Nodes = []gfx.PixelNode{{Op: "world_x"}, {Op: "smoothstep", Inputs: []int{1}}}
		s.Outputs = map[string]int{"red": 2}
		desc := gfx.MaterialDesc{Surface: s, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: .75}, Textures: gfx.MaterialTextures{Normal: normal}}
		if s.DirectionalLightmap {
			desc.Textures.Occlusion, desc.Textures.Emissive = normal, normal
			desc.Textures.UV1 = gfx.TexEmissive | gfx.TexOcclusion
			desc.Params.Subsurface = mgl32.Vec3{.0035, .0014, .00065}
		}
		mat, err := r.CreateMaterial(&desc)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmBuiltins(); err != nil {
			t.Fatal(err)
		}
		if err := r.PrewarmMaterials(); err != nil {
			t.Fatal(err)
		}
		p := gfx.FramePacket{Views: []gfx.View{{Target: gfx.TargetOffscreen, Width: 128, Height: 128, View: mgl32.Translate3D(0, 0, -3), Proj: gfx.PerspectiveReverseZ(.95, 1, .1)}}, Instances: []gfx.Instance{{Mesh: m.Cube, Transform: mgl32.Ident4(), Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}}}, Sun: gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{1, 1, 1}}}
		p.Views[0].Lens.SkinDiffusion = s.DirectionalLightmap
		if err := r.Render(&p); err != nil {
			t.Fatal(err)
		}
		pixels := make([]byte, 128*128*4)
		if err := r.ReadView(0, pixels); err != nil {
			t.Fatal(err)
		}
		if l, h := pixels[4*(64*128+25)], pixels[4*(64*128+106)]; int(h)-int(l) < 60 {
			t.Fatalf("red gradient %d to %d", l, h)
		}
	}
}
