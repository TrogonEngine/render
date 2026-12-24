// Command prism compares fixed-index RGB and spectral reference captures
// of the same glass objects, with identical geometry, camera and random seeds.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

type vec = mgl32.Vec3

// A narrow white ring and vertical slits give the prism sharp edges to
// disperse. All highlights come from geometry in the path-traced scene.
func ring() *gfx.MeshData {
	m := &gfx.MeshData{Label: "light ring"}
	const segments = 192
	for i := uint32(0); i < segments; i++ {
		s, c := math.Sincos(2 * math.Pi * float64(i) / segments)
		for _, radius := range []float32{.973, 1} {
			m.Vertices = append(m.Vertices, radius*float32(c), radius*float32(s), 0, 0, 0, 1)
		}
		a, b := 2*i, 2*((i+1)%segments)
		m.Indices = append(m.Indices, a, a+1, b+1, a, b+1, b)
	}
	return m
}

// Backlight the glass with a smooth blue studio backdrop.
func backdrop(r *render.Renderer, p *gfx.FramePacket) error {
	const n = 128
	pixels := make([]byte, 4*n*n)
	for y := range n {
		for x := range n {
			u, v := float64(x)/n-.62, float64(y)/n-.25
			a := math.Exp(-22*u*u - 9*v*v)
			i := 4 * (y*n + x)
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(1+48*a), byte(3+100*a), byte(8+180*a), 255
		}
	}
	id, err := r.UploadTexture(&gfx.TextureData{Width: n, Height: n, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{pixels}})
	if err != nil {
		return err
	}
	material, err := r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Emissive: vec{1, 1, 1}}, Textures: gfx.MaterialTextures{Emissive: id}})
	if err != nil {
		return err
	}
	mesh, err := r.CreateMesh(&gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Vertices: []float32{
		-8, -2, -5, 0, 0, 1, 0, 0, 1, 0, 0, 1, 8, -2, -5, 0, 0, 1, 1, 0, 1, 0, 0, 1,
		8, 8, -5, 0, 0, 1, 1, 1, 1, 0, 0, 1, -8, 8, -5, 0, 0, 1, 0, 1, 1, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
	if err != nil {
		return err
	}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Color: mgl32.Vec4{1, 1, 1, 1}, Material: material, Transform: mgl32.Ident4()})
	return nil
}

func scene(r *render.Renderer, w, h int, abbe float32) (*gfx.FramePacket, error) {
	p := &gfx.FramePacket{Environment: gfx.Environment{NoAO: true, NoBloom: true, NoContactShadows: true}}
	p.Views = []gfx.View{{Width: uint32(w), Height: uint32(h),
		View: mgl32.LookAtV(vec{-3.2, 4.2, 7.1}, vec{0, 1.1, .1}, vec{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(.51, float32(w)/float32(h), .05)}}
	white := mgl32.Vec4{1, 1, 1, 1}
	glass := gfx.MaterialParams{BaseColor: white, GlassIOR: 1.55, Optics: gfx.MaterialOptics{SolidGlass: true, AbbeNumber: abbe}, Absorption: vec{.055, .018, .009}}
	light := func(c vec) gfx.MaterialParams {
		return gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Emissive: c}
	}
	bright := light(vec{3.6, 3.6, 3.6})
	floor := gfx.MaterialParams{BaseColor: mgl32.Vec4{.23, .27, .35, 1}, Metallic: 1, Roughness: .13}
	cube := testscene.CubeMesh()
	meshes := make(map[*gfx.MeshData]gfx.MeshID)
	materials := make(map[gfx.MaterialParams]gfx.MaterialID)
	add := func(shape *gfx.MeshData, params gfx.MaterialParams, pos, scale vec, angle float32) error {
		mesh, ok := meshes[shape]
		var err error
		if !ok {
			mesh, err = r.CreateMesh(shape)
			if err != nil {
				return err
			}
			meshes[shape] = mesh
		}
		mat, ok := materials[params]
		if !ok {
			desc := gfx.MaterialDesc{Params: params}
			if params.GlassIOR != 0 {
				desc.Alpha = gfx.AlphaBlend
			}
			mat, err = r.CreateMaterial(&desc)
			if err != nil {
				return err
			}
			materials[params] = mat
		}
		transform := mgl32.Translate3D(pos[0], pos[1], pos[2]).Mul4(mgl32.HomogRotate3DY(angle)).Mul4(mgl32.Scale3D(scale[0], scale[1], scale[2]))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: white, Transform: transform})
		return nil
	}
	if err := errors.Join(
		add(testscene.PrismMesh(), glass, vec{-.55, 1.18, .43}, vec{.88, 1.18, 1.08}, .32),
		add(testscene.SphereMesh(48, 96), glass, vec{1.08, .85, .58}, vec{.85, .85, .85}, 0),
		add(cube, floor, vec{0, -.1, 0}, vec{14, .1, 14}, 0),
		backdrop(r, p),
		add(cube, light(vec{1.7, 2.2, 2.7}), vec{5.4, 1.7, 8}, vec{2.4, 2, .1}, 0),
		add(cube, light(vec{2.4, 2.2, 1.9}), vec{-3, 2, 8}, vec{1, 2, .1}, 0),
		add(ring(), bright, vec{2.4, 1.34, -3.15}, vec{1.14, 1.14, 1}, 0),
		add(cube, light(vec{1.2, 2.4, 3.8}), vec{-4.8, 2, 1}, vec{.05, 2, 1.7}, 0),
		add(cube, light(vec{4.5, 3.3, 1.95}), vec{5.2, 2, .4}, vec{.05, 2, .55}, 0),
		add(cube, light(vec{3.8, 4, 4.5}), vec{0, 5, -.5}, vec{3, .02, .6}, 0),
	); err != nil {
		return nil, err
	}
	for _, x := range []float32{-1.28, -.38, .52} {
		if err := add(cube, bright, vec{x, 1.20, -3.2}, vec{.065, 1.20, .01}, 0); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func display(v float32) byte {
	x := float64(max(v, 0))
	x = x / (1 + x)
	if x <= .0031308 {
		x *= 12.92
	} else {
		x = 1.055*math.Pow(x, 1.0/2.4) - .055
	}
	return byte(x*255 + .5)
}

func run() (err error) {
	out := flag.String("out", "prism.png", "output PNG, RGB on the left and spectral on the right")
	w := flag.Int("width", 640, "width per view in pixels")
	samples := flag.Int("samples", 256, "paths per pixel, a multiple of 16")
	abbe := flag.Float64("abbe", 18, "glass Abbe number, zero disables dispersion")
	flag.Parse()
	if *w < 16 || *w > 4096 || *samples < 16 || *samples > 1024 || *samples%16 != 0 || !(*abbe >= 0 && *abbe <= math.MaxFloat32) || !strings.EqualFold(filepath.Ext(*out), ".png") {
		return fmt.Errorf("expected a PNG, width 16–4096, 16–1024 samples in multiples of 16 and a nonnegative Abbe number")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")), NoFallback: true})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	r, err := render.New(dev, render.Config{NoBackgroundPrewarm: true, HardwareRayQueries: true, AntiAliasing: render.AAOff, ShadowSize: 128, ProbeSize: 16})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	h := *w * 4 / 5
	p, err := scene(r, *w, h, float32(*abbe))
	if err != nil {
		return err
	}
	if err = r.PrewarmBuiltins(); err != nil {
		return err
	}
	if err = r.PrewarmMaterials(); err != nil {
		return err
	}
	img := image.NewNRGBA(image.Rect(0, 0, 2*(*w), h))
	for side := range 2 {
		p.Frame++
		f, err := r.TraceReference(context.Background(), p, render.ReferenceSettings{Spectral: side == 1, Samples: *samples, Bounces: 8, Seed: 120, ResetHistory: true})
		if err != nil {
			return err
		}
		for i, v := range f.Pixels {
			j := img.PixOffset(side*(*w)+i%(*w), i/(*w))
			color := v.Beauty()
			for k, c := range color {
				img.Pix[j+k] = display(c)
			}
			img.Pix[j+3] = 255
		}
	}
	file, err := os.Create(*out)
	if err != nil {
		return err
	}
	if err = errors.Join(png.Encode(file, img), file.Close()); err != nil {
		return err
	}
	fmt.Printf("%s, %d samples, Vd %.2f, %s\n", r.Caps().Adapter, *samples, *abbe, *out)
	return nil
}

func main() {
	runtime.LockOSThread()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
