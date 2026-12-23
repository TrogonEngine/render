package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Cable is an open centreline and a physical radius in model units.
// Use closely spaced points on bends. Endpoints have flat, open ends.
type Cable struct {
	Points []mgl32.Vec3
	Radius float32
}

// CableMesh batches thin wires into a single mesh for CreateCableMaterial.
// Each pair of vertices shares a centreline tangent. The vertex shader
// expands the pair for the active view, including a pixel of filter support.
func CableMesh(cables ...Cable) (*gfx.MeshData, error) {
	if len(cables) == 0 {
		return nil, fmt.Errorf("render: empty cable mesh")
	}
	m := &gfx.MeshData{Label: "cables", Format: gfx.MeshPosNormalUVTangent}
	var lo, hi mgl32.Vec3
	for k, c := range cables {
		if len(c.Points) < 2 || !finite(c.Radius) || c.Radius <= 0 {
			return nil, fmt.Errorf("render: cable %d needs a positive radius and at least two points", k)
		}
		var previous mgl32.Vec3
		for i, p := range c.Points {
			for j, v := range p {
				if k == 0 && i == 0 {
					lo[j], hi[j] = v, v
				}
				lo[j], hi[j] = min(lo[j], v-c.Radius), max(hi[j], v+c.Radius)
			}
			axis := previous
			if i+1 < len(c.Points) {
				next := c.Points[i+1].Sub(p)
				if length := next.LenSqr(); !finite(length) || length <= 1e-16 {
					return nil, fmt.Errorf("render: cable %d invalid segment at point %d", k, i)
				}
				previous = next.Normalize()
				axis = axis.Add(previous)
				if axis.LenSqr() < 1e-8 {
					return nil, fmt.Errorf("render: cable %d reverses at point %d", k, i)
				}
				axis = axis.Normalize()
			}
			base := uint32(len(m.Vertices) / gfx.MeshFullVertexFloats)
			for _, side := range [...]float32{-1, 1} {
				m.Vertices = append(m.Vertices, p[0], p[1], p[2], axis[0], axis[1], axis[2], side, c.Radius, 1, 0, 0, 1)
			}
			if i > 0 {
				m.Indices = append(m.Indices, base-2, base-1, base, base, base-1, base+1)
			}
		}
	}
	// The shadow cache and frustum tests use the uploaded vertex bounds.
	// Include the physical width without adding triangles to the centreline.
	for _, p := range [...]mgl32.Vec3{lo, hi} {
		m.Vertices = append(m.Vertices, p[0], p[1], p[2], 0, 1, 0, 0, 0, 1, 0, 0, 1)
	}
	return m, nil
}

const cableShader = "trogon.cable"

// CreateCableMaterial lights a CableMesh with the scene's lights and fog.
// The ribbons use alpha coverage, test opaque depth and cast raster shadows
// at the physical cable radius. Set Instance.ReflectInWater for planar reflections.
// Use a rigid, uniformly scaled instance without a MotionID.
func (r *Renderer) CreateCableMaterial(params gfx.MaterialParams) (gfx.MaterialID, error) {
	if r.closed {
		return 0, gfx.ErrClosed
	}
	if !r.builtins || r.inFrame {
		return 0, fmt.Errorf("render: cable materials require built-ins and creation between frames")
	}
	if !r.cache.has(cableShader) {
		if err := r.RegisterShader(r.MaterialProgram(cableShader, "#include \"lit.wgsl\"\n", "CABLE")); err != nil {
			return 0, err
		}
	}
	return r.CreateMaterial(&gfx.MaterialDesc{
		Label: "cable", Shader: cableShader, Features: []string{"CABLE"},
		Params: params, Alpha: gfx.AlphaBlend, DoubleSided: true,
	})
}
