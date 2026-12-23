package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// liveGeometry publishes successful submissions to every consumer at once.
// GPU-only frames never materialize a host copy of custom vertex motion.
type liveGeometry struct {
	revision, giRevision uint64
	data                 []byte
	lazy                 *DeformationStream
}

func (v *liveGeometry) publish(r *Renderer, id gfx.MeshID, buf gfx.BufferID, ignoreTint bool) {
	v.revision++
	r.autoGI.positions(id, buf, v, ignoreTint)
	r.viewCache.valid = false
}

func (v *liveGeometry) host() []byte {
	if v.lazy != nil {
		v.data = v.lazy.evaluate(v.data, v.lazy.controls)
		v.lazy = nil
	}
	return v.data
}

// Deformation defines a fixed-topology, object-space vertex effect. Vertex
// must be a pure function of the original position, normal, index and controls.
// It runs on devices without compute and at most once per vertex per revision
// when portable rays or CPU probe trees also require the result.
//
// Optional WGSL defines the same function for Vulkan, DX12 and Metal:
//
// fn deform_vertex(i: u32, p: vec3<f32>, n: vec3<f32>, controls: vec4<f32>) -> DeformedVertex
//
// Construct the result with DeformedVertex(position, normal). UVs, tangents
// and topology stay fixed. MaxDisplacement bounds the length of the offset
// from each original position in mesh units and expands the culling bounds.
type Deformation struct {
	MaxDisplacement float32
	Vertex          func(index uint32, position, normal mgl32.Vec3, controls mgl32.Vec4) (mgl32.Vec3, mgl32.Vec3)
	WGSL            string
}

// DeformationStream shares a single output mesh between raster, shadows,
// automatic GI and rays. Use on the render thread between frames.
type DeformationStream struct {
	r             *Renderer
	id            gfx.MeshID
	effect        Deformation
	rest, scratch []byte
	live          liveGeometry
	controls      mgl32.Vec4
	revision      uint64
	compute       deformationCompute
}

// NewDeformationStream snapshots a rigid mesh. The initial mesh is the rest
// pose. Pass Mesh() to instances and Close the stream when no longer needed.
func (r *Renderer) NewDeformationStream(m *gfx.MeshData, effect Deformation) (*DeformationStream, error) {
	if err := r.optionAllowed("deformation streams"); err != nil {
		return nil, err
	}
	if m == nil || len(m.Vertices) == 0 || len(m.Vertices)%m.Format.Floats() != 0 || m.Format > gfx.MeshPosNormalUVTangent ||
		len(m.Skin) != 0 || len(m.Morphs) != 0 || len(m.LODs) != 0 || len(m.Meshlets) != 0 {
		return nil, fmt.Errorf("render: deformation streams require a fixed rigid mesh without LODs or meshlets")
	}
	if effect.Vertex == nil || effect.MaxDisplacement < 0 || !finite(effect.MaxDisplacement*effect.MaxDisplacement) {
		return nil, fmt.Errorf("render: deformation requires a vertex function and finite nonnegative displacement bound")
	}
	if !finite(m.Vertices...) {
		return nil, fmt.Errorf("render: invalid rest geometry")
	}
	source := *m
	source.Indices = slices.Clone(m.Indices)
	source.Submeshes = slices.Clone(m.Submeshes)
	source.Format = gfx.MeshPosNormalUVTangent
	if m.Format == source.Format {
		source.Vertices = slices.Clone(m.Vertices)
	} else {
		b := widenVertices(m)
		source.Vertices = make([]float32, len(b)/4)
		for i := range source.Vertices {
			source.Vertices[i] = readStreamFloat(b[i*4:])
		}
	}
	id, err := r.createMesh(&source, false)
	if err != nil {
		return nil, err
	}
	d := &DeformationStream{r: r, id: id, effect: effect, rest: floatBytes(source.Vertices)}
	mesh, _ := r.meshes.Get(meshHandle(id))
	mesh.deformation = d
	mesh.radius += effect.MaxDisplacement
	for i := range mesh.half {
		mesh.half[i] += effect.MaxDisplacement
	}
	if mesh.storage && effect.WGSL != "" && r.dev.Caps().Backend.DesktopCompute() {
		if err = d.compute.init(r, mesh.vbuf, d.rest, effect); err != nil {
			d.compute.free(r)
			if !errors.Is(err, gfx.ErrUnsupported) {
				return nil, errors.Join(err, d.Close())
			}
		}
	}
	if !r.cfg.DisableRayTracing {
		r.rt.registerStream(id, &source, &d.live, r)
	}
	return d, nil
}

func readStreamFloat(data []byte) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(data))
}

func readStreamVec(data []byte) mgl32.Vec3 {
	return mgl32.Vec3{readStreamFloat(data), readStreamFloat(data[4:]), readStreamFloat(data[8:])}
}

func (d *DeformationStream) evaluate(dst []byte, c mgl32.Vec4) []byte {
	dst = append(dst[:0], d.rest...)
	for i := 0; i < len(dst); i += meshVertexStride {
		p, n := readStreamVec(d.rest[i:]), readStreamVec(d.rest[i+12:])
		pos, norm := d.effect.Vertex(uint32(i/meshVertexStride), p, n, c)
		if pos.Sub(p).LenSqr() <= d.effect.MaxDisplacement*d.effect.MaxDisplacement && finite(norm.LenSqr()) {
			putFloats(dst[i:], pos[:])
			putFloats(dst[i+12:], norm[:])
		}
	}
	return dst
}

// Mesh is the handle for FramePacket.Instances.
func (d *DeformationStream) Mesh() gfx.MeshID { return d.id }

// GPU reports whether the output buffer is written by a compute pass.
func (d *DeformationStream) GPU() bool { return d.compute.pipe != 0 }

// Update changes all consumers together. Repeated revisions with identical
// controls are free. A failed write or dispatch leaves the revision retryable.
func (d *DeformationStream) Update(revision uint64, controls mgl32.Vec4) error {
	if d.r == nil {
		return gfx.ErrClosed
	}
	r := d.r
	if err := r.optionAllowed("deformation updates"); err != nil {
		return err
	}
	if !finite(controls[:]...) {
		return fmt.Errorf("render: nonfinite deformation controls")
	}
	if d.live.revision != 0 && d.revision == revision && d.controls == controls {
		return nil
	}
	m, ok := r.meshes.Get(meshHandle(d.id))
	if !ok {
		return gfx.ErrInvalidHandle
	}
	if d.GPU() {
		if err := d.compute.dispatch(r, controls); err != nil {
			return err
		}
		d.live.lazy = d
	} else {
		d.scratch = d.evaluate(d.scratch, controls)
		if err := r.dev.WriteBuffer(m.vbuf, 0, d.scratch); err != nil {
			return err
		}
		d.live.data, d.scratch = d.scratch, d.live.data
	}
	d.revision, d.controls = revision, controls
	d.live.publish(r, d.id, m.vbuf, false)
	return nil
}

// Close releases the mesh and its compute resources.
func (d *DeformationStream) Close() error {
	if d.r == nil {
		return nil
	}
	return d.r.DestroyMesh(d.id)
}

func (d *DeformationStream) free(r *Renderer) {
	if d == nil {
		return
	}
	d.compute.free(r)
	*d = DeformationStream{}
}
