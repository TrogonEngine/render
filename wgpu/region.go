package wgpu

import (
	"fmt"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

// WriteTextureRegion updates a rectangle of the first layer and base mip of
// an RGBA8 texture with TextureCopyDst. Coordinates start at the top left.
// Data contains tightly packed rows and can be reused when this call returns.
func (d *Device) WriteTextureRegion(id gfx.TextureID, x, y, width, height uint32, data []byte) error {
	d.mu.Lock()
	obj, ok := d.textures.Get(core.Handle[textureObj](id))
	var t textureObj
	if ok {
		t = *obj
	}
	d.mu.Unlock()
	if !ok || t.borrowed {
		return d.invalid(id.Resource())
	}
	if (t.format != gfx.FormatRGBA8Unorm && t.format != gfx.FormatRGBA8UnormSRGB) || t.samples != 1 {
		return fmt.Errorf("wgpu: WriteTextureRegion(%q) requires single-sample RGBA8", t.label)
	}
	if width == 0 || height == 0 || x >= t.w || y >= t.h || width > t.w-x || height > t.h-y || uint64(len(data)) != uint64(width)*uint64(height)*4 {
		return fmt.Errorf("wgpu: WriteTextureRegion(%q) invalid %d×%d region at (%d,%d) with %d bytes", t.label, width, height, x, y, len(data))
	}
	dst := gw.ImageCopyTexture{Texture: t.t, Origin: gw.Origin3D{X: x, Y: y}}
	layout := gw.ImageDataLayout{BytesPerRow: width * 4, RowsPerImage: height}
	size := gw.Extent3D{Width: width, Height: height, DepthOrArrayLayers: 1}
	return d.recordUpload(len(data), d.queue.WriteTexture(&dst, data, &layout, &size))
}
