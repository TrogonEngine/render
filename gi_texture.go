package render

import (
	"fmt"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/bc"
)

// GITextureData prepares the highest supplied mip for dynamicgi.Sources.Textures.
// Call it once per asset revision. The returned texture borrows immutable RGBA8
// or BGRA8 pixels, or owns a decoded RGBA8 copy for block-compressed sources.
// The format retains the original sRGB flag so filtering can use linear light.
func GITextureData(src *gfx.TextureData) (*gfx.TextureData, error) {
	if src == nil || src.Width == 0 || src.Height == 0 || len(src.Mips) == 0 {
		return nil, fmt.Errorf("render: GI texture requires a nonempty base level")
	}
	f, w, h := src.Format, src.Width, src.Height
	if !f.IsCompressed() && f != gfx.FormatRGBA8Unorm && f != gfx.FormatRGBA8UnormSRGB &&
		f != gfx.FormatBGRA8Unorm && f != gfx.FormatBGRA8UnormSRGB {
		return nil, fmt.Errorf("render: GI texture %q: %w: format %s", src.Label, gfx.ErrUnsupported, f)
	}
	// Bound block rounding, decoder offsets and the decoded slice length
	// before doing any 32-bit arithmetic, including on wasm.
	if uint64(w)*uint64(h) > math.MaxInt32/4 {
		return nil, fmt.Errorf("render: GI texture %q is too large at %dx%d", src.Label, w, h)
	}
	pixels := src.Mips[0]
	if want := gfx.LevelBytes(f, w, h, 0); uint64(len(pixels)) != want {
		return nil, fmt.Errorf("render: GI texture %q: base level has %d bytes, want %d", src.Label, len(pixels), want)
	}
	out := *src
	if f.IsCompressed() {
		var err error
		pixels, err = bc.Decode(f, w, h, pixels)
		if err != nil {
			return nil, fmt.Errorf("render: GI texture %q: %w", src.Label, err)
		}
		out.Format = bc.DecodedFormat(f)
	}
	out.Mips = [][]byte{pixels}
	return &out, nil
}
