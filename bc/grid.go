package bc

import (
	"fmt"
	"image"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/texcodec"
)

// SampleGrid decodes a Cartesian grid of texels from one square compressed
// mip. Coordinates map destination pixel indices to source texels.
func SampleGrid(f gfx.TextureFormat, size int, src []byte, dst *image.NRGBA, xAt, yAt func(int) int) error {
	if size <= 0 || size > 1<<26 || !f.IsCompressed() || uint64(len(src)) != gfx.LevelBytes(f, uint32(size), uint32(size), 0) {
		return fmt.Errorf("bc: invalid compressed mip")
	}
	if !f.IsBC() {
		return sampleDecoded(f, size, src, dst, xAt, yAt)
	}
	var block [16][4]byte
	last := -1
	for j := dst.Rect.Min.Y; j < dst.Rect.Max.Y; j++ {
		y := yAt(j)
		for i := dst.Rect.Min.X; i < dst.Rect.Max.X; i++ {
			x := xAt(i)
			if uint(x) >= uint(size) || uint(y) >= uint(size) {
				return fmt.Errorf("bc: sample outside mip")
			}
			off := ((y/4)*((size+3)/4) + x/4) * f.BlockBytes()
			if off != last {
				if err := decodeBlock(f, src[off:off+f.BlockBytes()], &block); err != nil {
					return err
				}
				last = off
			}
			copy(dst.Pix[dst.PixOffset(i, j):], block[(y%4)*4+x%4][:])
		}
	}
	return nil
}

// AlphaPlane extracts a tightly packed R8 channel without allocating a
// decoded color image. An opaque level returns nil. Non-opaque results
// have zero padding to a four-byte boundary for storage buffer writes.
func AlphaPlane(f gfx.TextureFormat, w, h uint32, src []byte) ([]byte, error) {
	if w == 0 || h == 0 || !f.IsCompressed() || uint64(len(src)) != gfx.LevelBytes(f, w, h, 0) || uint64(w)*uint64(h) > uint64(^uint(0)>>1)-3 {
		return nil, fmt.Errorf("bc: invalid alpha mip")
	}
	if !f.IsBC() {
		return alphaDecoded(f, w, h, src)
	}
	var plane []byte
	var block [16][4]byte
	bs := f.BlockBytes()
	for by := range (h + 3) / 4 {
		for bx := range (w + 3) / 4 {
			if err := decodeBlock(f, src[:bs], &block); err != nil {
				return nil, err
			}
			src = src[bs:]
			for y := range min(uint32(4), h-by*4) {
				for x := range min(uint32(4), w-bx*4) {
					a := block[y*4+x][3]
					if a == 255 {
						continue
					}
					if plane == nil {
						n := int(w) * int(h)
						plane = make([]byte, (n+3)&^3)
						for i := range n {
							plane[i] = 255
						}
					}
					plane[int(by*4+y)*int(w)+int(bx*4+x)] = a
				}
			}
		}
	}
	return plane, nil
}

// sampleDecoded is SampleGrid for the formats texcodec decodes: it
// decodes the whole level once.
func sampleDecoded(f gfx.TextureFormat, size int, src []byte, dst *image.NRGBA, xAt, yAt func(int) int) error {
	pix, err := texcodec.Decode(f, size, size, src)
	if err != nil {
		return err
	}
	for j := dst.Rect.Min.Y; j < dst.Rect.Max.Y; j++ {
		y := yAt(j)
		for i := dst.Rect.Min.X; i < dst.Rect.Max.X; i++ {
			x := xAt(i)
			if uint(x) >= uint(size) || uint(y) >= uint(size) {
				return fmt.Errorf("bc: sample outside mip")
			}
			copy(dst.Pix[dst.PixOffset(i, j):], pix[4*(y*size+x):][:4])
		}
	}
	return nil
}

// alphaDecoded is AlphaPlane for the formats texcodec decodes.
func alphaDecoded(f gfx.TextureFormat, w, h uint32, src []byte) ([]byte, error) {
	pix, err := texcodec.Decode(f, int(w), int(h), src)
	if err != nil {
		return nil, err
	}
	n := int(w) * int(h)
	for i := range n {
		if pix[4*i+3] != 255 {
			plane := make([]byte, (n+3)&^3)
			for k := range n {
				plane[k] = pix[4*k+3]
			}
			return plane, nil
		}
	}
	return nil, nil
}
