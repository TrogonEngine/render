// Command splats frames a Gaussian PLY or .splat cloud and writes a PNG.
// Without -in it renders an original woven trefoil with directional colour.
package main

import (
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
	"github.com/trogonengine/render/wgpu"
)

type vec = mgl32.Vec3

func load(path string) ([]render.Gaussian, error) {
	if path == "" {
		return trefoil(), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ply":
		return render.DecodeGaussianPLY(data)
	case ".splat":
		return render.DecodeSplat(data)
	}
	return nil, fmt.Errorf("expected a .ply or .splat file")
}

// Bound each projected three-sigma contour by a sphere and solve all four
// frustum side inequalities for camera distance at the selected orbit.
func frame(p *gfx.FramePacket, w, h int, yaw, pitch float64) error {
	if len(p.Billboards) == 0 {
		return fmt.Errorf("cloud contains no visible splats")
	}
	lo, hi := p.Billboards[0].Position, p.Billboards[0].Position
	for i := range p.Billboards {
		b := &p.Billboards[i]
		for c, x := range b.Position {
			lo[c] = min(lo[c], x)
			hi[c] = max(hi[c], x)
		}
	}
	center := lo.Mul(.5).Add(hi.Mul(.5))
	yaw *= math.Pi / 180
	pitch *= math.Pi / 180
	back := vec{float32(math.Sin(yaw) * math.Cos(pitch)), float32(math.Sin(pitch)), float32(math.Cos(yaw) * math.Cos(pitch))}
	up := vec{0, 1, 0}
	right := up.Cross(back).Normalize()
	vertical := back.Cross(right)
	const fov = .68
	aspect := float32(w) / float32(h)
	sy := float32(1.1 / math.Tan(fov/2))
	sx := sy / aspect
	rx, ry := float32(math.Sqrt(float64(1+sx*sx))), float32(math.Sqrt(float64(1+sy*sy)))
	var distance float32
	for i := range p.Billboards {
		b := &p.Billboards[i]
		d := b.Position.Sub(center)
		r := 3 * max(b.HalfSize[0], b.HalfSize[1], b.GaussianDepth)
		span := max(mgl32.Abs(d.Dot(right))*sx+r*rx, mgl32.Abs(d.Dot(vertical))*sy+r*ry)
		distance = max(distance, d.Dot(back)+span)
	}
	if !(distance > 0 && distance < math.MaxFloat32) {
		return fmt.Errorf("invalid cloud bounds")
	}
	p.Views = []gfx.View{{Width: uint32(w), Height: uint32(h), View: mgl32.LookAtV(center.Add(back.Mul(distance)), center, up),
		Proj: gfx.PerspectiveReverseZ(fov, aspect, distance*1e-5), Clear: gfx.Color{R: .004, G: .008, B: .016, A: 1}}}
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	return nil
}

func run() (err error) {
	input := flag.String("in", "", "Gaussian PLY or .splat, default is a procedural trefoil")
	out := flag.String("out", "splats.png", "output PNG")
	w := flag.Int("width", 960, "output width in pixels")
	h := flag.Int("height", 800, "output height in pixels")
	yaw := flag.Float64("yaw", 0, "camera orbit around Y in degrees")
	pitch := flag.Float64("pitch", 5, "camera elevation in degrees")
	flag.Parse()
	if *w < 1 || *h < 1 || *w > 16384 || *h > 16384 || int64(*w)*int64(*h) > 1<<26 || !(math.Abs(*pitch) < 90) || !(math.Abs(*yaw) <= 36000) {
		return fmt.Errorf("invalid output size or camera angle")
	}
	if !strings.EqualFold(filepath.Ext(*out), ".png") {
		return fmt.Errorf("output must be a .png file")
	}
	cloud, err := load(*input)
	if err != nil {
		return err
	}
	var p gfx.FramePacket
	if err := render.AppendGaussians(&p, cloud); err != nil {
		return err
	}
	if err := frame(&p, *w, *h, *yaw, *pitch); err != nil {
		return err
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	r, err := render.New(dev, render.Config{AntiAliasing: render.AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true, ShadowSize: 128, ProbeSize: 16})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	if err := r.PrewarmBuiltins(); err != nil {
		return err
	}
	if err := r.PrewarmParticleLooks(gfx.ParticleLook{}); err != nil {
		return err
	}
	if err := r.Render(&p); err != nil {
		return err
	}
	if r.Settled(0).Incomplete {
		return fmt.Errorf("incomplete Gaussian frame")
	}
	img := image.NewNRGBA(image.Rect(0, 0, *w, *h))
	if err := r.ReadView(0, img.Pix); err != nil {
		return err
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	if err := errors.Join(png.Encode(f, img), f.Close()); err != nil {
		return err
	}
	fmt.Printf("%d splats, %s, %s\n", len(p.Billboards), r.Caps().Backend, *out)
	return nil
}

func main() {
	runtime.LockOSThread()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
