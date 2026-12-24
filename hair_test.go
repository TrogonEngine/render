package render

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// lockMesh is a lock of upright strands on a grid that fills a box.
func lockMesh(half mgl32.Vec3, nx, nz int, radius float32) *gfx.MeshData {
	m := &gfx.MeshData{Label: "lock", Format: gfx.MeshPosNormalUVTangent}
	const parts = 8
	for i := range nx * nz {
		// Not in rows, which light could look along.
		x := (float32(i%nx)+float32(math.Mod(float64(i)*.7548777, 1)))/float32(nx)*2 - 1
		z := (float32(i/nx)+float32(math.Mod(float64(i)*.5698403, 1)))/float32(nz)*2 - 1
		for k := range parts + 1 {
			y := float32(k)/parts*2 - 1
			for j := range 4 {
				s, c := math.Sincos(float64(j) * math.Pi / 2)
				n := mgl32.Vec3{float32(c), 0, float32(s)}
				at := mgl32.Vec3{x * half[0], y * half[1], z * half[2]}.Add(n.Mul(radius))
				m.Vertices = append(m.Vertices, at[0], at[1], at[2], n[0], n[1], n[2], (y+1)/2, float32(j)/4, 0, 1, 0, 1)
				if k > 0 {
					a, b := uint32(len(m.Vertices)/12-1), uint32(len(m.Vertices)/12-1)+1
					if j == 3 {
						b -= 4
					}
					m.Indices = append(m.Indices, a-4, a, b, a-4, b, b-4)
				}
			}
		}
	}
	return m
}

func hairMaterial(t *testing.T, s *stage, color mgl32.Vec3, shadow float32) gfx.MaterialID {
	t.Helper()
	d := gfx.MaterialDesc{Label: "hair", DoubleSided: true, Params: gfx.MaterialParams{BaseColor: color.Vec4(1), Roughness: .4}}
	d.Params.Optics.Strand, d.Params.Optics.StrandShadow = true, shadow
	id, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// hairAt reads what a volume says about a place: hair in the way of the sun,
// of the surroundings and of the moon, and how thick the cell is.
func hairAt(t *testing.T, r *Renderer, at mgl32.Vec3) [4]float32 {
	t.Helper()
	h := &r.hair
	cells := h.cells(&h.volumes[0])
	q := cells.Mul4x1(at.Vec4(1))
	i := int(q[0]) + h.side*(int(q[1])+h.side*int(q[2]))
	raw := make([]byte, 8)
	if err := r.dev.(gfx.BufferReader).ReadBuffer(r.shared.ltc, uint64(h.offset)*16+hairHeader+uint64(8*i), raw); err != nil {
		t.Fatal(err)
	}
	var v [4]float32
	for k := range v {
		v[k] = halfFloat(binary.LittleEndian.Uint16(raw[2*k:]))
	}
	return v
}

func TestHairVolumeCounts(t *testing.T) {
	s := newStage(t, 64, 64, Config{DisableRayTracing: true})
	needsCompute(t, s.r)
	half := mgl32.Vec3{.06, .08, .06}
	const n, radius = 40, .0005
	lock := s.mesh(lockMesh(half, n, n, radius))
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{-1, 0, 0}, Color: mgl32.Vec3{1, 1, 1}}
	s.p.Moon = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, 1}, Color: mgl32.Vec3{1, 1, 1}}
	s.p.Instances = []gfx.Instance{{Mesh: lock, Material: hairMaterial(t, s, mgl32.Vec3{.3, .2, .1}, 1), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4(), MotionID: 1}}
	turn := mgl32.QuatRotate(.4, mgl32.Vec3{1, 1, 0}.Normalize())
	s.p.HairVolumes = []gfx.HairVolume{{Radius: .15, Rotation: turn}}
	s.draw()
	// The surface of all square tubes, a quarter of it for a mean direction.
	perMetre := float32(n*n) / (4 * half[0] * half[2]) * 4 * math.Sqrt2 * radius / 4
	for _, x := range []float32{-.045, 0, .04} {
		v := hairAt(t, s.r, mgl32.Vec3{x, 0, .01})
		if want := perMetre * (half[0] - x); mgl32.Abs(v[0]-want) > .15*want+.3 {
			t.Errorf("at %v the sun passes %v, want %v", x, v[0], want)
		}
		if want := perMetre * (half[2] + .01); mgl32.Abs(v[2]-want) > .15*want+.3 {
			t.Errorf("at %v the moon passes %v, want %v", x, v[2], want)
		}
	}
	in, out := hairAt(t, s.r, mgl32.Vec3{}), hairAt(t, s.r, mgl32.Vec3{.055, 0, 0})
	if in[1] < 2*out[1] || out[1] <= 0 {
		t.Errorf("the surroundings pass %v inside and %v at the edge", in[1], out[1])
	}
	if v := hairAt(t, s.r, mgl32.Vec3{.1, .1, 0}); v[1] >= 0 || v[3] != 0 {
		t.Errorf("beside the hair there is %v", v)
	}

	// The same hair on a joint that moves it back to its place.
	still := hairAt(t, s.r, mgl32.Vec3{.02, 0, .01})
	skinned := lockMesh(half, n, n, radius)
	skinned.Skin = make([]gfx.Influence, len(skinned.Vertices)/12)
	for i := range skinned.Skin {
		skinned.Skin[i] = gfx.Influence{Weights: [4]float32{1}}
	}
	palette, joints := s.p.AddPalette(1)
	joints[0] = mgl32.Translate3D(0, 3, 0)
	bald := s.p.Instances[0]
	s.p.Instances[0].Mesh, s.p.Instances[0].Palette, s.p.Instances[0].Transform = s.mesh(skinned), palette, mgl32.Translate3D(0, -3, 0)
	s.draw()
	if v := hairAt(t, s.r, mgl32.Vec3{.02, 0, .01}); mgl32.Abs(v[0]-still[0]) > .1 || mgl32.Abs(v[3]-still[3]) > .05 {
		t.Errorf("skinned hair counts as %v, want %v", v, still)
	}
	s.p.Instances[0] = bald
	s.draw()

	// Nothing changed: nothing is counted again.
	s.p.Frame++
	if err := s.r.Render(s.p); err != nil || s.r.hair.solved != 0 {
		t.Errorf("%d volumes were made again, %v", s.r.hair.solved, err)
	}
	// A plate in the volume stops the sun.
	s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: s.mesh(boxMesh()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1}), Color: mgl32.Vec4{1, 1, 1, 1}, MotionID: 2,
		Transform: mgl32.Translate3D(.09, 0, 0).Mul4(mgl32.Scale3D(.004, .2, .2))})
	s.draw()
	if v := hairAt(t, s.r, mgl32.Vec3{.05, 0, 0}); v[0] < 4 {
		t.Errorf("behind a plate the sun passes only %v", v[0])
	}
}

// Thick hair is dark inside, and fair hair lets light through at its edge.
func TestHairIsLit(t *testing.T) {
	const w = 96
	s := newStage(t, w, w, Config{DisableRayTracing: true})
	needsCompute(t, s.r)
	lock := s.mesh(lockMesh(mgl32.Vec3{.1, .1, .05}, 40, 20, .0006))
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 0, .5}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.6, 1, .05)
	lamp := false
	draw := func(shadow, z float32, shadows bool) []uint8 {
		way := mgl32.Vec3{-1, 0, -z}.Normalize()
		s.p.Sun = gfx.DirectionalLight{Direction: way, Color: mgl32.Vec3{1, 1, 1}, Shadows: shadows, ShadowDistance: 3}
		if lamp {
			s.p.Sun = gfx.DirectionalLight{}
			s.p.Lights = append(s.p.Lights[:0], gfx.Light{Position: way.Mul(-2), Range: 20, Color: mgl32.Vec3{1, 1, 1}, Intensity: 4})
		}
		s.p.Instances = []gfx.Instance{{Mesh: lock, Material: hairMaterial(t, s, mgl32.Vec3{.6, .4, .2}, shadow), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4(), MotionID: 1}}
		return append([]uint8(nil), s.draw().Pix...)
	}
	mean := func(px []uint8, x0, x1 int) (rgb [3]float32) {
		for y := w / 3; y < 2*w/3; y++ {
			for x := x0; x < x1; x++ {
				for k := range rgb {
					rgb[k] += float32(px[4*(y*w+x)+k])
				}
			}
		}
		for k := range rgb {
			rgb[k] /= float32(w / 3 * (x1 - x0))
		}
		return rgb
	}
	// The sun comes from the right and from behind. In a frame of 96 pixels
	// the hair reaches from about 17 to 79.
	plain := draw(0, -.6, true)
	alone := append([]uint8(nil), plain...)
	s.p.HairVolumes = []gfx.HairVolume{{Radius: .16}}
	if got := draw(0, -.6, true); string(got) != string(plain) {
		t.Error("a volume changes hair that does not use it")
	}
	deep := draw(1, -.6, true)
	edge, inside := mean(deep, 66, 74), mean(deep, 28, 44)
	if edge[0] < 1.5*inside[0] {
		t.Errorf("the edge has %v and the inside %v", edge, inside)
	}
	t.Logf("deep %v to %v, alone %v", edge, inside, mean(alone, 66, 74))
	if red, was := edge[0]/max(edge[2], 1), inside[0]/max(inside[2], 1); was < red {
		t.Errorf("light does not take on the colour of the hair: %v at the edge and %v inside", red, was)
	}
	if black := mean(alone, 50, 60); mean(deep, 50, 60)[0] < black[0]+4 {
		t.Errorf("light comes through as %v, and with a shadow map alone as %v", mean(deep, 50, 60), black)
	}
	// A lamp in the same direction gives about the same.
	lamp = true
	near := draw(1, -.6, true)
	if a, b := mean(near, 66, 74), mean(near, 28, 44); a[0] < 1.5*b[0] || mgl32.Abs(a[0]-edge[0]) > 45 {
		t.Errorf("with a lamp the edge has %v and the inside %v, with the sun %v", a, b, edge)
	}
}
