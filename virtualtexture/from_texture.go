package virtualtexture

import (
	"fmt"
	"image"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/bc"
)

// FromTexture pages a square baked base-color map. The cache borrows the mip
// bytes for its lifetime. Only blocks intersecting the requested tile and
// its filtering border are decoded, even for a single-level source.
func FromTexture(t *gfx.TextureData, tile, side int) (*Cache, error) {
	return fromTexture(t, tile, side, false)
}

// FromRepeatingTexture matches the standard material sampler at texture
// seams. The outer filter border reads from the opposite image edge.
func FromRepeatingTexture(t *gfx.TextureData, tile, side int) (*Cache, error) {
	return fromTexture(t, tile, side, true)
}

func fromTexture(t *gfx.TextureData, tile, side int, repeat bool) (*Cache, error) {
	if t == nil || tile < 1 || tile > 2048 || t.Width != t.Height || t.Width == 0 || t.Width%uint32(tile) != 0 || len(t.Mips) == 0 ||
		!(t.Format == gfx.FormatRGBA8UnormSRGB || t.Format.IsCompressed() && t.Format.IsSRGB()) {
		return nil, fmt.Errorf("virtualtexture: expected a square tiled sRGB color map")
	}
	for i, m := range t.Mips {
		if uint64(len(m)) != gfx.LevelBytes(t.Format, t.Width, t.Height, uint32(i)) {
			return nil, fmt.Errorf("virtualtexture: invalid mip %d size", i)
		}
	}
	data := *t
	cache, err := New(Config{Tile: tile, Side: side, Pages: int(t.Width) / tile, Read: func(p Page, dst *image.NRGBA) error {
		level := min(p.Mip, len(data.Mips)-1)
		size := int(data.Width) >> level
		scale := 1 << (p.Mip - level)
		src := data.Mips[level]
		// Sample the center of each footprint if the archive lacks coarse mips.
		coord := func(page, i int) int {
			x := (page*tile+i)*scale + scale/2
			if repeat {
				return (x + size) % size
			}
			return min(size-1, max(0, x))
		}
		if data.Format.IsCompressed() {
			return bc.SampleGrid(data.Format, size, src, dst, func(i int) int { return coord(p.X, i) }, func(i int) int { return coord(p.Y, i) })
		}
		for y := -1; y <= tile; y++ {
			row := coord(p.Y, y) * size
			for x := -1; x <= tile; x++ {
				s := 4 * (row + coord(p.X, x))
				copy(dst.Pix[dst.PixOffset(x, y):], src[s:s+4])
			}
		}
		return nil
	}})
	if err == nil {
		cache.repeat = repeat
	}
	return cache, err
}
