package render

import (
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
)

// UploadNeuralTexture decodes a neuraltexture.Compress payload before
// applying the same mip residency and device limits as UploadTexture.
func (r *Renderer) UploadNeuralTexture(label string, payload []byte) (gfx.TextureID, error) {
	if r.closed {
		return 0, gfx.ErrClosed
	}
	tex, err := neuraltexture.Decode(payload)
	if err != nil {
		return 0, err
	}
	tex.Label = label
	return r.UploadTexture(tex)
}
