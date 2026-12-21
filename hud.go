package render

import (
	"fmt"
	"image"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type surfaceHUD struct {
	image   *image.RGBA
	texture gfx.TextureID
	scale   float32
	opacity float32
}

// SetSurfaceHUD stages an sRGB overlay with transparent gaps for the built-in tone mapper.
// Call before Render on the draw thread. Reuse immutable images
// across swaps. One of another size, such as after a resize of the window,
// makes a new texture. A nil image hides the prompt without an upload.
func (r *Renderer) SetSurfaceHUD(img *image.RGBA, dpi float32) error {
	return r.SetSurfaceHUDFade(img, dpi, 0)
}

// SetSurfaceHUDFade varies opacity independently of the image upload.
// The overlay consists of opaque sRGB pixels and transparent black gaps.
// A fade of 0 shows the image at full opacity and 255 hides it.
func (r *Renderer) SetSurfaceHUDFade(img *image.RGBA, dpi float32, fade uint8) error {
	h := &r.hud
	if img == nil && h.scale != 0 || img != nil && (img != h.image || h.scale != dpi || h.opacity != float32(255-fade)/255) {
		r.viewCache.valid = false
	}
	if img == nil {
		h.scale = 0
		return nil
	}
	if img != h.image {
		w, height := img.Rect.Dx(), img.Rect.Dy()
		if w <= 0 || height <= 0 || img.Stride != w*4 || img.Stride <= 0 || height > len(img.Pix)/img.Stride {
			return fmt.Errorf("render: invalid HUD image")
		}
		old := h.texture
		created := old == 0 || h.image.Rect.Size() != img.Rect.Size()
		if created {
			tex, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "surface.hud", Width: uint32(w), Height: uint32(height), Format: gfx.FormatRGBA8UnormSRGB, Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture})
			if err != nil {
				return err
			}
			h.texture = tex
		}
		if err := r.dev.WriteTexture(h.texture, 0, 0, img.Pix[:img.Stride*height]); err != nil {
			if created {
				r.Defer(h.texture.Resource())
				h.texture = old
			}
			return err
		}
		if created && old != 0 {
			r.Defer(old.Resource())
			for i := range r.views { // the next frame binds the new one
				if t := &r.views[i]; t.hudGroup != 0 {
					r.Defer(t.hudGroup.Resource())
					t.hudGroup = 0
				}
				if l := &r.views[i].lens; l.postHUD {
					r.Defer(l.post.Resource())
					l.post = 0
				}
			}
		}
		h.image = img
	}
	h.scale = dpi
	h.opacity = float32(255-fade) / 255
	return nil
}

func (h *surfaceHUD) rect(w, hgt uint32) mgl32.Vec4 {
	width, height := float32(w), float32(hgt)
	iw, ih := float32(h.image.Rect.Dx()), float32(h.image.Rect.Dy())
	scale := min(h.scale, width*.94/iw, height*.94/ih)
	return mgl32.Vec4{(width - iw*scale) / 2, max(0, height-(ih+34)*scale), 1 / (iw * scale), 1 / (ih * scale)}
}
