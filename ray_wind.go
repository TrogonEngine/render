package render

import (
	"encoding/binary"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/windfield"
)

// Wind acts in world space. Identical palettes at different placements
// therefore cannot share one deformed BLAS.
type rayWind struct {
	id             uint32
	model, inverse mgl32.Mat4
	bend           gfx.WindBend
	field          [10]mgl32.Vec4
}

func (r *Renderer) rayWind(p *gfx.FramePacket, i int) *rayWind {
	in := &p.Instances[i]
	mat, ok := r.material(in.Material)
	if !ok || mat.margin == 0 || mat.wind == (gfx.WindBend{Push: mat.wind.Push}) { // rays see plants upright
		return nil
	}
	return &rayWind{uint32(i + 1), in.Transform, in.Transform.Inv(), mat.wind, windfield.Pack(p.Environment.Wind)}
}

func (w *rayWind) apply(pos mgl32.Vec3, height, tip float32) mgl32.Vec3 {
	if w.field[1][3] == 0 {
		return pos
	}
	world := w.model.Mul4x1(pos.Vec4(1)).Vec3()
	world = windfield.Offset(&w.field, w.bend, world, height, tip)
	return w.inverse.Mul4x1(world.Vec4(1)).Vec3()
}

// Only wind-affected rigid parts need a refittable tree. Reuse the packed
// rest triangles in BVH order instead of keeping a second vertex array.
func (m *rtMesh) poseSource(index uint32, w *rayWind) *rtDeform {
	if m.deform != nil || w == nil {
		return m.deform
	}
	part := &m.parts[index]
	if part.rigid != nil {
		return part.rigid
	}
	endN, endT := m.nNodes, m.nTris
	if int(index)+1 < len(m.parts) {
		next := &m.parts[index+1]
		endN, endT = next.nodeOff, next.triOff
	}
	rest := m.tris[part.triOff*rayTriangleSize : endT*rayTriangleSize]
	part.rigid = &rtDeform{rest: rest, uv: part.uv}
	part.tree = make([]bvhNode, endN-part.nodeOff)
	for i := range part.tree {
		b := m.nodes[(int(part.nodeOff)+i)*gpuBvhNodeSize:]
		part.tree[i] = bvhNode{leftOrFirst: binary.LittleEndian.Uint32(b[12:]), count: binary.LittleEndian.Uint32(b[28:])}
	}
	part.corners = make([]uint32, len(rest)/16)
	for i := range part.corners {
		part.corners[i] = uint32(i)
	}
	return part.rigid
}

func (d *rtDeform) count() int { return len(d.vertices) + len(d.rest)/16 }

func (a *rtPoses) bendRigid(d *rtDeform, w *rayWind) bool {
	load := func(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }
	for i := range a.vertices {
		b := d.rest[i*16:]
		pos := mgl32.Vec3{load(b), load(b[4:]), load(b[8:])}
		var tip float32
		if len(d.uv) > 0 {
			tip = load(d.uv[i*8+4:])
		}
		pos = w.apply(pos, pos[1], tip)
		if !finite(pos[:]...) {
			return false
		}
		a.vertices[i] = pos.Vec4(load(b[12:]))
	}
	return true
}
