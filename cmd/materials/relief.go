package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// cobbleSize is the side of the cobble textures in texels.
const cobbleSize = 1024

// cobbles makes round stones in sand: a height map, its normals and colours.
func (s *set) cobbles() error {
	const n, cells = cobbleSize, 9
	hash := func(x, y, k int) float64 {
		x, y = (x%cells+cells)%cells, (y%cells+cells)%cells
		_, f := math.Modf(math.Abs(math.Sin(float64(x*127+y*311+k*74)) * 43758.5453))
		return f
	}
	height, tone := make([]float64, n*n), make([]float64, n*n)
	for y := range n {
		for x := range n {
			u, v := float64(x)/n*cells, float64(y)/n*cells
			first, second, id := 9., 9., 0.
			for j := int(v) - 2; j <= int(v)+2; j++ {
				for i := int(u) - 2; i <= int(u)+2; i++ {
					dx, dy := float64(i)+.5+.55*(hash(i, j, 1)-.5)-u, float64(j)+.5+.55*(hash(i, j, 2)-.5)-v
					switch d := math.Hypot(dx, dy); {
					case d < first:
						first, second, id = d, first, hash(i, j, 3)
					case d < second:
						second = d
					}
				}
			}
			// A stone is a dome that falls off steeply at its joint.
			edge := min(1, max(0, (second-first-.06)/.5))
			dome := math.Pow(1-(1-edge)*(1-edge), .75) * (.7 + .3*id)
			grit := .02 * (math.Sin(u*9+3*math.Sin(v*7+6*id)) * math.Sin(v*11+2*math.Sin(u*8)))
			height[y*n+x] = min(1, max(0, .06+.9*dome+grit))
			tone[y*n+x] = id
		}
	}
	mip := gfx.TextureData{Width: n, Height: n}
	at := func(x, y int) float64 { return height[(y+n)%n*n+(x+n)%n] }
	pixels := [3][]byte{make([]byte, 4*n*n), make([]byte, 4*n*n), make([]byte, 4*n*n)}
	const depth = .06 // of the map's side, as in the scene
	for y := range n {
		for x := range n {
			i := 4 * (y*n + x)
			h, id := height[y*n+x], tone[y*n+x]
			nx, ny := -(at(x+1, y)-at(x-1, y))*depth*n/2, (at(x, y+1)-at(x, y-1))*depth*n/2
			k := 127.5 / math.Sqrt(nx*nx+ny*ny+1)
			joint := min(1, max(0, (h-.1)/.3))
			for c, stone := range [3]float64{112 + 70*id, 104 + 62*id, 96 + 52*id} {
				sand := [3]float64{78, 62, 44}[c]
				pixels[0][i+c] = byte(sand + (stone-sand)*joint)
			}
			pixels[0][i+3] = 255
			pixels[1][i], pixels[1][i+1], pixels[1][i+3] = byte(h*255), byte(235-70*joint), 255
			pixels[2][i], pixels[2][i+1], pixels[2][i+2], pixels[2][i+3] = byte(127.5+nx*k), byte(127.5+ny*k), byte(127.5+k), 255
		}
	}
	var t [3]gfx.TextureID
	for i, f := range [3]gfx.TextureFormat{gfx.FormatRGBA8UnormSRGB, gfx.FormatRGBA8Unorm, gfx.FormatRGBA8Unorm} {
		mip.Label, mip.Format, mip.Mips = "cobbles", f, shrink(pixels[i], n)
		id, err := s.r.UploadTexture(&mip)
		if err != nil {
			return err
		}
		t[i] = id
	}
	for _, m := range []struct{ depth, scale float32 }{{.06, 1}} {
		d := gfx.MaterialDesc{Label: "cobbles", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1},
			Textures: gfx.MaterialTextures{BaseColor: t[0], MetallicRoughness: t[1], Normal: t[2]}, Surface: &gfx.SurfaceGraph{UVScale: m.scale}}
		if err := s.both(&s.flaky, d, func(g *gfx.SurfaceGraph) { g.Displacement, g.Midlevel = m.depth, .1 }); err != nil {
			return err
		}
	}
	s.walls = map[[2]int]gfx.MeshID{}
	for key, m := range map[[2]int]*gfx.MeshData{{0, 0}: slab(9), {1, 0}: block(1.1, 1.5), {2, 0}: globe(.62)} {
		id, err := s.r.CreateMesh(m)
		if err != nil {
			return err
		}
		s.walls[key] = id
	}
	return nil
}

// shrink returns the image and its smaller copies.
func shrink(top []byte, n int) [][]byte {
	out := [][]byte{top}
	for ; n > 1; n /= 2 {
		from, to := out[len(out)-1], make([]byte, n*n)
		for y := range n / 2 {
			for x := range n / 2 {
				for c := range 4 {
					i := 4*(2*y*n+2*x) + c
					to[4*(y*n/2+x)+c] = byte((int(from[i]) + int(from[i+4]) + int(from[i+4*n]) + int(from[i+4*n+4]) + 2) / 4)
				}
			}
		}
		out = append(out, to)
	}
	return out
}

// slab is a floor of size by size metres, one unit of UV a metre.
func slab(size float32) *gfx.MeshData {
	h := size / 2
	return &gfx.MeshData{Label: "slab", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}, Vertices: []float32{
		-h, 0, h, 0, 1, 0, 0, size, 1, 0, 0, 1,
		h, 0, h, 0, 1, 0, size, size, 1, 0, 0, 1,
		h, 0, -h, 0, 1, 0, size, 0, 1, 0, 0, 1,
		-h, 0, -h, 0, 1, 0, 0, 0, 1, 0, 0, 1,
	}}
}

// block is a box with hard edges and a seam at every one of them.
func block(w, h float32) *gfx.MeshData {
	m := &gfx.MeshData{Label: "block", Format: gfx.MeshPosNormalUVTangent}
	for _, f := range [][3]vec{{{0, 0, 1}, {1, 0, 0}, {0, 1, 0}}, {{0, 0, -1}, {-1, 0, 0}, {0, 1, 0}}, {{1, 0, 0}, {0, 0, -1}, {0, 1, 0}},
		{{-1, 0, 0}, {0, 0, 1}, {0, 1, 0}}, {{0, 1, 0}, {1, 0, 0}, {0, 0, -1}}, {{0, -1, 0}, {1, 0, 0}, {0, 0, 1}}} {
		first := uint32(len(m.Vertices) / 12)
		for _, c := range [4][2]float32{{-.5, -.5}, {.5, -.5}, {.5, .5}, {-.5, .5}} {
			p := f[0].Mul(.5).Add(f[1].Mul(c[0])).Add(f[2].Mul(c[1]))
			p = vec{p[0] * w, p[1] * h, p[2] * w}
			m.Vertices = append(m.Vertices, p[0], p[1], p[2], f[0][0], f[0][1], f[0][2], p.Dot(f[1]), -p.Dot(f[2]), f[1][0], f[1][1], f[1][2], 1)
		}
		m.Indices = append(m.Indices, first, first+1, first+2, first, first+2, first+3)
	}
	return m
}

// globe is a sphere with 4 by 2 turns of the texture.
func globe(r float32) *gfx.MeshData {
	const rings, parts = 16, 32
	m := &gfx.MeshData{Label: "globe", Format: gfx.MeshPosNormalUVTangent}
	for i := range rings + 1 {
		for j := range parts + 1 {
			a, b := math.Pi*float64(i)/rings, 2*math.Pi*float64(j%parts)/parts
			n := vec{float32(math.Sin(a) * math.Sin(b)), float32(math.Cos(a)), float32(math.Sin(a) * math.Cos(b))}
			if i == rings || i == 0 {
				n = vec{0, float32(1 - 2*i/rings), 0}
			}
			p := n.Mul(r)
			m.Vertices = append(m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2], 4*float32(j)/parts, 2*float32(i)/rings, float32(math.Cos(b)), 0, -float32(math.Sin(b)), 1)
		}
	}
	for i := range uint32(rings) {
		for j := range uint32(parts) {
			a := i*(parts+1) + j
			m.Indices = append(m.Indices, a, a+parts+1, a+parts+2, a, a+parts+2, a+1)
		}
	}
	return m
}

// courtyard shows a floor, a sharp block and a ball of one material in low
// sun.
func courtyard(s *set, p *gfx.FramePacket, on bool) {
	s.eye, s.at, s.fov = vec{.35, 1.05, 3.1}, vec{0, .42, 0}, .75
	m := s.flaky[pick(on)][0]
	p.Sun = gfx.DirectionalLight{Direction: vec{-.75, -.38, -.35}, Color: vec{3, 2.45, 1.8}, Ambient: .5, Shadows: true}
	p.Environment.Sky = gfx.Sky{Zenith: vec{.22, .36, .62}, Horizon: vec{.62, .66, .70}, Ground: vec{.24, .22, .19}}
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = append(p.Instances,
		gfx.Instance{Mesh: s.walls[[2]int{0, 0}], Material: m, Color: white, Transform: mgl32.Ident4()},
		gfx.Instance{Mesh: s.walls[[2]int{1, 0}], Material: m, Color: white, Transform: mgl32.Translate3D(-.95, .72, -.5).Mul4(mgl32.HomogRotate3DY(.6))},
		gfx.Instance{Mesh: s.walls[[2]int{2, 0}], Material: m, Color: white, Transform: mgl32.Translate3D(.95, .66, -.1)})
}
