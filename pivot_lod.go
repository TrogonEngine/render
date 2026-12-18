package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A pivot query selects the first cross-fade using the placement of each
// instance. It reuses the origin bounds stored for static range queries.
// Both levels run the same test independently, so the number of meshes
// at a pivot can change without a lookup table or matching packet order.
type pivotQuery struct {
	eyes        []lodView
	offset      mgl32.Vec3
	near, far   float64
	near2, far2 float64
	minFade     float32
	incoming    bool
}

func (q *pivotQuery) append(p *gfx.FramePacket, b *StaticBatch, cam instanceCamera, shadows bool) {
	if len(b.nodes) == 0 {
		return
	}
	var filter *instanceCamera
	if cam.enabled && !(shadows && b.casts) {
		cam.translate(q.offset)
		filter = &cam
	}
	p.Instances = b.appendPivots(p.Instances, filter, q, 0)
}

// Compare squared distances to whole spans. The closest point gives a
// lower bound across all eyes. One eye seeing even the farthest corner
// within Near is enough to keep the entire subtree at full resolution.
func (q *pivotQuery) span(s *staticSpan) (near, far bool) {
	far = true
	for _, view := range q.eyes {
		var closest, farthest float64
		for i, x := range view.eye {
			eye := float64(x - q.offset[i])
			lo, hi := float64(s.lo[i])-eye, float64(s.hi[i])-eye
			d := max(0, lo, -hi)
			closest += d * d
			farthest += max(lo*lo, hi*hi)
		}
		if farthest <= q.near2 && q.minFade == 0 {
			return true, false
		}
		if closest < q.far2 {
			far = false
		}
	}
	return false, far
}

func (q *pivotQuery) fade(t *mgl32.Mat4) float32 {
	d2 := math.MaxFloat64
	for _, view := range q.eyes {
		var sq float64
		for i, x := range view.eye {
			d := float64(t[12+i]) - float64(x-q.offset[i])
			sq += d * d
		}
		d2 = min(d2, sq)
	}
	if d2 >= q.far2 {
		return 1
	}
	if d2 <= q.near2 {
		return q.minFade
	}
	t0 := float32((math.Sqrt(d2) - q.near) / (q.far - q.near))
	return max(q.minFade, t0*t0*(3-2*t0))
}

func (b *StaticBatch) appendPivots(dst []gfx.Instance, cam *instanceCamera, q *pivotQuery, i uint32) []gfx.Instance {
	node, s := &b.nodes[i], &b.spans[i]
	if cam != nil && cam.outside(node) {
		return dst
	}
	near, far := q.span(s)
	if near || far {
		if far != q.incoming {
			return dst
		}
		if cam == nil || node.count != 0 || cam.encloses(node) {
			return append(dst, b.instances[s.first:s.end]...)
		}
		return b.appendNode(dst, cam, i)
	}
	if node.count == 0 {
		dst = b.appendPivots(dst, cam, q, node.leftOrFirst)
		return b.appendPivots(dst, cam, q, node.leftOrFirst+1)
	}
	for j := s.first; j < s.end; j++ {
		in := &b.instances[j]
		f := q.fade(&in.Transform)
		if q.incoming && f <= 0 || !q.incoming && f >= 1 {
			continue
		}
		dst = append(dst, *in)
		if f > 0 && f < 1 {
			if q.incoming {
				f = -f
			}
			dst[len(dst)-1].Fade = f
		}
	}
	return dst
}
