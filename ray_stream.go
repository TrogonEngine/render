package render

import (
	"encoding/binary"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A live mesh keeps its index topology. The simulation owns the packed
// vertex data, which is immutable from a successful update to the next one.
type rayStream struct {
	data              []byte
	revision, decoded uint64
}
type rayStreamInstance struct {
	index    int
	revision uint64
}

func (s *rtScene) registerStream(id gfx.MeshID, source *gfx.MeshData, r *Renderer) {
	if s.streams == nil {
		s.streams = make(map[gfx.MeshID]*rayStream)
	}
	s.streams[id] = new(rayStream)
	// The initial grid is immutable and already owned by the renderer.
	s.bvh.add(bvhJob{id: id, m: source, live: true}, r.log)
}
func (v *rayStream) pose(d *rtDeform, gpu bool) uint64 {
	if v == nil {
		return 0
	}
	if !gpu && v.decoded != v.revision {
		for i := range d.vertices {
			data := v.data[i*meshVertexStride:]
			load := func(at int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(data[at:])) }
			d.vertices[i] = rtVertex{pos: mgl32.Vec3{load(0), load(4), load(8)}, normal: mgl32.Vec3{load(12), load(16), load(20)}}
		}
		v.decoded = v.revision
	}
	return v.revision
}
