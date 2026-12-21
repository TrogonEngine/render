package render

import (
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// RayInstancesVisited counts packet records inspected during the latest
// frame's ray preparation. A retained camera-only frame needs none.
func (r *Renderer) RayInstancesVisited() int { return r.rt.visited }

// patchRayScene maintains a stable packet-to-leaf mapping. A visibility
// change or an expensive tree falls back before touching GPU mirrors.
func (r *Renderer) patchRayScene(p *gfx.FramePacket, edits []int) (bool, error) {
	s := &r.rt
	c, t := &s.top, &s.tlas
	if len(s.tlasData) < len(t.nodes)*gpuBvhNodeSize || len(s.instanceData) < len(t.order)*gpuRtInstanceSize {
		return false, nil
	}
	for _, i := range edits {
		in := &p.Instances[i]
		if mat, ok := r.material(in.Material); ok && mat.blend && mat.base[3]*in.Color[3] <= 0 {
			return false, nil
		}
	}
	s.visited = len(edits)
	c.start()
	for _, i := range edits {
		in, g := &p.Instances[i], s.geometry[i]
		t.lo[i], t.hi[i] = transformBox(in.Transform, g.lo, g.hi)
		c.touch(t, i)
	}
	if !c.refit(t) {
		// Invalidate the leaf order as well as the packed tree. The
		// ordinary upload must rebuild even though the bounds now agree.
		t.nodes = t.nodes[:0]
		return false, nil
	}
	var nodes, records instanceUploads
	slices.Sort(c.changed)
	for _, k := range c.changed {
		at := int(k) * gpuBvhNodeSize
		appendNodes(s.tlasData[:at], t.nodes[k:k+1], nil)
		nodes.split(at, at+gpuBvhNodeSize)
	}
	if err := nodes.write(r.dev, s.tlasNodes, s.tlasData); err != nil {
		s.tlasData = s.tlasData[:0]
		return false, err
	}
	for _, i := range edits {
		slot := t.nodes[c.leaf[i]].leftOrFirst
		in := &p.Instances[i]
		record := r.rayRecord(in, s.geometry[i])
		if mat, ok := r.material(in.Material); ok && (mat.mask || mat.blend) {
			record.Offsets[2] = math.Float32bits(mat.base[3] * in.Color[3])
			record.Offsets[3] = s.inst[slot].Offsets[3]
		}
		if s.inst[slot] == record {
			continue
		}
		s.inst[slot] = record
		record.Encode(s.instanceData[int(slot)*gpuRtInstanceSize:])
		c.records = append(c.records, slot)
	}
	slices.Sort(c.records)
	for _, slot := range c.records {
		at := int(slot) * gpuRtInstanceSize
		records.split(at, at+gpuRtInstanceSize)
	}
	if err := records.write(r.dev, s.instances, s.instanceData); err != nil {
		s.instanceData = s.instanceData[:0]
		return false, err
	}
	return true, nil
}
