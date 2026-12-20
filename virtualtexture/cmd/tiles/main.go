// Command tiles streams a procedural 16384-square image into a 264-square
// atlas. Each output frame requests three more pages for a cropped quad.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/virtualtexture"
	"github.com/trogonengine/render/wgpu"
)

const tile = 64

func checker(p virtualtexture.Page, dst *image.NRGBA) error {
	for y := -1; y <= tile; y++ {
		for x := -1; x <= tile; x++ {
			a, b := (p.X*tile+x)<<p.Mip, (p.Y*tile+y)<<p.Mip
			col := color.NRGBA{80, 110, 130, 255}
			if p.Mip == 0 {
				col = color.NRGBA{18, 53, 66, 255}
				if (a/16+b/16)%2 == 0 {
					col = color.NRGBA{250, 168, 58, 255}
				}
				if a%64 == 0 || b%64 == 0 {
					col = color.NRGBA{255, 248, 212, 255}
				}
			}
			dst.SetNRGBA(x, y, col)
		}
	}
	return nil
}

func capture(dir string, lit bool) (err error) {
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	r, err := render.New(dev, render.Config{AntiAliasing: render.AAOff, ShadowSize: 256, ProbeSize: 16})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	if err = virtualtexture.Register(r); err != nil {
		return err
	}
	cache, err := virtualtexture.New(virtualtexture.Config{Pages: 256, Tile: tile, Side: 4, Read: checker})
	if err != nil {
		return err
	}
	var binding *virtualtexture.Binding
	if lit {
		binding, err = cache.BindPBR(r, gfx.MaterialDesc{
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .7, Metallic: .1},
		})
	} else {
		binding, err = cache.Bind(r)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, binding.Close()) }()
	const lo, hi = 127.0 / 256, 130.0 / 256
	mesh, err := r.CreateMesh(&gfx.MeshData{Label: "tiles", Format: gfx.MeshPosNormalUVTangent,
		Vertices: []float32{
			-1, -1, 0, 0, 0, 1, lo, hi, 1, 0, 0, 1,
			1, -1, 0, 0, 0, 1, hi, hi, 1, 0, 0, 1,
			1, 1, 0, 0, 0, 1, hi, lo, 1, 0, 0, 1,
			-1, 1, 0, 0, 0, 1, lo, lo, 1, 0, 0, 1,
		}, Indices: []uint32{0, 1, 2, 0, 2, 3}})
	if err != nil {
		return err
	}
	const size = 240
	packet := gfx.FramePacket{Environment: gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true},
		Views:     []gfx.View{{Width: size, Height: size, View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1)}},
		Instances: []gfx.Instance{{Mesh: mesh, Material: binding.Material(), Transform: mgl32.Translate3D(0, 0, -2), Color: mgl32.Vec4{1, 1, 1, 1}}}}
	frames := 4
	if lit {
		packet.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.6, -.4, -1}, Color: mgl32.Vec3{.8, .8, .8}}
		frames += 2
	}
	for i := range frames {
		// The last two lit frames change only illumination. Keep the same
		// page table and atlas to show light response independently of LOD.
		switch i {
		case 4:
			packet.Sun.Direction = mgl32.Vec3{0, 0, 1}
		case 5:
			packet.Lights = []gfx.Light{{Position: mgl32.Vec3{-.5, .5, -1}, Intensity: 1, Range: 3, Color: mgl32.Vec3{0, 1, 0}}}
		}
		packet.Frame++
		stats, err := cache.Update(image.Rect(127*tile, 127*tile, 130*tile, 130*tile), 0, min(3, i*3))
		if err != nil {
			return err
		}
		if err = binding.Sync(); err != nil {
			return err
		}
		deadline := time.Now().Add(time.Minute)
		for {
			if err = r.Render(&packet); err != nil {
				return err
			}
			if !r.Settled(0).Incomplete {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("tiles: renderer did not settle")
			}
			time.Sleep(time.Millisecond)
		}
		if r.Stats().Shaders.ErrorDraws > 0 {
			return errors.New("tiles: shader failed")
		}
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		if err = r.ReadView(0, img.Pix); err != nil {
			return err
		}
		name := filepath.Join(dir, fmt.Sprintf("step-%d.png", i))
		f, err := os.Create(name)
		if err != nil {
			return err
		}
		if err = errors.Join(png.Encode(f, img), f.Close()); err != nil {
			return err
		}
		fmt.Printf("%s %+v\n", name, stats)
	}
	return nil
}

func main() {
	dir := flag.String("out", "tiles", "output directory")
	lit := flag.Bool("lit", false, "use PBR, then turn the sun away and add a green lamp")
	flag.Parse()
	if err := capture(*dir, *lit); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
