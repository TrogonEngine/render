package render

import "github.com/trogonengine/core/contracts/gfx"

// A live mesh keeps its index topology. The simulation owns the packed
// vertex data, which is immutable from a successful update to the next one.
type rayStream struct {
	*liveGeometry
	decoded uint64
}
type rayStreamInstance struct {
	index    int
	revision uint64
}

func (s *rtScene) registerStream(id gfx.MeshID, source *gfx.MeshData, live *liveGeometry, r *Renderer) {
	if s.streams == nil {
		s.streams = make(map[gfx.MeshID]*rayStream)
	}
	s.streams[id] = &rayStream{liveGeometry: live}
	// The initial geometry is immutable and already owned by the renderer.
	s.bvh.add(bvhJob{id: id, m: source, live: true}, r.log)
}

func (v *rayStream) pose(d *rtDeform, gpu bool) uint64 {
	if v == nil {
		return 0
	}
	if !gpu && v.decoded != v.revision {
		packed := v.host()
		for i := range d.vertices {
			data := packed[i*meshVertexStride:]
			d.vertices[i] = rtVertex{pos: readStreamVec(data), normal: readStreamVec(data[12:])}
		}
		v.decoded = v.revision
	}
	return v.revision
}
