package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// MeshUpload holds an unpublished mesh. Use it on the renderer thread.
type MeshUpload struct {
	owner             *Renderer
	source            *gfx.MeshData
	mesh              mesh
	vertices, indices []byte
	targets           []morphTarget
	deltas            []uint32
	offset            int
}

// BeginMeshUpload validates and allocates a mesh without writing GPU data.
// Keep m and its slices immutable until Step finishes or Cancel returns.
// Call Step once per frame to spread the transfer over a prefetch window.
// Morph targets require additional buffers and must use CreateMesh.
func (r *Renderer) BeginMeshUpload(m *gfx.MeshData) (*MeshUpload, error) {
	if r.closed {
		return nil, gfx.ErrClosed
	}
	if m == nil || len(m.Morphs) != 0 {
		return nil, fmt.Errorf("render: staged uploads require a mesh without morph targets")
	}
	u := new(MeshUpload)
	if err := r.prepareMesh(m, u, false); err != nil {
		return nil, err
	}
	if r.pendingMeshes == nil {
		r.pendingMeshes = make(map[*MeshUpload]struct{})
	}
	r.pendingMeshes[u] = struct{}{}
	return u, nil
}

// Step writes up to budget bytes, rounded down to four-byte alignment.
// Zero ID and nil error means more steps are needed. A transfer error
// releases the buffers. An invalid budget leaves the upload unchanged.
func (u *MeshUpload) Step(budget int) (gfx.MeshID, error) {
	if u.owner == nil {
		return 0, gfx.ErrClosed
	}
	if _, ok := u.owner.pendingMeshes[u]; !ok {
		return 0, gfx.ErrClosed
	}
	if budget < 4 {
		return 0, fmt.Errorf("render: mesh upload needs at least four bytes")
	}
	budget &^= 3
	for budget > 0 {
		buf, data := u.mesh.vbuf, u.vertices
		if len(data) == 0 {
			buf, data = u.mesh.ibuf, u.indices
		}
		n := min(budget, len(data)-u.offset)
		if err := u.owner.dev.WriteBuffer(buf, uint64(u.offset), data[u.offset:u.offset+n]); err != nil {
			u.Cancel()
			return 0, err
		}
		u.offset += n
		budget -= n
		if u.offset == len(data) {
			u.offset = 0
			if len(u.vertices) > 0 {
				u.vertices = nil
				continue
			}
			id, err := u.publish(true)
			delete(u.owner.pendingMeshes, u)
			*u = MeshUpload{}
			return id, err
		}
	}
	return 0, nil
}

func (u *MeshUpload) release() {
	_ = u.owner.dev.Release(u.mesh.vbuf.Resource())
	_ = u.owner.dev.Release(u.mesh.ibuf.Resource())
}

// Cancel releases an incomplete upload. Repeated calls are harmless.
// Closing the renderer cancels all outstanding uploads.
func (u *MeshUpload) Cancel() {
	if u.owner == nil {
		return
	}
	if _, ok := u.owner.pendingMeshes[u]; !ok {
		return
	}
	u.release()
	delete(u.owner.pendingMeshes, u)
	*u = MeshUpload{}
}
