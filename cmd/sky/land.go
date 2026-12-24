package main

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
)

type vec = mgl32.Vec3

// The land is a bay between hills, with mountains 6 to 60 km away. The water
// is at y 0.

func hash(x, y int) float64 {
	h := uint32(x)*374761393 + uint32(y)*668265263
	h = (h ^ h>>13) * 1274126177
	return float64(h^h>>16) / math.MaxUint32
}

func noise(x, y float64) float64 {
	xi, yi := math.Floor(x), math.Floor(y)
	fx, fy := x-xi, y-yi
	fx, fy = fx*fx*(3-2*fx), fy*fy*(3-2*fy)
	i, j := int(xi), int(yi)
	return (hash(i, j)*(1-fx)+hash(i+1, j)*fx)*(1-fy) + (hash(i, j+1)*(1-fx)+hash(i+1, j+1)*fx)*fy
}

func fbm(x, y float64, octaves int, ridged bool) float64 {
	sum, amp, weight := 0., .5, 1.
	for range octaves {
		n := noise(x, y)
		if ridged {
			n = 1 - math.Abs(2*n-1)
			n *= n * weight
			weight = min(1, n*2)
		}
		sum += amp * n
		amp *= .5
		x, y = 1.6*x+1.2*y+7.3, -1.2*x+1.6*y+3.1
	}
	return sum
}

func step(a, b, x float64) float64 {
	t := min(1, max(0, (x-a)/(b-a)))
	return t * t * (3 - 2*t)
}

func height(x, z float64) float64 {
	d := math.Hypot(x, z)
	hills := 150*(fbm(x/2100+5, z/2100+9, 7, false)-.47) + 5
	// A bay opens to the north, which is -Z.
	bay := math.Exp(-math.Pow((x-300)/(900+.35*math.Abs(z)), 2)) * step(60, -500, z) * 75
	hills += 9 * (fbm(x/110+2, z/110+4, 5, false) - .5) * step(20, 200, d)
	peaks := 3400 * math.Pow(fbm(x/19000+3.7, z/19000+1.3, 10, true), 1.5) * step(5000, 15000, d)
	return hills - bay + peaks
}

func landMesh() *gfx.MeshData {
	const around, rings = 1024, 420
	m := &gfx.MeshData{Label: "land", Format: gfx.MeshPosNormalUVTangentUV1Color}
	for j := range rings {
		r := 1.5 * math.Pow(70000/1.5, float64(j)/(rings-1))
		if j == 0 {
			r = 0
		}
		for i := range around {
			s, c := math.Sincos(2 * math.Pi * float64(i) / around)
			x, z := r*c, r*s
			e := max(.5, r*.006)
			h := height(x, z)
			n := vec{float32(height(x-e, z) - height(x+e, z)), float32(2 * e), float32(height(x, z-e) - height(x, z+e))}.Normalize()
			steep := 1 - float64(n[1])
			grain := fbm(x/37, z/37, 4, false)
			color := vec{.055, .085, .025}.Mul(float32(.55 + .9*grain)) // grass and trees
			color = lerp(color, vec{.16, .13, .1}.Mul(float32(.6+.7*grain)), step(.06, .22, steep)+step(900, 1500, h+400*grain))
			color = lerp(color, vec{.75, .78, .82}, step(1250, 1750, h+500*(grain-.5))*(1-step(.25, .5, steep)))
			color = lerp(color, vec{.32, .27, .19}, 1-step(1, 5, h+2*grain))
			m.Vertices = append(m.Vertices, float32(x), float32(h), float32(z), n[0], n[1], n[2], 0, 0, 1, 0, 0, 1, 0, 0, color[0], color[1], color[2], 1)
		}
	}
	for j := range uint32(rings - 1) {
		for i := range uint32(around) {
			a, b := j*around+i, j*around+(i+1)%around
			c, d := a+around, b+around
			if j > 0 {
				m.Indices = append(m.Indices, a, b, c)
			}
			m.Indices = append(m.Indices, b, d, c)
		}
	}
	return m
}

// treeMesh is every tree near the camera in one mesh: cones on the grass.
func treeMesh() *gfx.MeshData {
	m := &gfx.MeshData{Label: "trees", Format: gfx.MeshPosNormal}
	for i := range 26000 {
		r, turn := 150+2600*math.Pow(hash(i, 11), 1.6), 2*math.Pi*hash(i, 12)
		s, c := math.Sincos(turn)
		x, z := r*c, r*s
		y := height(x, z)
		if y < 4 || r < 400 && z > -30 || fbm(x/260+8, z/260+2, 3, false) < .44+.25*hash(i, 13) {
			continue
		}
		tall := 7 + 9*hash(i, 14)
		for layer := range 3 {
			wide, base := tall*(.24-.055*float64(layer)), y+tall*(.12+.24*float64(layer))
			first := uint32(len(m.Vertices) / 6)
			const n = 7
			for k := range n {
				ks, kc := math.Sincos(2*math.Pi*float64(k)/n + float64(i))
				m.Vertices = append(m.Vertices, float32(x+wide*kc), float32(base), float32(z+wide*ks), float32(.9*kc), .43, float32(.9*ks),
					float32(x), float32(base+tall*.42), float32(z), float32(.9*kc), .43, float32(.9*ks))
				a, b := first+uint32(2*k), first+uint32(2*((k+1)%n))
				m.Indices = append(m.Indices, a, a+1, b)
			}
		}
	}
	return m
}

func lerp(a, b vec, t float64) vec { return a.Add(b.Sub(a).Mul(float32(min(1, max(0, t))))) }

type set struct {
	r                   *render.Renderer
	m                   testscene.Meshes
	land, trees         gfx.MeshID
	ground, water, wall gfx.MaterialID
	shine, glow, pane   gfx.MaterialID
	eye, at             vec
	fov                 float32
	seconds             float64
}

func newSet(r *render.Renderer) (*set, error) {
	s := &set{r: r}
	var err error
	if s.m, err = testscene.Upload(r); err != nil {
		return nil, err
	}
	if s.m.Sphere, err = r.CreateMesh(testscene.SphereMesh(64, 96)); err != nil {
		return nil, err
	}
	if s.land, err = r.CreateMesh(landMesh()); err != nil {
		return nil, err
	}
	if s.trees, err = r.CreateMesh(treeMesh()); err != nil {
		return nil, err
	}
	for _, m := range []struct {
		to    *gfx.MaterialID
		label string
		p     gfx.MaterialParams
	}{
		{&s.ground, "ground", gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .95}},
		{&s.water, "water", gfx.MaterialParams{BaseColor: mgl32.Vec4{.008, .02, .024, 1}, Roughness: .12}},
		{&s.wall, "wall", gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .7}},
		{&s.shine, "shine", gfx.MaterialParams{BaseColor: mgl32.Vec4{.95, .95, .95, 1}, Roughness: .05, Metallic: 1}},
		{&s.glow, "glow", gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1, Emissive: vec{8, 4.4, 1.6}}},
	} {
		if *m.to, err = r.CreateMaterial(&gfx.MaterialDesc{Label: m.label, Params: m.p}); err != nil {
			return nil, err
		}
	}
	d := gfx.MaterialDesc{Label: "pane", Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .6}, Roughness: .3}}
	if s.pane, err = r.CreateMaterial(&d); err != nil {
		return nil, err
	}
	return s, nil
}

func add(p *gfx.FramePacket, mesh gfx.MeshID, mat gfx.MaterialID, color, at, half vec) *gfx.Instance {
	p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Material: mat, Color: color.Vec4(1),
		Transform: mgl32.Translate3D(at[0], at[1], at[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	return &p.Instances[len(p.Instances)-1]
}

// bay is the land with its water, a hamlet and a mirror ball.
func (s *set) bay(p *gfx.FramePacket) {
	add(p, s.land, s.ground, vec{1, 1, 1}, vec{}, vec{1, 1, 1})
	add(p, s.trees, s.ground, vec{.035, .06, .022}, vec{}, vec{1, 1, 1})
	add(p, s.m.Cube, s.water, vec{1, 1, 1}, vec{0, -50, 0}, vec{60000, 50, 60000})
	for i := range 14 {
		x, z := -70+130*hash(i, 1), -40-95*hash(i, 2)
		y := height(x, z)
		if y < 3 {
			continue
		}
		w, h, d := 3+2*hash(i, 3), 2.6+1.6*hash(i, 4), 3+3*hash(i, 5)
		add(p, s.m.Cube, s.wall, lerp(vec{.62, .57, .48}, vec{.5, .3, .2}, hash(i, 6)), vec{float32(x), float32(y + h - 1), float32(z)}, vec{float32(w), float32(h), float32(d)})
		add(p, s.m.Cube, s.wall, vec{.22, .1, .07}, vec{float32(x), float32(y + 2*h - .8), float32(z)}, vec{float32(w + .4), .25, float32(d + .4)})
	}
}

// light travels from a compass point, 0 north and 90 east, at an elevation.
func light(azimuth, elevation float64) vec {
	sa, ca := math.Sincos(azimuth * math.Pi / 180)
	se, ce := math.Sincos(elevation * math.Pi / 180)
	return vec{float32(-sa * ce), float32(-se), float32(ca * ce)}
}
