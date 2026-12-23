package render

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/bc"
)

// ImpostorPart is one mesh of the object BakeImpostor photographs.
type ImpostorPart struct {
	Mesh      *gfx.MeshData
	Submesh   int        // index into Mesh.Submeshes
	Transform mgl32.Mat4 // to the object's space; zero is the identity
	Color     mgl32.Vec4 // tint, like Instance.Color; zero is white
	// Material gives the parameters, the alpha mode and DoubleSided. Its
	// texture handles are not read: the pictures come from Textures.
	Material gfx.MaterialDesc
	Textures ImpostorTextures
}

// ImpostorTextures are the CPU copies of a part's textures. They sample the
// mesh's first UV set and repeat. Nil is the material's plain value.
type ImpostorTextures struct {
	BaseColor, MetallicRoughness, Normal, Occlusion, Emissive *gfx.TextureData
}

// ImpostorConfig sets the resolution of an impostor.
type ImpostorConfig struct {
	// Views is the number of pictures on each side of the square atlas,
	// from 2 to 16. Zero is 8: 64 pictures, 28 of them around the horizon.
	Views int
	// Size is the width of one picture in texels, a power of two from 16
	// to 512. Zero is 128. Use the impostor where the object covers fewer
	// pixels than this.
	Size int
}

// ImpostorData is a baked impostor before upload. It has no GPU state, so
// a loading worker or an asset build can make it and store it.
type ImpostorData struct {
	Mesh *gfx.MeshData
	// Orm holds occlusion, roughness and metallic in R, G and B, and in A
	// the share of sunlight the object leaves itself.
	BaseColor, Normal, Orm *gfx.TextureData
	Emissive               *gfx.TextureData // nil when nothing glows
	Glow                   float32          // multiplies Emissive
}

// Impostor is an uploaded impostor. Give Mesh and Material to an instance
// with the transform of the object it replaces.
type Impostor struct {
	Mesh     gfx.MeshID
	Material gfx.MaterialID
	textures []gfx.TextureID
}

type impostorSample struct {
	base, normal, orm, glow mgl32.Vec3
	sun                     float32
}

func (s *impostorSample) add(o *impostorSample, k float32) {
	s.base = s.base.Add(o.base.Mul(k))
	s.normal = s.normal.Add(o.normal.Mul(k))
	s.orm = s.orm.Add(o.orm.Mul(k))
	s.glow = s.glow.Add(o.glow.Mul(k))
	s.sun += o.sun * k
}

func (s *impostorSample) scaled(k float32) (out impostorSample) {
	out.add(s, k)
	return out
}

// impostorGrid is the number of rays per texel side.
const impostorGrid = 2

type impostorVertex struct {
	pos, normal mgl32.Vec3
	tangent     mgl32.Vec4
	uv          mgl32.Vec2
}

type impostorSurface struct {
	params                                gfx.MaterialParams
	color                                 mgl32.Vec4
	cutoff                                float32 // 0 when opaque
	twoSided, xyNormal                    bool
	base, rough, normal, occlusion, light *impostorTexture
	vertices                              []impostorVertex
	indices                               []uint32
}

// BakeImpostor photographs an object from a hemisphere of directions into
// one texture atlas, for a quad that replaces it far away. The pictures
// hold materials, not light, so the quad takes the scene's lights.
//
// Transparent (AlphaBlend) parts are refused. Skinning, morphs and wind are
// left out: the object is photographed as its vertices stand.
func BakeImpostor(parts []ImpostorPart, cfg ImpostorConfig) (*ImpostorData, error) {
	if cfg.Views == 0 {
		cfg.Views = 8
	}
	if cfg.Size == 0 {
		cfg.Size = 128
	}
	if cfg.Views < 2 || cfg.Views > 16 || cfg.Size < 16 || cfg.Size > 512 || cfg.Size&(cfg.Size-1) != 0 {
		return nil, fmt.Errorf("render: impostor of %d views of %d texels; expected 2–16 and a power of two in 16–512", cfg.Views, cfg.Size)
	}
	if len(parts) == 0 {
		return nil, errors.New("render: impostor without parts")
	}
	surfaces := make([]impostorSurface, len(parts))
	textures := map[*gfx.TextureData]*impostorTexture{}
	inf := float32(math.Inf(1))
	lo, hi := mgl32.Vec3{inf, inf, inf}, mgl32.Vec3{-inf, -inf, -inf}
	glow := float32(0)
	for i := range parts {
		s := &surfaces[i]
		if err := s.load(&parts[i], textures); err != nil {
			return nil, fmt.Errorf("render: impostor part %d: %w", i, err)
		}
		for _, k := range s.indices {
			for a, x := range s.vertices[k].pos {
				lo[a], hi[a] = min(lo[a], x), max(hi[a], x)
			}
		}
		e := s.params.Emissive
		glow = max(glow, e[0], e[1], e[2])
	}
	center, radius := lo.Add(hi).Mul(.5), float32(0)
	for i := range surfaces {
		for _, k := range surfaces[i].indices {
			radius = max(radius, surfaces[i].vertices[k].pos.Sub(center).Len())
		}
	}
	if !(radius > 0 && radius < inf) {
		return nil, errors.New("render: impostor of an object without size")
	}
	// A clear texel on every side keeps the pictures from touching.
	radius *= float32(cfg.Size) / float32(cfg.Size-2)

	out := &ImpostorData{Mesh: impostorMesh(center, radius, cfg.Views), Glow: glow}
	levels := 1
	for cfg.Size>>levels >= 4 {
		levels++
	}
	side := cfg.Views * cfg.Size
	texture := func(name string, f gfx.TextureFormat) *gfx.TextureData {
		t := &gfx.TextureData{Label: "impostor." + name, Width: uint32(side), Height: uint32(side), Format: f}
		for l := range levels {
			t.Mips = append(t.Mips, make([]byte, (side>>l)*(side>>l)*4))
		}
		return t
	}
	out.BaseColor = texture("base", gfx.FormatRGBA8UnormSRGB)
	out.Normal = texture("normal", gfx.FormatRGBA8Unorm)
	out.Orm = texture("orm", gfx.FormatRGBA8Unorm)
	if glow > 0 {
		out.Emissive = texture("emissive", gfx.FormatRGBA8UnormSRGB)
	}
	shade := bakeImpostorShade(surfaces, center, radius)
	// Each picture writes its own part of the atlas.
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), cfg.Views*cfg.Views) {
		wg.Go(func() {
			n := cfg.Size * impostorGrid
			depth, hits := make([]float32, n*n), make([]impostorSample, n*n)
			for view := range next {
				x, y := view%cfg.Views, view/cfg.Views
				dir := impostorDirection(x, y, cfg.Views)
				for i := range depth {
					depth[i] = -inf
				}
				for i := range surfaces {
					surfaces[i].draw(dir, center, radius, n, depth, hits)
				}
				shade.light(dir, n, depth, hits)
				out.store(x, y, cfg.Size, levels, depth, hits)
			}
		})
	}
	for view := range cfg.Views * cfg.Views {
		next <- view
	}
	close(next)
	wg.Wait()
	if err := PreserveAlphaCoverage(out.BaseColor, .5); err != nil {
		return nil, err
	}
	return out, nil
}

// impostorShade holds the object's depths seen from suns across the sky.
type impostorShade struct {
	dirs  []mgl32.Vec3
	depth [][]float32
}

const (
	impostorSuns     = 6  // on each side of the folded hemisphere
	impostorSunWidth = 96 // rays across the object
)

func bakeImpostorShade(surfaces []impostorSurface, center mgl32.Vec3, radius float32) impostorShade {
	s := impostorShade{make([]mgl32.Vec3, impostorSuns*impostorSuns), make([][]float32, impostorSuns*impostorSuns)}
	var wg sync.WaitGroup
	for i := range s.dirs {
		s.dirs[i] = impostorDirection(i%impostorSuns, i/impostorSuns, impostorSuns)
		s.depth[i] = make([]float32, impostorSunWidth*impostorSunWidth)
		wg.Go(func() {
			for k := range s.depth[i] {
				s.depth[i][k] = float32(math.Inf(-1))
			}
			for k := range surfaces {
				surfaces[k].draw(s.dirs[i], center, radius, impostorSunWidth, s.depth[i], nil)
			}
		})
	}
	wg.Wait()
	return s
}

// light finds how much sun reaches each hit past the rest of the object,
// averaged over the suns its surface faces.
func (s *impostorShade) light(dir mgl32.Vec3, n int, depth []float32, hits []impostorSample) {
	// A picture's axes in each sun's axes, x and y in that sun's rays.
	right, up := impostorAxes(dir)
	turn := make([]mgl32.Mat3, len(s.dirs))
	for i, d := range s.dirs {
		r, u := impostorAxes(d)
		turn[i] = mgl32.Mat3FromRows(r, u, d).Mul3(mgl32.Mat3FromCols(right, up, dir))
	}
	const half, bias = impostorSunWidth / 2., 2.5 / impostorSunWidth
	for i := range hits {
		if math.IsInf(float64(depth[i]), -1) {
			continue
		}
		h := &hits[i]
		at := mgl32.Vec3{(float32(i%n)+.5)*2/float32(n) - 1, 1 - (float32(i/n)+.5)*2/float32(n), depth[i]}
		lit, sum := float32(0), float32(0)
		for k := range turn {
			m := &turn[k]
			facing := m[2]*h.normal[0] + m[5]*h.normal[1] + m[8]*h.normal[2]
			if facing <= .05 {
				continue
			}
			p := m.Mul3x1(at)
			x, y := min(max(int(half+half*p[0]), 0), impostorSunWidth-1), min(max(int(half-half*p[1]), 0), impostorSunWidth-1)
			sum += facing
			if s.depth[k][y*impostorSunWidth+x] <= p[2]+bias/max(facing, .3) {
				lit += facing
			}
		}
		h.sun = 1
		if sum > 0 {
			h.sun = lit / sum
		}
	}
}

// impostorDirection is the way from the object to the eye of a picture. It
// mirrors facing in mesh.wgsl.
func impostorDirection(x, y, views int) mgl32.Vec3 {
	a, b := 2*float32(x)/float32(views-1)-1, 2*float32(y)/float32(views-1)-1
	p, q := (a+b)/2, (a-b)/2
	return mgl32.Vec3{p, 1 - max(p, -p) - max(q, -q), q}.Normalize()
}

func impostorAxes(dir mgl32.Vec3) (right, up mgl32.Vec3) {
	right = mgl32.Vec3{1, 0, 0}
	if dir[1] < .9999 {
		right = mgl32.Vec3{dir[2], 0, -dir[0]}.Normalize()
	}
	return right, dir.Cross(right)
}

// impostorMesh is the quad that impostor in mesh.wgsl places.
func impostorMesh(c mgl32.Vec3, radius float32, views int) *gfx.MeshData {
	m := &gfx.MeshData{Label: "impostor", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}}
	for _, q := range [][2]float32{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
		m.Vertices = append(m.Vertices, c[0], c[1], c[2], q[0], q[1], radius, float32(views), 0, 1, 0, 0, 1)
	}
	// No triangle uses these two. They give the mesh the object's bounds.
	for _, k := range []float32{-radius, radius} {
		m.Vertices = append(m.Vertices, c[0]+k, c[1]+k, c[2]+k, 0, 1, 0, 0, 0, 1, 0, 0, 1)
	}
	return m
}

func (s *impostorSurface) load(p *ImpostorPart, textures map[*gfx.TextureData]*impostorTexture) error {
	m, d := p.Mesh, &p.Material
	switch {
	case m == nil:
		return errors.New("no mesh")
	case d.Alpha != gfx.AlphaOpaque && d.Alpha != gfx.AlphaMask:
		return errors.New("a transparent material has no impostor")
	case p.Submesh != 0 && (p.Submesh < 0 || p.Submesh >= len(m.Submeshes)):
		return fmt.Errorf("submesh %d of %d", p.Submesh, len(m.Submeshes))
	}
	s.params, s.color, s.twoSided, s.xyNormal = d.Params, p.Color, d.DoubleSided, d.NormalXY
	if s.color == (mgl32.Vec4{}) {
		s.color = mgl32.Vec4{1, 1, 1, 1}
	}
	for i, c := range s.params.BaseColor {
		s.color[i] *= c
	}
	if d.Alpha == gfx.AlphaMask {
		if s.cutoff = d.Params.AlphaCutoff; s.cutoff == 0 {
			s.cutoff = .5
		}
	}
	for _, t := range []struct {
		dst **impostorTexture
		src *gfx.TextureData
	}{{&s.base, p.Textures.BaseColor}, {&s.rough, p.Textures.MetallicRoughness}, {&s.normal, p.Textures.Normal}, {&s.occlusion, p.Textures.Occlusion}, {&s.light, p.Textures.Emissive}} {
		if t.src == nil {
			continue
		}
		if textures[t.src] == nil {
			loaded, err := loadImpostorTexture(t.src)
			if err != nil {
				return err
			}
			textures[t.src] = loaded
		}
		*t.dst = textures[t.src]
	}
	if s.normal != nil && p.Textures.Normal.Format == gfx.FormatBC5RGUnorm {
		s.xyNormal = true
	}
	at := p.Transform
	if at == (mgl32.Mat4{}) {
		at = mgl32.Ident4()
	}
	det := at.Mat3().Det()
	if det == 0 || !finite(det) {
		return errors.New("the transform flattens the mesh")
	}
	turn := at.Mat3().Inv().Transpose()
	n := m.Format.Floats()
	s.vertices = make([]impostorVertex, len(m.Vertices)/n)
	for i := range s.vertices {
		v := m.Vertices[i*n:]
		o := impostorVertex{pos: at.Mul4x1(mgl32.Vec4{v[0], v[1], v[2], 1}).Vec3(), normal: turn.Mul3x1(mgl32.Vec3{v[3], v[4], v[5]})}
		if !finite(o.pos[0], o.pos[1], o.pos[2]) {
			return fmt.Errorf("vertex %d is not finite", i)
		}
		if l := o.normal.Len(); l > 0 {
			o.normal = o.normal.Mul(1 / l)
		}
		if n >= gfx.MeshFullVertexFloats {
			o.uv = mgl32.Vec2{v[6], v[7]}
			w := v[11]
			if det < 0 {
				w = -w
			}
			o.tangent = at.Mat3().Mul3x1(mgl32.Vec3{v[8], v[9], v[10]}).Vec4(w)
		}
		s.vertices[i] = o
	}
	s.indices = m.Indices
	if len(m.Submeshes) > 0 {
		r := m.Submeshes[p.Submesh]
		if uint64(r.First)+uint64(r.Count) > uint64(len(m.Indices)) {
			return errors.New("submesh outside the index buffer")
		}
		s.indices = m.Indices[r.First:][:r.Count]
	}
	if len(s.indices) == 0 || len(s.indices)%3 != 0 {
		return fmt.Errorf("%d indices", len(s.indices))
	}
	if k := slices.Max(s.indices); int(k) >= len(s.vertices) {
		return fmt.Errorf("index %d of %d vertices", k, len(s.vertices))
	}
	if det < 0 { // keep the front faces in front
		s.indices = slices.Clone(s.indices)
		for i := 0; i < len(s.indices); i += 3 {
			s.indices[i], s.indices[i+1] = s.indices[i+1], s.indices[i]
		}
	}
	return nil
}

// draw rasterizes the surface seen from dir into n by n rays. Without hits
// it finds the depths only.
func (s *impostorSurface) draw(dir, center mgl32.Vec3, radius float32, n int, depth []float32, hits []impostorSample) {
	right, up := impostorAxes(dir)
	half := float32(n) / 2
	at := make([]mgl32.Vec3, len(s.vertices)) // x and y in rays, z towards the eye
	for i := range s.vertices {
		q := s.vertices[i].pos.Sub(center).Mul(1 / radius)
		at[i] = mgl32.Vec3{half + half*q.Dot(right), half - half*q.Dot(up), q.Dot(dir)}
	}
	for i := 0; i < len(s.indices); i += 3 {
		ia, ib, ic := s.indices[i], s.indices[i+1], s.indices[i+2]
		a, b, c := at[ia], at[ib], at[ic]
		// Y grows downwards, so a counterclockwise face has a negative area.
		area := (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0])
		if area == 0 || area > 0 && !s.twoSided {
			continue
		}
		x0, x1 := max(0, int(min(a[0], b[0], c[0]))), min(n-1, int(max(a[0], b[0], c[0])))
		y0, y1 := max(0, int(min(a[1], b[1], c[1]))), min(n-1, int(max(a[1], b[1], c[1])))
		va, vb, vc := &s.vertices[ia], &s.vertices[ib], &s.vertices[ic]
		// Texels per ray, as an area ratio.
		d1, d2 := vb.uv.Sub(va.uv), vc.uv.Sub(va.uv)
		span := (d1[0]*d2[1] - d1[1]*d2[0]) / area
		span = max(span, -span)
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				px, py := float32(x)+.5, float32(y)+.5
				wb := ((px-a[0])*(c[1]-a[1]) - (py-a[1])*(c[0]-a[0])) / area
				wc := ((b[0]-a[0])*(py-a[1]) - (b[1]-a[1])*(px-a[0])) / area
				wa := 1 - wb - wc
				if wa < 0 || wb < 0 || wc < 0 {
					continue
				}
				z := wa*a[2] + wb*b[2] + wc*c[2]
				k := y*n + x
				if z <= depth[k] {
					continue
				}
				uv := va.uv.Mul(wa).Add(vb.uv.Mul(wb)).Add(vc.uv.Mul(wc))
				base := s.base.at(uv, span)
				if s.cutoff > 0 && base[3]*s.color[3] < s.cutoff {
					continue
				}
				normal := va.normal.Mul(wa).Add(vb.normal.Mul(wb)).Add(vc.normal.Mul(wc))
				if l := normal.Len(); l > 0 {
					normal = normal.Mul(1 / l)
				} else {
					normal = dir
				}
				if s.twoSided && normal.Dot(dir) < 0 {
					normal = normal.Mul(-1)
				}
				if s.normal != nil {
					t := va.tangent.Mul(wa).Add(vb.tangent.Mul(wb)).Add(vc.tangent.Mul(wc))
					normal = s.bend(normal, t, uv, span)
				}
				p := &s.params
				rough, occ, light := s.rough.at(uv, span), s.occlusion.at(uv, span), s.light.at(uv, span)
				depth[k] = z
				if hits == nil {
					continue
				}
				hits[k] = impostorSample{
					base:   mgl32.Vec3{base[0] * s.color[0], base[1] * s.color[1], base[2] * s.color[2]},
					normal: mgl32.Vec3{normal.Dot(right), normal.Dot(up), normal.Dot(dir)},
					orm:    mgl32.Vec3{1 + (occ[0]-1)*orOne(p.Occlusion), p.Roughness * rough[1], p.Metallic * rough[2]},
					glow:   mgl32.Vec3{p.Emissive[0] * light[0], p.Emissive[1] * light[1], p.Emissive[2] * light[2]},
				}
			}
		}
	}
}

// bend applies the normal map, like NORMAL_MAP in lit.wgsl.
func (s *impostorSurface) bend(n mgl32.Vec3, tangent mgl32.Vec4, uv mgl32.Vec2, span float32) mgl32.Vec3 {
	t := tangent.Vec3()
	t = t.Sub(n.Mul(n.Dot(t)))
	l := t.Len()
	if l < 1e-6 {
		return n
	}
	t = t.Mul(1 / l)
	b := n.Cross(t).Mul(tangent[3])
	c := s.normal.at(uv, span)
	x, y, z := c[0]*2-1, c[1]*2-1, c[2]*2-1
	if s.xyNormal {
		z = float32(math.Sqrt(float64(max(0, 1-x*x-y*y))))
	}
	k := orOne(s.params.NormalScale)
	out := t.Mul(x * k).Add(b.Mul(y * k)).Add(n.Mul(z))
	if l := out.Len(); l > 1e-6 {
		return out.Mul(1 / l)
	}
	return n
}

// store averages the rays of a picture into texels, builds its levels and
// writes them to the atlas.
func (d *ImpostorData) store(cx, cy, size, levels int, depth []float32, hits []impostorSample) {
	type texel struct {
		impostorSample
		cover float32
	}
	n := size * impostorGrid
	pyramid := [][]texel{make([]texel, size*size)}
	const share = 1. / (impostorGrid * impostorGrid)
	for i, z := range depth {
		if math.IsInf(float64(z), -1) {
			continue
		}
		t := &pyramid[0][i/n/impostorGrid*size+i%n/impostorGrid]
		t.add(&hits[i], share)
		t.cover += share
	}
	for w := size / 2; w > 0; w /= 2 {
		fine, coarse := pyramid[len(pyramid)-1], make([]texel, w*w)
		for i := range fine {
			c := &coarse[i/(2*w)/2*w+i%(2*w)/2]
			c.add(&fine[i].impostorSample, .25)
			c.cover += fine[i].cover * .25
		}
		pyramid = append(pyramid, coarse)
	}
	// Sums become averages. A texel the object leaves empty takes the
	// level below, so filtering finds no black behind the outline.
	for l := len(pyramid) - 1; l >= 0; l-- {
		w := size >> l
		for i := range pyramid[l] {
			t := &pyramid[l][i]
			if t.cover > 0 {
				t.impostorSample = t.scaled(1 / t.cover)
			} else if l+1 < len(pyramid) {
				t.impostorSample = pyramid[l+1][i/w/2*(w/2)+i%w/2].impostorSample
			} else {
				t.normal, t.orm, t.sun = mgl32.Vec3{0, 0, 1}, mgl32.Vec3{1, 1, 0}, 1
			}
		}
	}
	for l := range levels {
		w := size >> l
		row := int(d.BaseColor.Width) >> l
		for i := range pyramid[l] {
			t := &pyramid[l][i]
			at := ((cy*w+i/w)*row + cx*w + i%w) * 4
			put := func(dst *gfx.TextureData, v mgl32.Vec3, a float32) {
				p := dst.Mips[l][at:][:4]
				for k := range 3 {
					if x := min(max(v[k], 0), 1); dst.Format.IsSRGB() {
						p[k] = encodeSRGB(x)
					} else {
						p[k] = byte(x*255 + .5)
					}
				}
				p[3] = byte(a*255 + .5)
			}
			put(d.BaseColor, t.base, t.cover)
			put(d.Normal, t.normal.Mul(.5).Add(mgl32.Vec3{.5, .5, .5}), 1)
			put(d.Orm, t.orm, t.sun)
			if d.Emissive != nil {
				put(d.Emissive, t.glow.Mul(1/d.Glow), 1)
			}
		}
	}
}

func encodeSRGB(x float32) byte {
	if x <= .0031308 {
		return byte(x*12.92*255 + .5)
	}
	return byte((1.055*math.Pow(float64(x), 1/2.4)-.055)*255 + .5)
}

var linearSRGB = sync.OnceValue(func() (t [256]float32) {
	for i := range t {
		x := float64(i) / 255
		if x <= .04045 {
			t[i] = float32(x / 12.92)
		} else {
			t[i] = float32(math.Pow((x+.055)/1.055, 2.4))
		}
	}
	return t
})

// impostorTexture is a texture decoded for the CPU.
type impostorTexture struct {
	w, h uint32
	srgb *[256]float32 // nil for linear data
	mips [][]byte      // RGBA8
}

func loadImpostorTexture(t *gfx.TextureData) (*impostorTexture, error) {
	out := &impostorTexture{w: t.Width, h: t.Height}
	if t.Width == 0 || t.Height == 0 || len(t.Mips) == 0 || len(t.Mips) > int(gfx.MipCount(t.Width, t.Height)) {
		return nil, fmt.Errorf("texture %q is empty or has too many levels", t.Label)
	}
	if t.Format.IsSRGB() {
		table := linearSRGB()
		out.srgb = &table
	}
	for i, m := range t.Mips {
		w, h := gfx.MipSize(t.Width, t.Height, uint32(i))
		if t.Format.IsCompressed() {
			var err error
			if m, err = bc.Decode(t.Format, w, h, m); err != nil {
				return nil, fmt.Errorf("texture %q: %w", t.Label, err)
			}
		} else if t.Format != gfx.FormatRGBA8Unorm && t.Format != gfx.FormatRGBA8UnormSRGB {
			return nil, fmt.Errorf("texture %q: impostors read RGBA8 and compressed textures, not %s", t.Label, t.Format)
		}
		if len(m) != int(w)*int(h)*4 {
			return nil, fmt.Errorf("texture %q: level %d has %d bytes", t.Label, i, len(m))
		}
		out.mips = append(out.mips, m)
	}
	return out, nil
}

// at samples with bilinear filtering and wrapping. span is the UV area one
// ray covers, which picks the level.
func (t *impostorTexture) at(uv mgl32.Vec2, span float32) (out mgl32.Vec4) {
	if t == nil || !finite(uv[0], uv[1]) {
		return mgl32.Vec4{1, 1, 1, 1}
	}
	level := 0
	for texels := span * float32(t.w) * float32(t.h); texels > 2 && level < len(t.mips)-1; texels /= 4 {
		level++
	}
	w32, h32 := gfx.MipSize(t.w, t.h, uint32(level))
	w, h := int(w32), int(h32)
	floor := func(v float32) (int, float32) {
		f := math.Floor(float64(v))
		return int(f), v - float32(f)
	}
	wrap := func(v float32) float32 { return v - float32(math.Floor(float64(v))) }
	x, fx := floor(wrap(uv[0])*float32(w) - .5)
	y, fy := floor(wrap(uv[1])*float32(h) - .5)
	for j, ky := range [2]float32{1 - fy, fy} {
		for i, kx := range [2]float32{1 - fx, fx} {
			p := t.mips[level][((y+j+h)%h*w+(x+i+w)%w)*4:][:4]
			for c := range 4 {
				v := float32(p[c]) / 255
				if t.srgb != nil && c < 3 {
					v = t.srgb[p[c]]
				}
				out[c] += v * kx * ky
			}
		}
	}
	return out
}

// CreateImpostor uploads a baked impostor. Release it with DestroyImpostor.
func (r *Renderer) CreateImpostor(d *ImpostorData) (_ Impostor, err error) {
	if d == nil || d.Mesh == nil || d.BaseColor == nil || d.Normal == nil || d.Orm == nil {
		return Impostor{}, errors.New("render: incomplete impostor")
	}
	if r.inFrame {
		return Impostor{}, errors.New("render: CreateImpostor inside a frame")
	}
	var out Impostor
	defer func() {
		if err != nil {
			err = errors.Join(err, r.DestroyImpostor(out))
		}
	}()
	var ids [4]gfx.TextureID
	for i, t := range []*gfx.TextureData{d.BaseColor, d.Normal, d.Orm, d.Emissive} {
		if t == nil {
			continue
		}
		if ids[i], err = r.UploadTexture(t); err != nil {
			return Impostor{}, err
		}
		out.textures = append(out.textures, ids[i])
	}
	if out.Mesh, err = r.CreateMesh(d.Mesh); err != nil {
		return Impostor{}, err
	}
	out.Material, err = r.createMaterial(&gfx.MaterialDesc{Label: "impostor", Alpha: gfx.AlphaMask, DoubleSided: true,
		Params:   gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1, Metallic: 1, Emissive: mgl32.Vec3{d.Glow, d.Glow, d.Glow}},
		Textures: gfx.MaterialTextures{BaseColor: ids[0], Normal: ids[1], MetallicRoughness: ids[2], Occlusion: ids[2], Emissive: ids[3]},
	}, true)
	if err != nil {
		return Impostor{}, err
	}
	return out, nil
}

// DestroyImpostor releases what CreateImpostor made. No instance may use
// the impostor any more.
func (r *Renderer) DestroyImpostor(i Impostor) error {
	var errs []error
	if i.Material != 0 {
		errs = append(errs, r.DestroyMaterial(i.Material))
	}
	if i.Mesh != 0 {
		errs = append(errs, r.DestroyMesh(i.Mesh))
	}
	for _, t := range i.textures {
		errs = append(errs, r.DestroyTexture(t))
	}
	return errors.Join(errs...)
}
