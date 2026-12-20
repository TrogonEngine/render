package main

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/dynamicgi"
)

// A single sheet lets the camera, shadow rays and probes see the same
// coverage. Two sides of a thin box would attenuate each path twice.
func partitions(r *render.Renderer, src *dynamicgi.Sources) (map[string]gfx.Instance, error) {
	sheet := &gfx.MeshData{
		Format: gfx.MeshPosNormalUVTangent,
		Vertices: []float32{
			1.5, 0, -2.5, -1, 0, 0, 0, 0, 0, 0, 1, 1,
			1.5, 0, 2.5, -1, 0, 0, 10, 0, 0, 0, 1, 1,
			1.5, 4, 2.5, -1, 0, 0, 10, 8, 0, 0, 1, 1,
			1.5, 4, -2.5, -1, 0, 0, 0, 8, 0, 0, 1, 1,
		}, Indices: []uint32{0, 1, 2, 0, 2, 3},
	}
	id, err := r.CreateMesh(sheet)
	if err != nil {
		return nil, err
	}
	src.Meshes[id] = sheet
	src.Textures = make(map[gfx.TextureID]*gfx.TextureData)
	src.Materials = make(map[gfx.MaterialID]*gfx.MaterialDesc)
	result := make(map[string]gfx.Instance)
	add := func(name string, desc *gfx.MaterialDesc) error {
		mat, err := r.CreateMaterial(desc)
		if err != nil {
			return err
		}
		src.Materials[mat] = desc
		result[name] = gfx.Instance{Mesh: id, Material: mat, Transform: mgl32.Ident4(), Color: mgl32.Vec4{1, 1, 1, 1}}
		return nil
	}
	for _, name := range []string{"cutout", "blend"} {
		const size = 32
		pixels := make([]byte, 0, 4*size*size)
		mode := gfx.AlphaMask
		if name == "blend" {
			mode = gfx.AlphaBlend
		}
		for y := range size {
			for x := range size {
				dx, dy := 2*x+1-size, 2*y+1-size
				hole := dx*dx+dy*dy < 25*25
				alpha := byte(255)
				if hole {
					alpha = 0
				}
				if mode == gfx.AlphaBlend {
					alpha = 160
					if hole {
						alpha = 80
					}
				}
				pixels = append(pixels, 112, 153, 180, alpha)
			}
		}
		data := &gfx.TextureData{Width: size, Height: size, Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{pixels}}
		tex, err := r.UploadTexture(data)
		if err != nil {
			return nil, err
		}
		src.Textures[tex], err = render.GITextureData(data)
		if err != nil {
			return nil, err
		}
		desc := &gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .7}, Alpha: mode, DoubleSided: true, Textures: gfx.MaterialTextures{BaseColor: tex}}
		if err := add(name, desc); err != nil {
			return nil, err
		}
	}
	// Hold coverage, tint and shadow policy constant. A matched interface
	// transmits the ray without bending it, while the second uses glass.
	for _, sample := range []struct {
		name string
		ior  float32
	}{{"matched", 1}, {"glass", 1.5}} {
		desc := &gfx.MaterialDesc{
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.91, .97, 1, .88}, GlassIOR: sample.ior},
			Alpha:  gfx.AlphaBlend, NoCastShadows: true, DoubleSided: true,
		}
		if err := add(sample.name, desc); err != nil {
			return nil, err
		}
	}
	return result, nil
}
