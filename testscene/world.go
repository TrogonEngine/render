package testscene

import (
	"encoding/binary"
	"fmt"
	"math"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// MeshGUID returns the asset GUID of a shape's mesh in [Assets].
func MeshGUID(s Shape) assets.GUID {
	return assets.MustParseGUID(fmt.Sprintf("0193a000-0000-7000-8000-%012x", int(s)+1))
}

// Assets returns the scene's meshes as baked assets, for an asset source.
func Assets() [][]byte {
	return [][]byte{
		assets.EncodeMesh(MeshGUID(ShapeCube), MeshAsset(CubeMesh())),
		assets.EncodeMesh(MeshGUID(ShapeSphere), MeshAsset(SphereMesh(24, 32))),
		assets.EncodeMesh(MeshGUID(ShapeFloor), MeshAsset(QuadMesh())),
	}
}

// MeshAsset converts a position-and-normal mesh to a mesh asset with one
// submesh. It uses 16-bit indices when they fit.
func MeshAsset(m *gfx.MeshData) *assets.Mesh {
	n := len(m.Vertices) / gfx.MeshVertexFloats
	a := &assets.Mesh{Name: m.Label, Layout: assets.AttrPosition | assets.AttrNormal, VertexCount: uint32(n)}
	a.Vertices = make([]byte, 0, len(m.Vertices)*4)
	b := assets.AABB{Min: [3]float32{math.MaxFloat32, math.MaxFloat32, math.MaxFloat32},
		Max: [3]float32{-math.MaxFloat32, -math.MaxFloat32, -math.MaxFloat32}}
	for i, f := range m.Vertices {
		a.Vertices = binary.LittleEndian.AppendUint32(a.Vertices, math.Float32bits(f))
		if c := i % gfx.MeshVertexFloats; c < 3 {
			b.Min[c], b.Max[c] = min(b.Min[c], f), max(b.Max[c], f)
		}
	}
	a.IndexFormat = assets.Index32
	if n <= math.MaxUint16 {
		a.IndexFormat = assets.Index16
	}
	for _, i := range m.Indices {
		if a.IndexFormat == assets.Index16 {
			a.Indices = binary.LittleEndian.AppendUint16(a.Indices, uint16(i))
		} else {
			a.Indices = binary.LittleEndian.AppendUint32(a.Indices, i)
		}
	}
	a.Submeshes = []assets.Submesh{{IndexCount: uint32(len(m.Indices)), Bounds: b}}
	a.Materials = []assets.GUID{{}} // the zero GUID: the default material
	a.Bounds = b
	a.Meshlets = m.Meshlets
	return a
}

// EntityID returns the stable ID of placement i in a world made by [Spawn].
func EntityID(i int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("0193a000-0000-7000-8000-%012x", 0x1000+i)) // i = -1, -2: camera, sun
}

// Spawn adds the scene to s: its objects as entities with
// world.transform, world.name and gfx.mesh_instance, and one entity each
// for the camera (gfx.camera) and the sun (gfx.sun). The store's types
// must include the gfx components (the scene renderer plugin registers
// them).
func Spawn(s world.Store) error {
	if err := spawnCameraAndSun(s); err != nil {
		return err
	}
	names := [...]string{ShapeCube: "cube", ShapeSphere: "sphere", ShapeFloor: "floor"}
	for i, p := range Placements() {
		e, err := s.Spawn(EntityID(i))
		if err != nil {
			return err
		}
		t, err := s.Add(e, world.TransformComponentID)
		if err != nil {
			return err
		}
		tr := world.IdentityTransform()
		tr.Position, tr.Scale = p.Position, p.Scale
		*t.(*world.Transform) = tr
		n, err := s.Add(e, world.NameComponentID)
		if err != nil {
			return err
		}
		n.(*world.Name).Text = core.MustText(fmt.Sprintf("%s %d", names[p.Shape], i))
		mi, err := s.Add(e, gfx.MeshInstanceComponentID)
		if err != nil {
			return err
		}
		*mi.(*gfx.MeshInstance) = gfx.MeshInstance{Mesh: uuid.UUID(MeshGUID(p.Shape)), Color: p.Color}
	}
	return nil
}

// spawnCameraAndSun adds the camera, turned to look at the scene's centre,
// and the sun, turned to shine along [Sun]'s direction.
func spawnCameraAndSun(s world.Store) error {
	eye, at := Camera()
	camTr := world.IdentityTransform()
	camTr.Position = eye
	camTr.Rotation = LookRotation(eye, at)
	cam, err := spawnWith(s, EntityID(-1), "camera", camTr, gfx.CameraComponentID)
	if err != nil {
		return err
	}
	c := s.Get(cam, gfx.CameraComponentID).(*gfx.Camera)
	*c = gfx.Camera{FovY: FovY, Near: 0.1, Clear: mgl32.Vec4{float32(Clear.R), float32(Clear.G), float32(Clear.B), float32(Clear.A)}}

	sun := Sun()
	sunTr := world.IdentityTransform()
	sunTr.Rotation = mgl32.QuatBetweenVectors(mgl32.Vec3{0, 0, -1}, sun.Direction.Normalize())
	e, err := spawnWith(s, EntityID(-2), "sun", sunTr, gfx.SunComponentID)
	if err != nil {
		return err
	}
	*s.Get(e, gfx.SunComponentID).(*gfx.Sun) = gfx.Sun{Color: sun.Color, Ambient: sun.Ambient}
	return nil
}

// spawnWith spawns a named entity with a transform and one more component.
func spawnWith(s world.Store, id uuid.UUID, name string, tr world.Transform, c core.ComponentID) (world.Entity, error) {
	e, err := s.Spawn(id)
	if err != nil {
		return e, err
	}
	t, err := s.Add(e, world.TransformComponentID)
	if err != nil {
		return e, err
	}
	*t.(*world.Transform) = tr
	n, err := s.Add(e, world.NameComponentID)
	if err != nil {
		return e, err
	}
	n.(*world.Name).Text = core.MustText(name)
	_, err = s.Add(e, c)
	return e, err
}

// LookRotation returns the rotation that turns an entity at eye to look at
// at (its local -Z towards at, +Y up): a camera's world.transform rotation.
func LookRotation(eye, at mgl32.Vec3) mgl32.Quat {
	look := mgl32.LookAtV(eye, at, mgl32.Vec3{0, 1, 0})
	return mgl32.Mat4ToQuat(look.Mat3().Transpose().Mat4()) // the view's rotation, inverted
}
