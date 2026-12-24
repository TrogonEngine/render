package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A camera-only packet can reject offscreen rigid instances before sorting,
// packing and upload. Shared views and room captures need the full scene.
// Shadow casters also stay in the packet even when behind the camera.
type instanceCamera struct {
	planes           casterFrustum
	near             mgl32.Vec4
	nearLength       float32
	enabled, shadows bool
}

func (r *Renderer) instanceCamera(p *gfx.FramePacket, count int) instanceCamera {
	if count < 64 || !r.singleCamera(p) {
		return instanceCamera{}
	}
	return r.packetCamera(p, r.hasShadowLights(p))
}

func (r *Renderer) singleCamera(p *gfx.FramePacket) bool {
	return !r.cfg.NoInstanceCulling && r.builtins && len(p.Views) == 1 && len(p.Probes) == 0
}

func (r *Renderer) hasShadowLights(p *gfx.FramePacket) bool {
	if r.sunShadows(p) || r.moonShadows(p) {
		return true
	}
	for i := range p.Lights {
		if p.Lights[i].Shadows {
			return true
		}
	}
	return false
}

func (r *Renderer) packetCamera(p *gfx.FramePacket, shadows bool) instanceCamera {
	if !r.singleCamera(p) {
		return instanceCamera{}
	}
	v := &p.Views[0]
	return cameraFrustum(v.Proj.Mul4(v.View), shadows)
}

// Cache the near-plane length with the side and far planes. A view can
// test thousands of batches and decals against the same projection.
func cameraFrustum(vp mgl32.Mat4, shadows bool) instanceCamera {
	near := vp.Row(3).Sub(vp.Row(2))
	return instanceCamera{planes: casterPlanes(vp), near: near, nearLength: near.Vec3().Len(), enabled: true, shadows: shadows}
}

func (c *instanceCamera) contains(s mgl32.Vec4) bool {
	return c.near[0]*s[0]+c.near[1]*s[1]+c.near[2]*s[2]+c.near[3] >= -s[3]*c.nearLength && c.planes.inside(s)
}

// Take the determinant of the linear part directly. Constructing an
// intermediate 3x3 matrix extracts all four columns on this hot path.
func mirroredTransform(t *mgl32.Mat4) bool {
	return t[0]*t[5]*t[10]+t[4]*t[9]*t[2]+t[8]*t[1]*t[6]-
		t[8]*t[5]*t[2]-t[4]*t[1]*t[10]-t[0]*t[9]*t[6] < 0
}

// Read the three linear columns in place. Computing a world-space centre
// and the largest axis scale together avoids copying a matrix and extracting
// temporary columns for every candidate, including those outside the view.
// Scalar results let the caller consume the centre in registers, whether
// forming a culling sphere or measuring a joint's displacement.
func instanceBounds(t *mgl32.Mat4, c mgl32.Vec3) (cx, cy, cz, scale float32) {
	x := t[0]*t[0] + t[1]*t[1] + t[2]*t[2]
	y := t[4]*t[4] + t[5]*t[5] + t[6]*t[6]
	z := t[8]*t[8] + t[9]*t[9] + t[10]*t[10]
	return t[0]*c[0] + t[4]*c[1] + t[8]*c[2] + t[12],
		t[1]*c[0] + t[5]*c[1] + t[9]*c[2] + t[13],
		t[2]*c[0] + t[6]*c[1] + t[10]*c[2] + t[14],
		float32(math.Sqrt(float64(max(x, y, z))))
}

// translate expresses the camera planes in the local space of a placement.
func (c *instanceCamera) translate(offset mgl32.Vec3) {
	c.near[3] += c.near.Vec3().Dot(offset)
	for i := range c.planes {
		p := &c.planes[i]
		p.offset += p.normal.Dot(offset)
	}
}
