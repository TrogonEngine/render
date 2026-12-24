package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
)

func TestInput(t *testing.T) {
	const single = `ply
format ascii 1.0
element vertex 1
property float x
property float y
property float z
property float f_dc_0
property float f_dc_1
property float f_dc_2
property float opacity
property float scale_0
property float scale_1
property float scale_2
property float rot_0
property float rot_1
property float rot_2
property float rot_3
end_header
0 0 0 1 0 -1 6 -1 -2 -3 1 0 0 0
`
	dir := t.TempDir()
	path := filepath.Join(dir, "test.PLY")
	if err := os.WriteFile(path, []byte(single), 0600); err != nil {
		t.Fatal(err)
	}
	cloud, err := load(path)
	if err != nil || len(cloud) != 1 || len(cloud[0].SH) != 1 {
		t.Fatal(cloud, err)
	}
	path = filepath.Join(dir, "test.splat")
	if err := os.WriteFile(path, []byte(single), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(path); err == nil {
		t.Fatal("invalid splat accepted")
	}
}

func TestFrame(t *testing.T) {
	var packet gfx.FramePacket
	if frame(&packet, 32, 32, 0, 0) == nil {
		t.Fatal("empty scene")
	}
	if err := render.AppendGaussians(&packet, trefoil()); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]int{{640, 480}, {480, 640}} {
		for _, angle := range []float64{0, 62, 177} {
			if err := frame(&packet, size[0], size[1], angle, -21); err != nil {
				t.Fatal(err)
			}
			view := packet.Views[0]
			vp := view.Proj.Mul4(view.View)
			for _, b := range packet.Billboards {
				for _, axis := range []vec{b.Right.Mul(b.HalfSize[0]), b.Up.Mul(b.HalfSize[1]), b.Right.Cross(b.Up).Mul(b.GaussianDepth)} {
					for _, s := range []float32{-3, 3} {
						clip := vp.Mul4x1(b.Position.Add(axis.Mul(s)).Vec4(1))
						if !(clip[3] > 0 && math.Abs(float64(clip[0]/clip[3])) <= 1 && math.Abs(float64(clip[1]/clip[3])) <= 1 && clip[2] > 0 && clip[2] <= clip[3]) {
							t.Fatal("clipped contour", size, angle, clip)
						}
					}
				}
			}
		}
	}
}
