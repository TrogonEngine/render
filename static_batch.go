package render

import (
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// StaticBatch holds an immutable spatially ordered copy of rigid scenery.
// Create one per independently loaded area. Rebuild on geometry or asset
// changes, including renderer replacement. It does not own GPU resources.
type StaticBatch struct {
	owner     *Renderer
	instances []gfx.Instance
	nodes     []bvhNode
	spans     []staticSpan
	casts     bool
}

// NewStaticBatch builds a hierarchy once at load time. Instances must use
// a built-in or explicitly declared rigid shader and have valid mesh and submesh handles.
// Use Entity for picking as the output indices depend on the camera.
func (r *Renderer) NewStaticBatch(src []gfx.Instance) (*StaticBatch, error) {
	if r.closed {
		return nil, gfx.ErrClosed
	}
	if len(src) > math.MaxInt32 {
		return nil, fmt.Errorf("render: static batch too large")
	}
	b := &StaticBatch{owner: r}
	if len(src) == 0 {
		return b, nil
	}
	tree := bvhBuilder{lo: make([]mgl32.Vec3, len(src)), hi: make([]mgl32.Vec3, len(src))}
	for i := range src {
		in := &src[i]
		m, ok := r.meshes.Get(meshHandle(in.Mesh))
		if !ok || uint64(in.Submesh) >= uint64(len(m.submeshes)) {
			return nil, fmt.Errorf("render: static instance %d: invalid mesh or submesh", i)
		}
		mat, ok := r.material(in.Material)
		if !ok || !mat.rigid || m.joints != 0 || in.Palette != 0 {
			return nil, fmt.Errorf("render: static instance %d needs a rigid mesh and a bounds-preserving material", i)
		}
		b.casts = b.casts || !mat.noCast
		t := in.Transform
		center := t.Mul4x1(m.center.Vec4(1)).Vec3()
		radius := maxScale(t)*m.radius + mat.margin
		extent := mgl32.Vec3{radius, radius, radius}
		tree.lo[i], tree.hi[i] = center.Sub(extent), center.Add(extent)
		// Leave room for the builder's float32 centroid and bin arithmetic.
		const limit = math.MaxFloat32 / (4 * bvhBins)
		for k := range 3 {
			if !(tree.lo[i][k] >= -limit && tree.hi[i][k] <= limit) {
				return nil, fmt.Errorf("render: static instance %d: invalid bounds", i)
			}
		}
	}
	tree.build(16)
	b.instances = make([]gfx.Instance, len(src))
	for i, j := range tree.order {
		b.instances[i] = src[j]
	}
	b.nodes = tree.nodes
	b.indexSpans()
	return b, nil
}

// Every subtree is contiguous in BVH order. Track origin bounds separately
// from geometry bounds because a mesh can be displaced from its pivot.
type staticSpan struct {
	lo, hi     mgl32.Vec3
	first, end uint32
}

func (b *StaticBatch) indexSpans() {
	b.spans = make([]staticSpan, len(b.nodes))
	// Both children follow the parent in the builder's node array.
	for i := len(b.nodes) - 1; i >= 0; i-- {
		n := &b.nodes[i]
		s := &b.spans[i]
		if n.count == 0 {
			l, r := &b.spans[n.leftOrFirst], &b.spans[n.leftOrFirst+1]
			s.first, s.end = l.first, r.end
			for k := range 3 {
				s.lo[k], s.hi[k] = min(l.lo[k], r.lo[k]), max(l.hi[k], r.hi[k])
			}
			continue
		}
		s.first, s.end = n.leftOrFirst, n.leftOrFirst+n.count
		s.lo = b.instances[s.first].Transform.Col(3).Vec3()
		s.hi = s.lo
		for j := s.first + 1; j < s.end; j++ {
			for k := range 3 {
				x := b.instances[j].Transform[12+k]
				s.lo[k], s.hi[k] = min(s.lo[k], x), max(s.hi[k], x)
			}
		}
	}
}

// AppendStatic appends whole potentially visible leaves to the packet.
// Set the views, lights, probes and environment before calling this on the
// render thread. Keep the renderer preset fixed until Render. Passes that
// may need off-camera geometry conservatively receive the full batch.
func (r *Renderer) AppendStatic(p *gfx.FramePacket, b *StaticBatch) error {
	return r.AppendStaticAt(p, b, mgl32.Vec3{})
}

// AppendStaticAt queries a translated static batch without rebuilding its
// tree. Only the selected instances receive the origin shift. This keeps
// camera-relative worlds precise over long travel distances.
func (r *Renderer) AppendStaticAt(p *gfx.FramePacket, b *StaticBatch, offset mgl32.Vec3) error {
	return r.appendStatic(p, b, &staticQuery{offset: offset}, false)
}

// AppendStaticRange is AppendStaticAt restricted to instances whose translated
// origins lie in the inclusive packet-space box [lo, hi]. This is an explicit
// streaming window, so it applies even to shadow, probe and multi-view passes.
// Include any desired overlap for geometry extending beyond its origin.
func (r *Renderer) AppendStaticRange(p *gfx.FramePacket, b *StaticBatch, offset, lo, hi mgl32.Vec3) error {
	for k := range 3 {
		if !(lo[k] <= hi[k] && offset[k] >= -math.MaxFloat32 && offset[k] <= math.MaxFloat32) {
			return fmt.Errorf("render: invalid static batch range or offset")
		}
	}
	return r.appendStatic(p, b, &staticQuery{offset: offset, lo: lo, hi: hi}, true)
}

type staticQuery struct {
	offset, lo, hi mgl32.Vec3
}

func (r *Renderer) appendStatic(p *gfx.FramePacket, b *StaticBatch, q *staticQuery, clip bool) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if b == nil || b.owner != r {
		return fmt.Errorf("render: static batch belongs to another renderer")
	}
	if len(b.nodes) == 0 {
		return nil
	}
	cam := r.instanceCamera(p, len(b.instances))
	var filter *instanceCamera
	if cam.enabled && (!cam.shadows || !b.casts) && (r.cfg.DisableRayTracing || !p.Environment.RayTracing && r.stats.Preset != "High") {
		// Move the planes into batch space once. Avoid copying the entire
		// packet and allocating translated views at every placement.
		cam.translate(q.offset)
		filter = &cam
	}
	p.Instances = b.visit(p.Instances, filter, q, clip, 0)
	return nil
}

func (b *StaticBatch) appendNode(dst []gfx.Instance, cam *instanceCamera, i uint32) []gfx.Instance {
	return b.visit(dst, cam, &staticQuery{}, false, i)
}

func (b *StaticBatch) visit(dst []gfx.Instance, cam *instanceCamera, q *staticQuery, clip bool, i uint32) []gfx.Instance {
	n, s := &b.nodes[i], &b.spans[i]
	if clip {
		// Add the offset exactly as for the output transform. Subtracting
		// it from the limits can round differently at a shared boundary.
		clip = false
		for k := range 3 {
			lo, hi := s.lo[k]+q.offset[k], s.hi[k]+q.offset[k]
			if hi < q.lo[k] || lo > q.hi[k] {
				return dst
			}
			if lo < q.lo[k] || hi > q.hi[k] {
				clip = true
			}
		}
	}
	if cam != nil {
		if cam.outside(n) {
			return dst
		}
		if n.count == 0 && cam.encloses(n) {
			cam = nil
		}
	}
	if n.count != 0 || (!clip && cam == nil) {
		first := len(dst)
		if !clip {
			dst = append(dst, b.instances[s.first:s.end]...)
		} else {
			// Only leaves straddling the streaming boundary need individual checks.
		outer:
			for j := s.first; j < s.end; j++ {
				in := &b.instances[j]
				for k := range 3 {
					x := in.Transform[12+k] + q.offset[k]
					if x < q.lo[k] || x > q.hi[k] {
						continue outer
					}
				}
				dst = append(dst, *in)
			}
		}
		translateStatic(dst[first:], q.offset)
		return dst
	}
	dst = b.visit(dst, cam, q, clip, n.leftOrFirst)
	return b.visit(dst, cam, q, clip, n.leftOrFirst+1)
}

// Only reject the box when even the corner farthest along the inward
// normal is outside. A leaf crossing any plane goes to the regular passes.
func outsideBox(n *bvhNode, normal mgl32.Vec3, offset float32) bool {
	p := n.hi
	for k := range 3 {
		if normal[k] < 0 {
			p[k] = n.lo[k]
		}
	}
	return normal.Dot(p)+offset < 0
}

// When the entire region fits on screen, a single copy avoids visiting
// every leaf. The opposite corner is the minimum along each normal.
func (c *instanceCamera) encloses(n *bvhNode) bool {
	reversed := bvhNode{lo: n.hi, hi: n.lo}
	if outsideBox(&reversed, c.near.Vec3(), c.near[3]) {
		return false
	}
	for j := range c.planes {
		p := &c.planes[j]
		if outsideBox(&reversed, p.normal, p.offset) {
			return false
		}
	}
	return true
}

func (cam *instanceCamera) outside(n *bvhNode) bool {
	if outsideBox(n, cam.near.Vec3(), cam.near[3]) {
		return true
	}
	for j := range cam.planes {
		p := &cam.planes[j]
		if outsideBox(n, p.normal, p.offset) {
			return true
		}
	}
	return false
}
