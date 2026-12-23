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
	return FromMaterial(t, nil, nil, tile, side, repeat)
}

func textureSource(t *gfx.TextureData, tile int, repeat, srgb bool) (Source, error) {
	if t == nil || tile < 1 || tile > 2048 || t.Width != t.Height || t.Width == 0 || t.Width%uint32(tile) != 0 || len(t.Mips) == 0 ||
		t.Format.IsSRGB() != srgb || !(t.Format == gfx.FormatRGBA8UnormSRGB || t.Format == gfx.FormatRGBA8Unorm || t.Format.IsCompressed()) {
		return nil, fmt.Errorf("virtualtexture: expected a square tiled map with matching color space")
	}
	for i, m := range t.Mips {
		if uint64(len(m)) != gfx.LevelBytes(t.Format, t.Width, t.Height, uint32(i)) {
			return nil, fmt.Errorf("virtualtexture: invalid mip %d size", i)
		}
	}
	data := *t
	return func(p Page, dst *image.NRGBA) error {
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
	}, nil
}

// FromMaterial shares page addresses, borders and evictions across sRGB
// colour and linear normal XY, roughness G and metallic B maps.
func FromMaterial(t, normal, mr *gfx.TextureData, tile, side int, repeat bool) (*Cache, error) {
	base, err := textureSource(t, tile, repeat, true)
	if err != nil {
		return nil, err
	}
	cfg := Config{Tile: tile, Side: side, Pages: int(t.Width) / tile, Read: base}
	if normal == nil && mr == nil {
		c, err := New(cfg)
		if err == nil {
			c.repeat = repeat
		}
		return c, err
	}
	var sources [2]Source
	for i, src := range []*gfx.TextureData{normal, mr} {
		if src == nil {
			continue
		}
		if src.Width != t.Width {
			return nil, fmt.Errorf("virtualtexture: mismatched detail size")
		}
		sources[i], err = textureSource(src, tile, repeat, false)
		if err != nil {
			return nil, err
		}
	}
	packed := image.NewNRGBA(image.Rect(-1, -1, tile+1, tile+1))
	tmp := image.NewNRGBA(packed.Rect)
	cfg.Read = func(p Page, dst *image.NRGBA) error {
		if err := base(p, dst); err != nil {
			return err
		}
		for i := 0; i < len(packed.Pix); i += 4 {
			copy(packed.Pix[i:], []byte{128, 128, 255, 255})
		}
		for k, read := range sources {
			if read == nil {
				continue
			}
			if err := read(p, tmp); err != nil {
				return err
			}
			for i := 0; i < len(tmp.Pix); i += 4 {
				j := i + 2*k
				packed.Pix[j], packed.Pix[j+1] = tmp.Pix[i+k], tmp.Pix[i+k+1]
			}
		}
		return nil
	}
	c, err := New(cfg)
	if err != nil {
		return nil, err
	}
	c.repeat = repeat
	c.detailScratch = packed
	c.detail = texture("virtual.detail", int(c.atlas.Width), gfx.FormatRGBA8Unorm)
	c.store(0)
	return c, nil
}
