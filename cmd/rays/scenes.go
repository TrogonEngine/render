package main

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
)

type vec = mgl32.Vec3

// builder adds objects to a packet and shares their meshes and materials.
type builder struct {
	r         *render.Renderer
	p         *gfx.FramePacket
	meshes    map[string]gfx.MeshID
	materials map[string]gfx.MaterialID
	err       error
}

func (b *builder) mesh(name string, make func() *gfx.MeshData) gfx.MeshID {
	id, ok := b.meshes[name]
	if !ok && b.err == nil {
		if id, b.err = b.r.CreateMesh(make()); b.err == nil {
			b.meshes[name] = id
		}
	}
	return id
}

func (b *builder) material(d gfx.MaterialDesc) gfx.MaterialID {
	key := fmt.Sprintf("%+v", d)
	id, ok := b.materials[key]
	if !ok && b.err == nil {
		if d.Params.GlassIOR != 0 {
			d.Alpha = gfx.AlphaBlend
		}
		if id, b.err = b.r.CreateMaterial(&d); b.err == nil {
			b.materials[key] = id
		}
	}
	return id
}

func (b *builder) add(mesh gfx.MeshID, m gfx.MaterialParams, pos, size vec, turn mgl32.Mat4) {
	b.addMaterial(mesh, b.material(gfx.MaterialDesc{Params: m}), pos, size, turn)
}

func (b *builder) addMaterial(mesh gfx.MeshID, m gfx.MaterialID, pos, size vec, turn mgl32.Mat4) {
	b.p.Instances = append(b.p.Instances, gfx.Instance{Mesh: mesh, Material: m, Color: mgl32.Vec4{1, 1, 1, 1}, MotionID: uint64(len(b.p.Instances) + 1),
		Transform: mgl32.Translate3D(pos[0], pos[1], pos[2]).Mul4(turn).Mul4(mgl32.Scale3D(size[0], size[1], size[2]))})
}

func (b *builder) cube() gfx.MeshID { return b.mesh("cube", testscene.CubeMesh) }
func (b *builder) ball() gfx.MeshID {
	return b.mesh("ball", func() *gfx.MeshData { return testscene.SphereMesh(64, 128) })
}

var still = mgl32.Ident4()

func matte(r, g, b, rough float32) gfx.MaterialParams {
	return gfx.MaterialParams{BaseColor: mgl32.Vec4{r, g, b, 1}, Roughness: rough}
}

func metal(r, g, b, rough float32) gfx.MaterialParams {
	return gfx.MaterialParams{BaseColor: mgl32.Vec4{r, g, b, 1}, Roughness: rough, Metallic: 1}
}

func glow(r, g, b float32) gfx.MaterialParams {
	return gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Emissive: vec{r, g, b}, Roughness: 1}
}

func glass(ior, abbe float32, absorb vec) gfx.MaterialParams {
	return gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, GlassIOR: ior, Roughness: .045, Absorption: absorb, Thickness: .8, // for the raster view
		Optics: gfx.MaterialOptics{SolidGlass: true, AbbeNumber: abbe}}
}

// lathe turns a profile of radius and height around the vertical axis.
func lathe(profile [][2]float32, closed bool) *gfx.MeshData {
	m := &gfx.MeshData{}
	const segments = 160
	n := len(profile)
	at := func(i int) mgl32.Vec2 {
		if closed {
			i = (i + n) % n
		}
		return mgl32.Vec2(profile[max(0, min(n-1, i))])
	}
	for i := range n {
		along := at(i + 1).Sub(at(i - 1))
		normal := mgl32.Vec2{along[1], -along[0]}.Normalize()
		for s := range segments + 1 {
			sin, cos := math.Sincos(2 * math.Pi * float64(s) / segments)
			x, z := float32(cos), float32(sin)
			m.Vertices = append(m.Vertices, profile[i][0]*x, profile[i][1], profile[i][0]*z, normal[0]*x, normal[1], normal[0]*z)
		}
	}
	rows := n - 1
	if closed {
		rows = n
	}
	for i := range rows {
		for s := range uint32(segments) {
			a, b := uint32(i)*(segments+1)+s, uint32((i+1)%n)*(segments+1)+s
			m.Indices = append(m.Indices, a, b, a+1, a+1, b, b+1)
		}
	}
	return m
}

// band is a ring with a round rim, like a napkin ring or a bracelet.
func band() *gfx.MeshData {
	var profile [][2]float32
	for i := range 48 {
		a := 2 * math.Pi * float64(i) / 48
		sin, cos := math.Sincos(a)
		// A tall, thin superellipse.
		p := func(v float64) float64 { return math.Copysign(math.Pow(math.Abs(v), .55), v) }
		profile = append(profile, [2]float32{float32(1 + .035*p(cos)), float32(.36 * p(sin))})
	}
	return lathe(profile, true)
}

// tiles is a floor of slabs whose polish differs.
func (b *builder) tiles() gfx.MaterialID {
	const n = 512
	color, rough := make([]byte, 4*n*n), make([]byte, 4*n*n)
	rnd := rand.New(rand.NewPCG(4, 9))
	const cells = 8
	var shade, polish [cells * cells]float64
	for i := range shade {
		shade[i], polish[i] = .75+.25*rnd.Float64(), .25+.5*rnd.Float64()
	}
	for y := range n {
		for x := range n {
			c := y*cells/n*cells + x*cells/n
			fx, fy := x%(n/cells), y%(n/cells)
			i := 4 * (y*n + x)
			grain := .94 + .06*rnd.Float64()
			v, r := shade[c]*grain, polish[c]
			if min(fx, fy) < 2 {
				v, r = .35, .9
			}
			color[i], color[i+1], color[i+2], color[i+3] = byte(205*v), byte(196*v), byte(182*v), 255
			rough[i], rough[i+1], rough[i+2], rough[i+3] = 255, byte(255*r), 0, 255
		}
	}
	upload := func(px []byte, f gfx.TextureFormat) (id gfx.TextureID) {
		if b.err == nil {
			id, b.err = b.r.UploadTexture(&gfx.TextureData{Width: n, Height: n, Format: f, Mips: [][]byte{px}})
		}
		return id
	}
	return b.material(gfx.MaterialDesc{Label: "tiles", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1},
		Textures: gfx.MaterialTextures{BaseColor: upload(color, gfx.FormatRGBA8UnormSRGB), MetallicRoughness: upload(rough, gfx.FormatRGBA8Unorm)}})
}

func (b *builder) plane(repeat float32) gfx.MeshID {
	return b.mesh(fmt.Sprint("plane", repeat), func() *gfx.MeshData {
		k := repeat
		return &gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Vertices: []float32{
			-1, 0, 1, 0, 1, 0, 0, k, 1, 0, 0, 1, 1, 0, 1, 0, 1, 0, k, k, 1, 0, 0, 1,
			1, 0, -1, 0, 1, 0, k, 0, 1, 0, 0, 1, -1, 0, -1, 0, 1, 0, 0, 0, 1, 0, 0, 1,
		}, Indices: []uint32{0, 1, 2, 0, 2, 3}}
	})
}

type view struct {
	eye, at vec
	fov     float32
}

// gallery is a hall lit by the sun through a side opening, a glowing panel
// and two lamps, with glass, metal and matte pieces on plinths.
func gallery(b *builder) view {
	p := b.p
	p.Environment.Sky = gfx.Sky{Zenith: vec{.35, .55, 1.0}, Horizon: vec{.8, .9, 1.0}, Ground: vec{.25, .22, .2}}
	p.Sun = gfx.DirectionalLight{Direction: vec{-.72, -.55, -.28}.Normalize(), Color: vec{5, 4.4, 3.6}, Shadows: true}
	p.Environment.Exposure = .95
	cube, ball := b.cube(), b.ball()
	wall := matte(.78, .76, .72, .9)
	b.addMaterial(b.plane(2.5), b.tiles(), vec{0, 0, -1}, vec{5, 1, 6}, still)
	b.add(cube, wall, vec{0, 4.1, -1}, vec{5, .1, 6}, still)
	b.add(cube, matte(.62, .13, .1, .85), vec{-5.1, 2, -1}, vec{.1, 2, 6}, still)
	b.add(cube, wall, vec{0, 2, -7.1}, vec{5, 2, .1}, still)
	// The wall to the right has three tall openings.
	for i := range 4 {
		b.add(cube, wall, vec{5.1, 2, -6.4 + 3.6*float32(i)}, vec{.12, 2, .75}, still)
	}
	b.add(cube, wall, vec{5.1, .2, -1}, vec{.12, .2, 6}, still)
	b.add(cube, wall, vec{5.1, 3.8, -1}, vec{.12, .3, 6}, still)
	b.add(cube, glow(1.2, 2.6, 3.4), vec{-2.6, 2.3, -6.97}, vec{1.3, .75, .02}, still)
	plinth := matte(.86, .86, .84, .6)
	put := func(x, z, h float32, mesh gfx.MeshID, m gfx.MaterialParams, size vec, lift float32, turn float32) {
		b.add(cube, plinth, vec{x, h / 2, z}, vec{.55, h / 2, .55}, mgl32.HomogRotate3DY(turn))
		b.add(mesh, m, vec{x, h + lift, z}, size, mgl32.HomogRotate3DY(turn))
	}
	put(-2.7, -2.6, .8, ball, metal(1, .76, .33, .12), vec{.62, .62, .62}, .62, .2)
	put(-.2, -3.6, 1.0, ball, glass(1.5, 0, vec{.02, .01, .03}), vec{.66, .66, .66}, .663, 0)
	put(2.3, -2.7, .7, cube, matte(.09, .3, .62, .35), vec{.4, .55, .4}, .551, .6)
	put(.9, -.7, .45, b.mesh("prism", testscene.PrismMesh), glass(1.6, 0, vec{.08, .02, .05}), vec{.42, .55, .45}, .552, .9)
	b.add(ball, matte(.9, .55, .12, .5), vec{-1.1, .38, -.6}, vec{.38, .38, .38}, still)
	b.add(ball, metal(.95, .95, .97, .05), vec{-3.6, .55, -4.9}, vec{.55, .55, .55}, still)
	p.Lights = []gfx.Light{
		{Type: gfx.LightRect, Position: vec{1.6, 3.95, -5.4}, Direction: vec{0, -1, 0}, Color: vec{1, .72, .42}, Intensity: 7, Range: 9, Width: 1.6, Height: .5, Shadows: true},
		{Position: vec{-4.2, 2.9, -.6}, Color: vec{1, .55, .3}, Intensity: 2.6, Range: 8, Radius: .12, Shadows: true},
	}
	return view{vec{.6, 1.75, 4.6}, vec{-.35, 1.2, -3}, .92}
}

// market is a night square under hundreds of small coloured lamps.
func market(b *builder, lamps int) view {
	p := b.p
	p.Environment.Sky = gfx.Sky{Zenith: vec{.004, .006, .014}, Horizon: vec{.012, .014, .025}, Ground: vec{.004, .004, .004}}
	p.Environment.Exposure = 1.25
	cube, ball := b.cube(), b.ball()
	b.addMaterial(b.plane(7), b.tiles(), vec{0, 0, -6}, vec{14, 1, 14}, still)
	rnd := rand.New(rand.NewPCG(7, 21))
	cloth := []gfx.MaterialParams{matte(.75, .2, .13, .85), matte(.13, .4, .5, .85), matte(.82, .62, .2, .85), matte(.82, .8, .74, .85), matte(.28, .45, .2, .85)}
	wood := matte(.33, .2, .11, .6)
	small := b.mesh("bulb", func() *gfx.MeshData { return testscene.SphereMesh(8, 12) })
	colors := []vec{{1, .56, .22}, {1, .35, .16}, {1, .75, .42}, {.35, .6, 1}, {.95, .25, .45}, {.35, .95, .55}}
	for row := range 5 {
		for side := range 2 {
			x, z := float32(3.1), float32(1-3.3*float32(row))
			if side == 0 {
				x = -x
			}
			// A stall: table, posts, a sloped roof and goods.
			b.add(cube, wood, vec{x, .82, z}, vec{1.05, .04, .8}, still)
			b.add(cube, cloth[(row+side*2)%5], vec{x, .4, z}, vec{1, .38, .75}, still)
			for _, px := range []float32{-1, 1} {
				for _, pz := range []float32{-.8, .8} {
					b.add(cube, wood, vec{x + px, 1.15, z + pz}, vec{.035, 1.15, .035}, still)
				}
			}
			tilt := mgl32.HomogRotate3DZ(.28)
			if side == 0 {
				tilt = mgl32.HomogRotate3DZ(-.28)
			}
			b.add(cube, cloth[(row*3+side)%5], vec{x, 2.36, z}, vec{1.3, .025, 1.05}, tilt)
			for k := range 7 {
				m := cloth[rnd.IntN(5)]
				m.Roughness = .15 + .5*rnd.Float32()
				if k%3 == 0 {
					m = metal(.95, .7+.2*rnd.Float32(), .4, .1+.2*rnd.Float32())
				}
				size := .08 + .09*rnd.Float32()
				b.add(ball, m, vec{x - .8 + .26*float32(k), .86 + size, z - .5 + rnd.Float32()}, vec{size, size, size}, still)
			}
		}
	}
	b.add(cube, matte(.5, .44, .38, .9), vec{0, 3, -17}, vec{9, 3, .3}, still)
	bulbs := make(map[int]gfx.MaterialParams)
	for i, c := range colors {
		bulbs[i] = glow(3*c[0], 3*c[1], 3*c[2])
	}
	for i := range lamps {
		// Strings of lamps sag between the rows of stalls.
		str := i % 16
		f := (float64(i/16) + .5) / math.Ceil(float64(lamps)/16)
		z := 2.2 - float32(str)*1.12
		x := float32(-4.4 + 8.8*f)
		y := 3.15 - float32(.62*math.Sin(math.Pi*math.Mod(f*2, 1)))
		pos := vec{x, y, z + .05*rnd.Float32()}
		k := rnd.IntN(len(colors))
		if i%5 == 4 {
			pos = vec{x, .95 + .5*rnd.Float32(), z}
		}
		b.add(small, bulbs[k], pos, vec{.028, .028, .028}, still)
		p.Lights = append(p.Lights, // The light shines just below its bulb, which would hide it.
			gfx.Light{Position: pos.Sub(vec{0, .06, 0}), Color: colors[k], Intensity: .1 + .12*rnd.Float32(), Range: 4.5, Radius: .025, Shadows: true})
	}
	for i := range p.Instances {
		p.Instances[i].Color = mgl32.Vec4{1, 1, 1, 1}
	}
	return view{vec{-.3, 1.75, 5}, vec{.1, 1.25, -4}, .95}
}

// table is a sunlit table with glass and polished rings: caustics.
func table(b *builder, abbe float32) view {
	p := b.p
	p.Environment.Sky = gfx.Sky{Zenith: vec{.1, .13, .19}, Horizon: vec{.16, .17, .19}, Ground: vec{.06, .05, .045}}
	p.Sun = gfx.DirectionalLight{Direction: vec{-.62, -.74, .3}.Normalize(), Color: vec{1.25, 1.15, 1}, Shadows: true}
	p.Environment.Exposure = .7
	cube, ball := b.cube(), b.ball()
	b.add(cube, matte(.55, .5, .43, .8), vec{0, -.1, 0}, vec{6, .1, 5}, still)
	b.add(cube, matte(.46, .5, .52, .9), vec{0, 1.5, -5}, vec{8, 3, .1}, still)
	b.add(ball, glass(1.5, abbe, vec{.02, .01, .02}), vec{-1.15, .702, -.2}, vec{.7, .7, .7}, still)
	b.add(b.mesh("prism", testscene.PrismMesh), glass(1.62, abbe, vec{}), vec{1.75, 1.25, -1.5}, vec{.35, .8, .35}, mgl32.HomogRotate3DZ(math.Pi/2).Mul4(mgl32.HomogRotate3DY(.75)))
	b.add(b.mesh("band", band), metal(1, .78, .42, .05), vec{.7, .2, .75}, vec{.72, .55, .72}, still)
	b.add(cube, matte(.75, .2, .14, .5), vec{-2.6, .3, -1.5}, vec{.3, .3, .3}, mgl32.HomogRotate3DY(.5))
	p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: vec{3.4, 3.2, 2.6}, Direction: vec{-2.6, -3, -1.9}.Normalize(), Color: vec{.6, .8, 1}, Intensity: 5, Range: 12, Inner: .25, Outer: .4, Radius: .02, Shadows: true}}
	return view{vec{.1, 3.5, 4.3}, vec{0, .1, -.1}, .72}
}

// optics puts a slab, a prism and a ball of dense glass before bright bars.
func optics(b *builder, abbe float32) view {
	p := b.p
	p.Environment.Sky = gfx.Sky{Zenith: vec{.05, .06, .09}, Horizon: vec{.09, .1, .13}, Ground: vec{.03, .03, .03}}
	p.Environment.Exposure = 1
	cube := b.cube()
	b.add(cube, matte(.24, .25, .28, .35), vec{0, -.1, 0}, vec{7, .1, 6}, still)
	b.add(cube, matte(.05, .055, .07, .8), vec{0, 2, -3.2}, vec{7, 2.6, .05}, still)
	for i := range 13 {
		b.add(cube, glow(1.5, 1.45, 1.35), vec{float32(i-6) * .5, 1.45, -3.12}, vec{.05, 1.1, .02}, still)
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	slab := gfx.MaterialParams{BaseColor: white, GlassIOR: 1.65, Roughness: .045, Thickness: .55, Absorption: vec{.12, .03, .06}, Optics: gfx.MaterialOptics{AbbeNumber: abbe}}
	pane := b.mesh("quad", testscene.QuadMesh)
	b.add(pane, slab, vec{-1.75, .85, 0}, vec{.8, 1, .82}, mgl32.HomogRotate3DY(.95).Mul4(mgl32.HomogRotate3DX(math.Pi/2)))
	b.add(b.mesh("prism", testscene.PrismMesh), glass(1.65, abbe, vec{.03, .01, .02}), vec{.15, .8, .1}, vec{.6, .8, .6}, mgl32.HomogRotate3DY(.35))
	b.add(b.ball(), glass(1.65, abbe, vec{.03, .01, .02}), vec{1.8, .66, 0}, vec{.65, .65, .65}, still)
	p.Lights = []gfx.Light{{Position: vec{-2.5, 3.2, 2.5}, Color: vec{1, .9, .8}, Intensity: 2.5, Range: 10, Radius: .2, Shadows: true}}
	return view{vec{0, 1.25, 4.4}, vec{0, .95, -1}, .8}
}

func buildScene(r *render.Renderer, p *gfx.FramePacket, name string, lamps int, abbe float32) (view, error) {
	b := &builder{r: r, p: p, meshes: map[string]gfx.MeshID{}, materials: map[string]gfx.MaterialID{}}
	p.Environment.RayTracing, p.Environment.NoBloom = true, true
	v, err := fill(b, name, lamps, abbe)
	return v, errors.Join(err, b.err)
}

func fill(b *builder, name string, lamps int, abbe float32) (view, error) {
	switch name {
	case "gallery":
		return gallery(b), nil
	case "market":
		return market(b, lamps), nil
	case "optics":
		return optics(b, abbe), nil
	case "table":
		return table(b, abbe), nil
	}
	return view{}, errors.New("scene must be gallery, market, optics or table")
}
