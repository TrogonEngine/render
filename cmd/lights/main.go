// Command lights draws one small set per kind of light, without and with
// it, side by side as a PNG:
//
//	go run ./cmd/lights -out captures            every scene
//	go run ./cmd/lights -out captures -scene tube
//	go run ./cmd/lights -time                    GPU time at 1920x1080
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
	"github.com/trogonengine/render/wgpu"
)

type vec = mgl32.Vec3

// scene is one set. frame fills a packet that has a view of the given
// shape, with the feature on or off.
type scene struct {
	name  string
	setup func(*render.Config)
	frame func(s *set, p *gfx.FramePacket, on bool)
}

var scenes = []scene{
	{name: "01-projector", setup: slides, frame: projector},
	{name: "02-screen", setup: slides, frame: screen},
	{name: "03-tubes", frame: tubes},
	{name: "04-channels", frame: channels},
	{name: "05-moon", frame: moon},
	{name: "06-capsules", frame: capsules},
	{name: "07-kelvin", frame: kelvin},
}

// set is what the scenes are built from.
type set struct {
	r                                 *render.Renderer
	m                                 testscene.Meshes
	paint, satin, gloss, metal, stone gfx.MaterialID
	rod, pane                         gfx.MeshID
	film                              gfx.MaterialID
	glow                              map[vec]gfx.MaterialID
	eye, at                           vec
	fov                               float32
	figures                           gfx.MeshID
	limbs                             []gfx.JointCapsule
}

func newSet(r *render.Renderer) (*set, error) {
	s := &set{r: r, glow: map[vec]gfx.MaterialID{}}
	var err error
	if s.m, err = testscene.Upload(r); err != nil {
		return nil, err
	}
	if s.m.Sphere, err = r.CreateMesh(testscene.SphereMesh(64, 96)); err != nil {
		return nil, err
	}
	person := figureMesh()
	s.limbs = gfx.FitCapsules(person)
	if s.figures, err = r.CreateMesh(person); err != nil {
		return nil, err
	}
	if s.rod, err = r.CreateMesh(rodMesh()); err != nil {
		return nil, err
	}
	for _, m := range []struct {
		to           *gfx.MaterialID
		label        string
		rough, metal float32
	}{{&s.paint, "paint", .8, 0}, {&s.stone, "stone", .45, 0}, {&s.satin, "satin", .3, 0}, {&s.gloss, "gloss", .1, 0}, {&s.metal, "metal", .22, 1}} {
		if *m.to, err = r.CreateMaterial(&gfx.MaterialDesc{Label: m.label,
			Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: m.rough, Metallic: m.metal}}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// lamp is a material that shows a light's own surface. It casts no shadow.
func (s *set) lamp(color vec) gfx.MaterialID {
	if id, ok := s.glow[color]; ok {
		return id
	}
	id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "lamp", NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: color}})
	if err != nil {
		panic(err)
	}
	s.glow[color] = id
	return id
}

func add(p *gfx.FramePacket, mesh gfx.MeshID, mat gfx.MaterialID, color, at, half vec) *gfx.Instance {
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	return &p.Instances[len(p.Instances)-1]
}

// room is a floor and a back wall with a skirting board.
func (s *set) room(p *gfx.FramePacket) {
	for x := -5; x <= 5; x++ {
		for z := -4; z <= 4; z++ {
			tone := .34 + .05*float32((x+z+20)%2)
			add(p, s.m.Cube, s.satin, vec{tone, tone, 1.05 * tone}, vec{1.5 * float32(x), -.1, 1.5 * float32(z)}, vec{.745, .1, .745})
		}
	}
	add(p, s.m.Cube, s.paint, vec{.55, .55, .58}, vec{0, 3, -5}, vec{9, 3, .1})
	add(p, s.m.Cube, s.satin, vec{.3, .3, .32}, vec{0, .12, -4.86}, vec{9, .12, .05})
}

// figure is a ball on a plinth.
func (s *set) figure(p *gfx.FramePacket, mat gfx.MaterialID, color vec, x, z float32) []*gfx.Instance {
	first := len(p.Instances)
	add(p, s.m.Cube, s.stone, vec{.6, .58, .55}, vec{x, .35, z}, vec{.45, .35, .45})
	add(p, s.m.Cube, s.stone, vec{.6, .58, .55}, vec{x, .74, z}, vec{.55, .04, .55})
	add(p, s.m.Sphere, mat, color, vec{x, 1.38, z}, vec{.6, .6, .6})
	var out []*gfx.Instance
	for i := first; i < len(p.Instances); i++ {
		out = append(out, &p.Instances[i])
	}
	return out
}

func channels(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{0, 2.1, 7}, vec{0, 1.15, 0}, .75
	s.room(p)
	s.figure(p, s.gloss, vec{.8, .8, .8}, -2, 0)
	hero := len(p.Instances)
	s.figure(p, s.gloss, vec{.8, .8, .8}, 0, .4)
	s.figure(p, s.gloss, vec{.8, .8, .8}, 2, 0)
	p.Sun = gfx.DirectionalLight{Direction: vec{.5, -1, -.6}, Color: vec{.30, .34, .42}, Ambient: .25, Shadows: true}
	// Two strong rim lights belong to the figure in the middle.
	for _, side := range []float32{-1, 1} {
		c := vec{1, .42, .12}
		if side > 0 {
			c = vec{.15, .45, 1}
		}
		l := gfx.Light{Type: gfx.LightSpot, Position: vec{side * 3.2, 3.2, 1.8}, Direction: vec{-side * 3.2, -2.1, -1.5},
			Color: c, Intensity: 22, Range: 12, Inner: .5, Outer: .8, Shadows: true, Radius: .1}
		if on {
			l.Channels = 2
		}
		p.Lights = append(p.Lights, l)
	}
	if on {
		for i := range p.Instances {
			p.Instances[i].Channels = 1
		}
		for i := hero; i < hero+3; i++ {
			p.Instances[i].Channels = 3
		}
	}
}

// slides are the pictures of the scenes: a stained-glass window, and a
// flipbook of a sunset on a screen.
func slides(cfg *render.Config) {
	glass := &render.LightImage{Size: 256, Frames: [][]float32{paint(256, stained)}}
	film := &render.LightImage{Size: 128, FPS: 8, Smooth: true}
	const frames = 8
	for f := range frames {
		film.Frames = append(film.Frames, paint(128, func(x, y float64) vec { return sunset(x, y, float64(f)/frames) }))
	}
	cfg.LightImages = []*render.LightImage{glass, film}
}

// paint fills a picture from a function over the unit square, with sixteen
// samples a texel.
func paint(size int, at func(x, y float64) vec) []float32 {
	const n = 4
	px := make([]float32, 0, size*size*3)
	for i := range size * size {
		var sum vec
		for j := range n * n {
			sum = sum.Add(at((float64(i%size)+(float64(j%n)+.5)/n)/float64(size), (float64(i/size)+(float64(j/n)+.5)/n)/float64(size)))
		}
		px = append(px, sum[0]/(n*n), sum[1]/(n*n), sum[2]/(n*n))
	}
	return px
}

// stained is a rose window: rings of panes between leads.
func stained(x, y float64) vec {
	panes := []vec{{.95, .05, .04}, {.04, .2, .95}, {1, .6, .04}, {.03, .55, .16}, {.9, .85, .6}}
	rad, turn := math.Hypot(2*x-1, 2*y-1), math.Atan2(2*y-1, 2*x-1)/(2*math.Pi)+.5
	ring, count := 0, 1.
	switch {
	case rad > .92:
		return vec{}
	case rad > .55:
		ring, count = 2, 16
	case rad > .2:
		ring, count = 1, 8
	}
	cell := math.Floor(turn * count)
	lead := min(math.Abs(rad-.2), math.Abs(rad-.55), math.Abs(rad-.92))
	if count > 1 {
		f := turn*count - cell
		lead = min(lead, min(f, 1-f)/count*2*math.Pi*rad)
	}
	if lead < .016 {
		return vec{}
	}
	return panes[(2*ring+int(cell)*(ring+1))%len(panes)]
}

// sunset is a sun over the sea, its path broken by waves that move with t.
func sunset(x, y, t float64) vec {
	if y > .66 {
		if math.Abs(x-.34) < .05+.12*(y-.66) && math.Sin(90*y+2*math.Pi*t+5*x) > .1 {
			return vec{4, 1.7, .4}
		}
		return vec{.02, .16, .22}
	}
	if math.Hypot((x-.34)*1.78, y-.52) < .114 {
		return vec{9, 5, 1.6}
	}
	v := float32(y)
	return vec{.05, .12, .5}.Mul(1 - v).Add(vec{1.6, .5, .12}.Mul(v * v * 2.2))
}

// projector throws the stained glass through a hazy room, or white light.
func projector(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{-3.6, 2.2, 5.6}, vec{.5, 1.3, -1.6}, .85
	s.room(p)
	s.figure(p, s.paint, vec{.8, .8, .8}, -1.1, -2.2)
	s.figure(p, s.gloss, vec{.75, .75, .75}, 2.6, -2.4)
	p.Sun = gfx.DirectionalLight{Color: vec{.01, .012, .02}, Ambient: 1}
	p.Environment.Fog = gfx.VolumetricFog{Density: .035, Distance: 14, Steps: 40, Color: vec{.004, .005, .008}}
	p.Environment.HalfResolutionAtmosphere = true
	l := gfx.Light{Type: gfx.LightSpot, Position: vec{4.6, 4.6, 2.6}, Direction: vec{-4.0, -3.4, -5.6}, Color: vec{1, .95, .86},
		Intensity: 70, Range: 18, Inner: .40, Outer: .43, Shadows: true, Volumetric: 1.1}
	if on {
		l.Image, l.Intensity = 1, 170
	}
	p.Lights = append(p.Lights, l)
}

// screen is a large display that lights the room with its picture, or with
// its average colour.
func screen(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{0, 2.0, 6.2}, vec{0, 1.35, -1}, .8
	s.room(p)
	s.figure(p, s.paint, vec{.8, .8, .8}, -2.4, -1.6)
	s.figure(p, s.metal, vec{.9, .9, .9}, 2.4, -1.6)
	p.Sun = gfx.DirectionalLight{Color: vec{.012, .012, .016}, Ambient: 1}
	const w, h = 4.4, 2.475
	at := vec{0, 1.75, -4.4}
	add(p, s.m.Cube, s.satin, vec{.03, .03, .03}, at.Sub(vec{0, 0, .1}), vec{w/2 + .06, h/2 + .06, .05})
	l := gfx.Light{Type: gfx.LightRect, Position: at, Direction: vec{0, 0, 1}, Width: w, Height: h, Color: vec{.75, .5, .35}, Intensity: 11, Range: 18, Shadows: true}
	face := s.lamp(vec{.75, .5, .35})
	if on {
		l.Image, l.Color, face = 2, vec{1, 1, 1}, s.film
	}
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.pane, Material: face, Color: mgl32.Vec4{1, 1, 1, 1},
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(w, h, 1))})
	p.Lights = append(p.Lights, l)
}

// filmFace uploads the screen's picture and the pane that shows it.
func (s *set) filmFace(im *render.LightImage) (err error) {
	if s.pane, err = s.r.CreateMesh(&gfx.MeshData{Label: "pane", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}, Vertices: []float32{
		-.5, -.5, 0, 0, 0, 1, 0, 1, 1, 0, 0, 1,
		.5, -.5, 0, 0, 0, 1, 1, 1, 1, 0, 0, 1,
		.5, .5, 0, 0, 0, 1, 1, 0, 1, 0, 0, 1,
		-.5, .5, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1,
	}}); err != nil {
		return err
	}
	const peak = 9
	px := make([]byte, 0, im.Size*im.Size*4)
	for i, v := range im.Frames[0] {
		px = append(px, byte(255*math.Pow(float64(v)/peak, 1/2.2)+.5))
		if i%3 == 2 {
			px = append(px, 255)
		}
	}
	tex, err := s.r.UploadTexture(&gfx.TextureData{Label: "film", Width: uint32(im.Size), Height: uint32(im.Size), Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{px}})
	if err != nil {
		return err
	}
	d := gfx.MaterialDesc{Label: "film", NoCastShadows: true, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: .3, Emissive: vec{peak, peak, peak}.Mul(.6)}}
	d.Textures.Emissive = tex
	s.film, err = s.r.CreateMaterial(&d)
	return err
}

// tubes lights a set with three neon tubes, or with the point lights that
// had to stand in for them.
func tubes(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{0, 1.9, 6.6}, vec{0, 1.35, -1}, .78
	s.room(p)
	s.figure(p, s.metal, vec{.9, .9, .9}, -1.9, -.6)
	s.figure(p, s.satin, vec{.75, .75, .75}, 0, -.2)
	s.figure(p, s.gloss, vec{.75, .75, .75}, 1.9, -.6)
	p.Sun = gfx.DirectionalLight{Color: vec{.015, .015, .02}, Ambient: 1}
	for _, t := range []struct {
		at, along, color vec
		long             float32
	}{
		{vec{-3.7, 1.9, -2.2}, vec{0, 1, 0}, vec{1, .12, .35}, 3.2},
		{vec{0, 3.35, -2.6}, vec{1, 0, 0}, vec{1, .82, .6}, 4.4},
		{vec{3.7, 1.9, -2.2}, vec{0, 1, 0}, vec{.08, .5, 1}, 3.2},
	} {
		const thick = .09
		half := vec{thick / 2, thick / 2, thick / 2}
		for i := range half {
			half[i] += t.along[i] * (t.long - thick) / 2
		}
		l := gfx.Light{Position: t.at, Color: t.color, Intensity: 5, Range: 14, Shadows: true, Radius: thick / 2}
		if on {
			add(p, s.m.Sphere, s.lamp(t.color.Mul(4)), vec{1, 1, 1}, t.at.Add(t.along.Mul(t.long/2-thick/2)), vec{thick / 2, thick / 2, thick / 2})
			add(p, s.m.Sphere, s.lamp(t.color.Mul(4)), vec{1, 1, 1}, t.at.Sub(t.along.Mul(t.long/2-thick/2)), vec{thick / 2, thick / 2, thick / 2})
			add(p, s.rod, s.lamp(t.color.Mul(4)), vec{1, 1, 1}, t.at, vec{1, 1, 1}).Transform = rodAlong(t.at, t.along, t.long-thick, thick/2)
			l.Type, l.Width, l.Height = gfx.LightTube, t.long, thick
			// Its right, which the tube lies along, is up x direction.
			l.Direction = vec{0, 0, 1}
			l.Up = l.Direction.Cross(t.along)
		} else {
			add(p, s.m.Sphere, s.lamp(t.color.Mul(4)), vec{1, 1, 1}, t.at, vec{thick, thick, thick})
		}
		p.Lights = append(p.Lights, l)
	}
}

// rodAlong places the unit rod, one metre along Y, between two points.
func rodAlong(at, along vec, long, radius float32) mgl32.Mat4 {
	return mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.QuatBetweenVectors(vec{0, 1, 0}, along).Mat4()).Mul4(mgl32.Scale3D(radius, long, radius))
}

// rodMesh is a cylinder of radius 1 and height 1 without its ends.
func rodMesh() *gfx.MeshData {
	m := &gfx.MeshData{Label: "rod"}
	const n = 24
	for i := range uint32(n + 1) {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / n)
		x, z := float32(cos), float32(sin)
		m.Vertices = append(m.Vertices, x, -.5, z, x, 0, z, x, .5, z, x, 0, z)
		if i < n {
			a := 2 * i
			m.Indices = append(m.Indices, a, a+1, a+3, a, a+3, a+2)
		}
	}
	return m
}

// moon lights a yard at dusk: the last of the sun from one side, and with
// the feature the moon from the other.
func moon(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{-3.4, 3.2, 7.2}, vec{.2, .9, -.6}, .8
	s.room(p)
	s.figure(p, s.stone, vec{.8, .8, .8}, -2.1, -1.2)
	s.figure(p, s.metal, vec{.9, .9, .9}, .4, .2)
	s.figure(p, s.stone, vec{.8, .8, .8}, 2.8, -1.4)
	for i := range 6 {
		add(p, s.m.Cube, s.stone, vec{.5, .48, .45}, vec{-4.4 + 1.76*float32(i), 1.5, -3.6}, vec{.12, 1.5, .12})
	}
	add(p, s.m.Cube, s.stone, vec{.5, .48, .45}, vec{0, 3.1, -3.6}, vec{4.8, .1, .2})
	p.Sun = gfx.DirectionalLight{Direction: vec{-1.5, -.62, -.8}, Color: vec{1.9, .72, .24}, Ambient: .05, Shadows: true, ShadowDistance: 24}
	if on {
		p.Moon = gfx.DirectionalLight{Direction: vec{1.1, -1.5, -.9}, Color: vec{.16, .26, .55}, Shadows: true}
	}
}

// kelvin hangs six lamps of one strength over a wall, 1900 K to 10000 K.
func kelvin(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{0, 1.9, 8}, vec{0, 1.55, 0}, .72
	s.room(p)
	p.Sun = gfx.DirectionalLight{Color: vec{.02, .02, .02}, Ambient: 1}
	for i, k := range []float32{1900, 2700, 4000, 5000, 6500, 10000} {
		x := 1.7 * (float32(i) - 2.5)
		tint := vec{1, 1, 1}
		if on {
			tint = gfx.KelvinRGB(k)
		}
		add(p, s.m.Sphere, s.satin, vec{.75, .75, .75}, vec{x, .5, -2.6}, vec{.5, .5, .5})
		add(p, s.m.Sphere, s.lamp(tint.Mul(1.5)), vec{1, 1, 1}, vec{x, 2.9, -3.6}, vec{.13, .13, .13})
		add(p, s.m.Cube, s.metal, vec{.2, .2, .2}, vec{x, 4.6, -3.6}, vec{.012, 1.6, .012})
		p.Lights = append(p.Lights, gfx.Light{Position: vec{x, 2.9, -3.6}, Color: tint, Intensity: 1.6, Range: 9, Shadows: false, Radius: .13})
	}
}

func (s *set) packet(sc *scene, w, h uint32, on bool) *gfx.FramePacket {
	p := &gfx.FramePacket{}
	p.Environment = gfx.Environment{Bloom: .05}
	sc.frame(s, p, on)
	p.Views = []gfx.View{{Width: w, Height: h, View: mgl32.LookAtV(s.eye, s.at, vec{0, 1, 0}),
		Proj: gfx.PerspectiveReverseZ(s.fov, float32(w)/float32(h), .1)}}
	return p
}

// settle renders until every pipeline and texture is in place, and then the
// frames that temporal filters need.
func settle(r *render.Renderer, p *gfx.FramePacket) error {
	deadline := time.Now().Add(60 * time.Second)
	for more := 24; more > 0; {
		p.Frame++
		if err := r.Render(p); err != nil {
			return err
		}
		if s := r.Settled(0); !s.Incomplete && s.PendingPipelines == 0 && s.PendingProbes == 0 {
			more--
		} else if time.Now().After(deadline) {
			return errors.New("pipelines did not settle")
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	return nil
}

func open(sc *scene) (*set, func() error, error) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(cmp.Or(os.Getenv("GOD3_GFX_BACKEND"), "vulkan"))})
	if err != nil {
		return nil, nil, err
	}
	cfg := render.Config{ShadowSize: 2048, ProbeSize: 64, AntiAliasing: render.AATemporal}
	if sc.setup != nil {
		sc.setup(&cfg)
	}
	r, err := render.New(dev, cfg)
	if err != nil {
		return nil, nil, errors.Join(err, dev.Close())
	}
	done := func() error { return errors.Join(r.Close(), dev.Close()) }
	if err := r.PrewarmBuiltins(); err != nil {
		return nil, nil, errors.Join(err, done())
	}
	s, err := newSet(r)
	if err == nil && len(cfg.LightImages) > 1 {
		err = s.filmFace(cfg.LightImages[1])
	}
	if err != nil {
		return nil, nil, errors.Join(err, done())
	}
	return s, done, nil
}

func picture(sc *scene, dir string) (err error) {
	s, done, err := open(sc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	const w, h = 1280, 720
	both := image.NewNRGBA(image.Rect(0, 0, 2*w+8, h))
	for i, on := range []bool{false, true} {
		p := s.packet(sc, w, h, on)
		if err := settle(s.r, p); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		if err := s.r.ReadView(0, img.Pix); err != nil {
			return err
		}
		draw.Draw(both, image.Rect(i*(w+8), 0, i*(w+8)+w, h), img, image.Point{}, draw.Src)
	}
	f, err := os.Create(filepath.Join(dir, sc.name+".png"))
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(f, both), f.Close())
}

// measure prints the median GPU time of a frame without and with the
// feature, and of the passes it changes.
func measure(sc *scene) (err error) {
	s, done, err := open(sc)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, done()) }()
	var passes [2]map[string]float64
	var names []string
	for i, on := range []bool{false, true} {
		p := s.packet(sc, 1920, 1080, on)
		if err := settle(s.r, p); err != nil {
			return err
		}
		times := map[string][]float64{}
		for range 41 {
			p.Frame++
			got, err := s.r.ProfileFrame(p)
			if err != nil {
				return err
			}
			total := 0.
			for _, x := range got {
				ms := x.GPU.Seconds() * 1000
				times[x.Name] = append(times[x.Name], ms)
				total += ms
			}
			times["frame"] = append(times["frame"], total)
		}
		passes[i] = map[string]float64{}
		for name, t := range times {
			slices.Sort(t)
			passes[i][name] = t[len(t)/2]
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	for _, name := range names {
		a, b := passes[0][name], passes[1][name]
		if name == "frame" || math.Abs(a-b) > .02 {
			fmt.Printf("%-14s %-16s %6.2f -> %6.2f ms\n", sc.name, name, a, b)
		}
	}
	return nil
}

func run() error {
	out := flag.String("out", "", "directory for the pictures")
	only := flag.String("scene", "", "the one scene to draw")
	times := flag.Bool("time", false, "print GPU times at 1920x1080")
	flag.Parse()
	if *out == "" && !*times {
		return errors.New("give -out or -time")
	}
	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
	}
	found := false
	for i := range scenes {
		sc := &scenes[i]
		if !strings.HasSuffix(sc.name, *only) {
			continue
		}
		found = true
		if *out != "" {
			if err := picture(sc, *out); err != nil {
				return err
			}
		}
		if *times {
			if err := measure(sc); err != nil {
				return err
			}
		}
	}
	if !found {
		return fmt.Errorf("no scene %q", *only)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
