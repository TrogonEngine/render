package window

import (
	"fmt"
	"image"
	"time"

	"github.com/gogpu/gpucontext"
	gogpu "github.com/trogonengine/platform"
)

// DrawPanel composites the UI after the 3D pass. The caller supplies a
// packed, immutable RGBA image and reuses it until the panel changes.
// Call only in the draw half. A nil image hides the panel.
func (p *Plugin) DrawPanel(img *image.RGBA) error {
	return p.drawSurface(img, false, false, 0)
}

// DrawOverlay composites a full-window, premultiplied UI layer.
func (p *Plugin) DrawOverlay(img *image.RGBA) error { return p.drawSurface(img, true, false, 0) }

// DrawPrompt anchors a compact interaction prompt at the lower edge.
func (p *Plugin) DrawPrompt(img *image.RGBA) error { return p.drawSurface(img, false, true, 0) }

// DrawPanelAtScale uses a caller-supplied physical scale shared with hit testing.
func (p *Plugin) DrawPanelAtScale(img *image.RGBA, scale float32) error {
	return p.drawSurface(img, false, false, scale)
}

func (p *Plugin) drawSurface(img *image.RGBA, full, bottom bool, dpi float32) error {
	if img == nil {
		return nil
	}
	if p.dc == nil {
		return fmt.Errorf("window: DrawPanel outside FrameDraw")
	}
	w, h := p.dc.SurfaceSize()
	if w == 0 || h == 0 {
		return nil
	}
	if p.panelImage != img {
		iw, ih := img.Rect.Dx(), img.Rect.Dy()
		if img.Stride != 4*iw || iw <= 0 || ih <= 0 {
			return fmt.Errorf("window: invalid panel size")
		}
		if p.panel != nil && p.panel.Width() == iw && p.panel.Height() == ih {
			if err := p.panel.UpdateData(img.Pix); err != nil {
				return err
			}
		} else {
			tex, err := p.dc.AsTextureDrawer().TextureCreator().NewTextureFromRGBA(iw, ih, img.Pix)
			if err != nil {
				return err
			}
			if p.panel != nil {
				p.panel.Destroy()
			}
			p.panel = tex.(*gogpu.Texture)
			p.panelScratch = nil
			p.panel.SetPremultiplied(true)
		}
		p.panelImage = img
	}
	if dpi <= 0 {
		dpi = float32(p.dc.ScaleFactor())
	}
	ox, oy, scale := panelBounds(int(w), int(h), dpi, img)
	width, height := float32(p.panel.Width())*scale, float32(p.panel.Height())*scale
	if bottom {
		oy = max(0, float32(h)-height-34*scale)
	}
	if full {
		ox, oy, width, height = 0, 0, float32(w), float32(h)
	}
	p.dc.MarkPreserveContent()
	err := p.dc.DrawTextureScaled(p.panel, ox, oy, width, height)
	if err == nil {
		if !p.gotImage {
			p.acquired.Store(time.Now().UnixNano())
		}
		p.asked, p.gotImage = true, true
	}
	return err
}

// PanelPoint converts physical framebuffer coordinates back to UI pixels.
func (p *Plugin) PanelPoint(img *image.RGBA, x, y float32) (float32, float32) {
	if img == nil {
		return -1, -1
	}
	return p.PanelPointAtScale(img, x, y, float32(p.ScaleFactor()))
}

// PanelPointAtScale is the inverse of DrawPanelAtScale.
func (p *Plugin) PanelPointAtScale(img *image.RGBA, x, y, dpi float32) (float32, float32) {
	if img == nil {
		return -1, -1
	}
	w, h := p.FramebufferSize()
	ox, oy, scale := panelBounds(w, h, dpi, img)
	if scale <= 0 {
		return -1, -1
	}
	return (x - ox) / scale, (y - oy) / scale
}

func panelBounds(w, h int, dpi float32, img *image.RGBA) (x, y, scale float32) {
	iw, ih := float32(img.Rect.Dx()), float32(img.Rect.Dy())
	scale = min(dpi, float32(w)*.94/iw, float32(h)*.94/ih)
	return (float32(w) - iw*scale) / 2, (float32(h) - ih*scale) / 2, scale
}

// DrawOverlayRegion refreshes a changed rectangle in a retained overlay.
// When the surface has no matching cached texture drawSurface uploads it.
func (p *Plugin) DrawOverlayRegion(img *image.RGBA, region image.Rectangle) error {
	if img != nil && img == p.panelImage && p.panel != nil && !region.Empty() {
		if p.dc == nil || !region.In(img.Rect) {
			return fmt.Errorf("window: invalid overlay update")
		}
		data, layout, err := p.overlayData(img, region)
		if err != nil {
			return err
		}
		if err := p.panel.UpdateRegion(region, data, layout); err != nil {
			return err
		}
	}
	return p.DrawOverlay(img)
}

// overlayData prepares a non-empty dirty rectangle inside a cached panel.
// The staging belt reserves the entire source pitch for every row. For a
// narrow panel, pack just its texels at GPU row alignment before WriteTexture
// takes its copy. The returned slice is valid until the next upload.
func (p *Plugin) overlayData(img *image.RGBA, region image.Rectangle) ([]byte, gpucontext.ImageDataLayout, error) {
	start := img.PixOffset(region.Min.X, region.Min.Y)
	row := 4 * region.Dx()
	if start < 0 || img.Stride < row || start > len(img.Pix)-row ||
		region.Dy()-1 > (len(img.Pix)-start-row)/img.Stride {
		return nil, gpucontext.ImageDataLayout{}, fmt.Errorf("window: truncated overlay data")
	}
	const align = 256
	pitch := (row + align - 1) &^ (align - 1)
	// Keep the direct path when packing and staging would copy more data.
	if pitch > img.Stride/2 {
		return img.Pix, gpucontext.ImageDataLayout{Offset: start, BytesPerRow: img.Stride}, nil
	}
	size := pitch * region.Dy()
	if cap(p.panelScratch) < size {
		p.panelScratch = make([]byte, size)
	}
	buf := p.panelScratch[:size]
	for y := range region.Dy() {
		i := start + y*img.Stride
		dst := buf[y*pitch : (y+1)*pitch]
		copy(dst, img.Pix[i:i+row])
		clear(dst[row:])
	}
	return buf, gpucontext.ImageDataLayout{BytesPerRow: pitch}, nil
}
