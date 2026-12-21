package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Bound the per-light scan independently of the number of draws. If the
// view exceeds the budget, request whole faces rather than omit receivers.
const maxShadowReceivers = 512

type shadowReceivers struct {
	bounds []mgl32.Vec4
	full   bool
}

// collect considers colour draws, including blends and materials which
// receive shadows without casting any. Casters outside the camera can
// still shadow these receivers and are culled separately by drawCasters.
func (s *shadowReceivers) collect(r *Renderer, p *gfx.FramePacket, t *viewTargets) {
	s.bounds = s.bounds[:0]
	s.full = len(p.GPUEmitters) > 0
	if s.full {
		return
	}
	for i := range p.Billboards {
		if lookOf(p, &p.Billboards[i]).Light > 0 {
			s.full = true
			return
		}
	}
	camera := t.frustum
	// Expand by the maximum temporal jitter before rejecting a sphere.
	if r.temporal() && t.nativeW > 0 && t.nativeH > 0 {
		w, h := float32(t.nativeW), float32(t.nativeH)
		camera = cameraFrustum(mgl32.Scale3D(w/(w+1), h/(h+1), 1).Mul4(r.frame.ViewProj), false)
	}
	for _, b := range r.batches {
		if b.shadowOnly {
			continue
		}
		mat, m, ok := r.batchObjects(b)
		if !ok {
			continue
		}
		if !mat.rigid || b.morphed || m.joints != 0 || m.dynamic {
			s.full = true
			return
		}
		for _, i := range r.order[b.first : b.first+b.count] {
			sphere := r.spheres[i]
			// instanceBounds uses the largest column length. Under shear
			// enlarge that bound using the largest row sum of MᵀM.
			model := &p.Instances[i].Transform
			x, y, z := model.Col(0).Vec3(), model.Col(1).Vec3(), model.Col(2).Vec3()
			xy, xz, yz := abs32(x.Dot(y)), abs32(x.Dot(z)), abs32(y.Dot(z))
			if xy+xz+yz > 0 {
				scale2 := max(x.LenSqr()+xy+xz, y.LenSqr()+xy+yz, z.LenSqr()+xz+yz)
				sphere[3] = max(sphere[3], m.radius*float32(math.Sqrt(float64(scale2)))+mat.margin)
			}
			if !finite(sphere[:]...) {
				s.full = true
				return
			}
			if !camera.contains(sphere) {
				continue
			}
			if len(s.bounds) == maxShadowReceivers {
				s.full = true
				return
			}
			s.bounds = append(s.bounds, sphere)
		}
	}
}

// tiles returns a bit per visible quadrant in texture coordinates, with
// bit 0 at top left and bit 3 at bottom right. A quadrant is the whole
// face clipped against the signs of clip X and Y. Testing the two split
// planes once per sphere avoids constructing four separate frusta.
func (s *shadowReceivers) tiles(vp mgl32.Mat4, reach mgl32.Vec4) uint8 {
	if s.full {
		return 0xf
	}
	if len(s.bounds) == 0 {
		return 0
	}
	planes := casterPlanes(vp)
	x, y := vp.Row(0), vp.Row(1)
	sx, sy := x.Vec3().Len(), y.Vec3().Len()
	var mask uint8
	for _, b := range s.bounds {
		if !reaches(b, reach) {
			continue
		}
		// slot_shadow moves the sample along the receiver normal by
		// normalOffset * .02 * distance. Include that displacement even
		// when only the offset point crosses a face or quadrant boundary.
		distance := b.Vec3().Sub(reach.Vec3()).Len() + b[3]
		b[3] += normalOffset*.02*max(.01, min(distance, reach[3])) + 1e-4
		if !planes.inside(b) {
			continue
		}
		center := b.Vec3().Vec4(1)
		u, v := x.Dot(center), y.Dot(center)
		q := uint8(0xf)
		if u < -sx*b[3] {
			q &= 0b0101
		} else if u > sx*b[3] {
			q &= 0b1010
		}
		if v > sy*b[3] {
			q &= 0b0011
		} else if v < -sy*b[3] {
			q &= 0b1100
		}
		mask |= q
		if mask == 0xf {
			break
		}
	}
	return mask
}
