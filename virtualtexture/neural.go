package virtualtexture

import (
	"fmt"
	"image"

	"github.com/trogonengine/render/neuraltexture"
)

// FromNeuralTexture borrows a compressed square sRGB chain for the lifetime
// of the cache. Only requested tiles and their filter borders are expanded.
func FromNeuralTexture(payload []byte, tile, side int, repeat bool) (*Cache, error) {
	data, err := neuraltexture.Open(payload)
	if err != nil {
		return nil, err
	}
	w, h := data.Size()
	if !data.Format().IsSRGB() || w != h || tile < 1 || tile > 2048 || int(w)%tile != 0 {
		return nil, fmt.Errorf("virtualtexture: expected a square tiled sRGB neural texture")
	}
	read := func(p Page, dst *image.NRGBA) error {
		level := min(p.Mip, data.Levels()-1)
		size := int(w) >> level
		step := 1 << (p.Mip - level)
		// Use the centre of the footprint when a finer mip supplies the tile.
		coord := func(page, i int) int {
			x := (page*tile+i)*step + step/2
			if repeat {
				return (x + size) % size
			}
			return min(size-1, max(0, x))
		}
		return data.SampleGrid(level, dst, func(i int) int { return coord(p.X, i) }, func(i int) int { return coord(p.Y, i) })
	}
	c, err := New(Config{Tile: tile, Side: side, Pages: int(w) / tile, Read: read})
	if err != nil {
		return nil, err
	}
	c.repeat = repeat
	return c, nil
}
