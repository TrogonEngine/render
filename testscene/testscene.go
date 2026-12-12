// Package testscene supplies the engine's shared reference geometry.
// It builds a grey floor, a 6x4 grid of coloured cubes at two heights,
// and a white sphere intersecting its neighbours, so a broken depth test
// shows at a glance. The window demo and external clients can use the
// same meshes and entity IDs without importing each other's commands.
package testscene

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Meshes are the scene's meshes on one renderer.
type Meshes struct{ Cube, Sphere, Floor gfx.MeshID }

// Upload creates the scene's meshes on r.
func Upload(r gfx.Renderer) (Meshes, error) {
	var m Meshes
	var err error
	if m.Cube, err = r.CreateMesh(CubeMesh()); err != nil {
		return m, err
	}
	if m.Sphere, err = r.CreateMesh(SphereMesh(24, 32)); err != nil {
		return m, err
	}
	if m.Floor, err = r.CreateMesh(QuadMesh()); err != nil {
		return m, err
	}
	return m, nil
}

// Shape is one of the scene's meshes.
type Shape uint8

// The scene's shapes.
const (
	ShapeCube Shape = iota
	ShapeSphere
	ShapeFloor
)

// Placement is one object of the scene: a shape, translated, scaled (no
// rotation) and coloured. The hand-built packet ([AppendInstances]) and the
// world version ([Spawn]) are both made from these, so they draw the same.
type Placement struct {
	Shape    Shape
	Position mgl32.Vec3
	Scale    mgl32.Vec3
	Color    mgl32.Vec4
}

// Placements returns the scene's objects: a floor, 24 cubes, half of them
// floating, and a sphere.
func Placements() []Placement {
	out := []Placement{{Shape: ShapeFloor, Scale: mgl32.Vec3{9, 1, 7}, Color: mgl32.Vec4{0.45, 0.45, 0.48, 1}}}
	const nx, nz = 6, 4
	for ix := range nx {
		for iz := range nz {
			x := (float32(ix) - (nx-1)/2.0) * 2.2
			z := (float32(iz) - (nz-1)/2.0) * 2.2
			const half = 0.7
			y := float32(half)
			if (ix+iz)%2 == 0 {
				y += 0.6 // floating cubes
			}
			out = append(out, Placement{Shape: ShapeCube, Position: mgl32.Vec3{x, y, z}, Scale: mgl32.Vec3{half, half, half},
				Color: mgl32.Vec4{
					0.25 + 0.7*float32(ix)/(nx-1),
					0.25 + 0.7*float32(iz)/(nz-1),
					0.9 - 0.6*float32(ix)/(nx-1),
					1,
				}})
		}
	}
	return append(out, Placement{Shape: ShapeSphere, Position: mgl32.Vec3{0, 1.6, 0}, Scale: mgl32.Vec3{2, 2, 2},
		Color: mgl32.Vec4{0.95, 0.95, 0.92, 1}})
}

// AppendInstances appends the scene's static instances to dst.
func AppendInstances(dst []gfx.Instance, m Meshes) []gfx.Instance {
	for _, p := range Placements() {
		mesh := [...]gfx.MeshID{ShapeCube: m.Cube, ShapeSphere: m.Sphere, ShapeFloor: m.Floor}[p.Shape]
		dst = append(dst, gfx.Instance{Mesh: mesh,
			Transform: mgl32.Translate3D(p.Position[0], p.Position[1], p.Position[2]).Mul4(mgl32.Scale3D(p.Scale[0], p.Scale[1], p.Scale[2])),
			Color:     p.Color})
	}
	return dst
}

// Clear is the background colour.
var Clear = gfx.Color{R: 0.05, G: 0.07, B: 0.12, A: 1}

// Camera returns where the scene's camera is and what it looks at: the S0
// spike's camera.
func Camera() (eye, at mgl32.Vec3) {
	const orbit = 0.6 // radians
	return mgl32.Vec3{float32(15 * math.Sin(orbit)), 8.5, float32(15 * math.Cos(orbit))}, mgl32.Vec3{0, 1, 0}
}

// FovY is the camera's vertical field of view.
const FovY = 45 * math.Pi / 180

// View returns the camera of a w by h view.
func View(w, h uint32) gfx.View {
	eye, at := Camera()
	return gfx.View{
		Width: w, Height: h,
		View:  mgl32.LookAtV(eye, at, mgl32.Vec3{0, 1, 0}),
		Proj:  gfx.PerspectiveReverseZ(mgl32.DegToRad(45), float32(w)/float32(h), 0.1),
		Clear: Clear,
	}
}

// Sun is the scene's light.
func Sun() gfx.DirectionalLight {
	return gfx.DirectionalLight{
		Direction: mgl32.Vec3{-0.45, -1.0, -0.35},
		Color:     mgl32.Vec3{1, 1, 1},
		Ambient:   0.12,
	}
}

type meshBuilder struct{ m gfx.MeshData }

func (b *meshBuilder) vertex(p, n mgl32.Vec3) uint32 {
	i := uint32(len(b.m.Vertices) / gfx.MeshVertexFloats)
	b.m.Vertices = append(b.m.Vertices, p[0], p[1], p[2], n[0], n[1], n[2])
	return i
}

// CubeMesh is a cube from -1 to 1 with flat per-face normals.
func CubeMesh() *gfx.MeshData {
	b := meshBuilder{gfx.MeshData{Label: "cube"}}
	// Each face: normal n and tangents u, v with u x v = n (CCW outside).
	faces := [6][3]mgl32.Vec3{
		{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}},
		{{-1, 0, 0}, {0, 0, 1}, {0, 1, 0}},
		{{0, 1, 0}, {0, 0, 1}, {1, 0, 0}},
		{{0, -1, 0}, {1, 0, 0}, {0, 0, 1}},
		{{0, 0, 1}, {1, 0, 0}, {0, 1, 0}},
		{{0, 0, -1}, {0, 1, 0}, {1, 0, 0}},
	}
	for _, f := range faces {
		n, u, v := f[0], f[1], f[2]
		corner := func(su, sv float32) mgl32.Vec3 { return n.Add(u.Mul(su)).Add(v.Mul(sv)) }
		i0 := b.vertex(corner(-1, -1), n)
		i1 := b.vertex(corner(1, -1), n)
		i2 := b.vertex(corner(1, 1), n)
		i3 := b.vertex(corner(-1, 1), n)
		b.m.Indices = append(b.m.Indices, i0, i1, i2, i0, i2, i3)
	}
	return &b.m
}

// SphereMesh is a unit UV sphere with smooth normals.
func SphereMesh(rings, segments int) *gfx.MeshData {
	b := meshBuilder{gfx.MeshData{Label: "sphere"}}
	for r := 0; r <= rings; r++ {
		phi := math.Pi * float64(r) / float64(rings)
		for s := 0; s <= segments; s++ {
			theta := 2 * math.Pi * float64(s) / float64(segments)
			n := mgl32.Vec3{
				float32(math.Sin(phi) * math.Cos(theta)),
				float32(math.Cos(phi)),
				float32(math.Sin(phi) * math.Sin(theta)),
			}
			b.vertex(n, n)
		}
	}
	row := uint32(segments + 1)
	for r := uint32(0); r < uint32(rings); r++ {
		for s := uint32(0); s < uint32(segments); s++ {
			a := r*row + s
			c := a + row
			if r != 0 {
				b.m.Indices = append(b.m.Indices, a, a+1, c)
			}
			if r != uint32(rings)-1 {
				b.m.Indices = append(b.m.Indices, a+1, c+1, c)
			}
		}
	}
	return &b.m
}

// QuadMesh is a horizontal square from -1 to 1 facing +Y.
func QuadMesh() *gfx.MeshData {
	b := meshBuilder{gfx.MeshData{Label: "floor"}}
	n := mgl32.Vec3{0, 1, 0}
	i0 := b.vertex(mgl32.Vec3{-1, 0, -1}, n)
	i1 := b.vertex(mgl32.Vec3{-1, 0, 1}, n)
	i2 := b.vertex(mgl32.Vec3{1, 0, 1}, n)
	i3 := b.vertex(mgl32.Vec3{1, 0, -1}, n)
	b.m.Indices = append(b.m.Indices, i0, i1, i2, i0, i2, i3)
	return &b.m
}
