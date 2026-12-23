package render

import "github.com/trogonengine/core/contracts/gfx"

// Meshes with a second UV set and vertex colours
// (gfx.MeshPosNormalUVTangentUV1Color) draw with each mesh program's
// vertex layout 1 (see extraLayout). Their pipelines are built once the
// first such mesh, rigid or skinned, is uploaded; until then the renderer
// builds nothing for them.

// vertexExtras records which kinds of mesh with the extra attributes
// have been uploaded.
type vertexExtras struct{ rigid, skinned bool }

// extraKeys are the variants of keys that draw the uploaded meshes with
// the extra attributes.
func (r *Renderer) extraKeys(keys ...gfx.PipelineKey) []gfx.PipelineKey {
	if !r.extras.rigid && !r.extras.skinned {
		return nil
	}
	var out []gfx.PipelineKey
	for _, k := range keys {
		k.VertexLayout = 1
		if r.extras.rigid {
			out = append(out, k)
		}
		if s := r.skinKey(k); r.extras.skinned && s != k {
			out = append(out, s)
		}
		out = append(out, r.morphKeys(k)...)
	}
	return out
}

// requestExtras queues the pipelines that the first mesh with the extra
// attributes, or the first skinned one, needs: the built-in ones and the
// materials'.
func (r *Renderer) requestExtras(skinned bool) {
	used := &r.extras.rigid
	if skinned {
		used = &r.extras.skinned
	}
	if *used {
		return
	}
	*used = true
	if !r.builtins {
		return
	}
	if !r.cfg.NoBackgroundPrewarm {
		keys := []gfx.PipelineKey{depthKey(false), depthKey(true), shadowKey(false), shadowKey(true), r.defMat.lit, r.defMat.capture}
		if r.temporal() {
			keys = append(keys, motionKey())
		}
		if r.msaa() || r.anyMSAA() {
			keys = append(keys, multisampled(r.defMat.lit, true))
		}
		r.cache.Request(r.extraKeys(keys...)...)
	}
	for _, m := range r.materials.All() {
		r.cache.Request(r.extraKeys(m.keys()...)...)
		if r.msaa() || r.anyMSAA() {
			r.cache.Request(r.extraKeys(multisampled(m.lit, true))...)
		}
	}
}
