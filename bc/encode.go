package bc

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// Encode encodes w by h texels of tightly packed RGBA8 into format f
// (BC1, BC3, BC4 from red, BC5 from red and green, BC7 mode 6). It is
// lossy and simple; see the package documentation.
func Encode(f gfx.TextureFormat, w, h uint32, rgba []byte) ([]byte, error) {
	if !f.IsCompressed() {
		return nil, fmt.Errorf("bc: %s is not block-compressed", f)
	}
	if len(rgba) != int(w*h)*4 {
		return nil, fmt.Errorf("bc: %dx%d RGBA8 needs %d bytes, got %d", w, h, w*h*4, len(rgba))
	}
	bw, bh := (w+3)/4, (h+3)/4
	bs := f.BlockBytes()
	out := make([]byte, int(bw*bh)*bs)
	var block [16][4]byte
	for by := range bh {
		for bx := range bw {
			for y := range uint32(4) {
				for x := range uint32(4) {
					// Edge blocks repeat the last row and column.
					px, py := min(bx*4+x, w-1), min(by*4+y, h-1)
					copy(block[y*4+x][:], rgba[(py*w+px)*4:][:4])
				}
			}
			dst := out[int(by*bw+bx)*bs:][:bs]
			switch f {
			case gfx.FormatBC1RGBAUnorm, gfx.FormatBC1RGBAUnormSRGB:
				encodeColor(&block, dst)
			case gfx.FormatBC3RGBAUnorm, gfx.FormatBC3RGBAUnormSRGB:
				encodeAlpha(&block, 3, dst)
				encodeColor(&block, dst[8:])
			case gfx.FormatBC4RUnorm:
				encodeAlpha(&block, 0, dst)
			case gfx.FormatBC5RGUnorm:
				encodeAlpha(&block, 0, dst)
				encodeAlpha(&block, 1, dst[8:])
			case gfx.FormatBC7RGBAUnorm, gfx.FormatBC7RGBAUnormSRGB:
				encodeBC7(&block, dst)
			default:
				return nil, fmt.Errorf("bc: cannot encode %s", f)
			}
		}
	}
	return out, nil
}

// orient swaps the ends of the channels that fall while the widest
// channel rises, so the line from lo to hi follows the block's colours.
func orient(block *[16][4]byte, channels int, lo, hi *[4]int) {
	ref := 0
	for c := range channels {
		if hi[c]-lo[c] > hi[ref]-lo[ref] {
			ref = c
		}
	}
	var mean [4]int
	for _, p := range block {
		for c := range channels {
			mean[c] += int(p[c])
		}
	}
	for c := range channels {
		cov := 0
		for _, p := range block {
			cov += (16*int(p[c]) - mean[c]) * (16*int(p[ref]) - mean[ref])
		}
		if cov < 0 {
			lo[c], hi[c] = hi[c], lo[c]
		}
	}
}

func to565(c [4]int) uint16 {
	return uint16((c[0]*31+127)/255)<<11 | uint16((c[1]*63+127)/255)<<5 | uint16((c[2]*31+127)/255)
}

func dist3(a [4]byte, b [4]byte) int {
	s := 0
	for c := range 3 {
		d := int(a[c]) - int(b[c])
		s += d * d
	}
	return s
}

// encodeColor writes a four-colour BC1 block (opaque).
func encodeColor(block *[16][4]byte, dst []byte) {
	lo, hi := [4]int{255, 255, 255}, [4]int{}
	for _, p := range block {
		for c := range 3 {
			lo[c] = min(lo[c], int(p[c]))
			hi[c] = max(hi[c], int(p[c]))
		}
	}
	orient(block, 3, &lo, &hi)
	c0, c1 := to565(hi), to565(lo)
	if c0 < c1 {
		c0, c1 = c1, c0
	}
	var idx uint32
	if c0 != c1 {
		for i, p := range block {
			best, bd := 0, 1<<30
			for j := range 4 {
				if d := dist3(p, paletteEntry(c0, c1, j)); d < bd {
					best, bd = j, d
				}
			}
			idx |= uint32(best) << (2 * i)
		}
	}
	dst[0], dst[1], dst[2], dst[3] = byte(c0), byte(c0>>8), byte(c1), byte(c1>>8)
	dst[4], dst[5], dst[6], dst[7] = byte(idx), byte(idx>>8), byte(idx>>16), byte(idx>>24)
}

// paletteEntry returns entry j of a four-colour block's palette.
func paletteEntry(c0, c1 uint16, j int) [4]byte {
	e0, e1 := rgb565(c0), rgb565(c1)
	var p [4]byte
	for i := range 3 {
		switch j {
		case 0:
			p[i] = byte(e0[i])
		case 1:
			p[i] = byte(e1[i])
		case 2:
			p[i] = byte((2*e0[i] + e1[i]) / 3)
		default:
			p[i] = byte((e0[i] + 2*e1[i]) / 3)
		}
	}
	p[3] = 255
	return p
}

// encodeAlpha writes a BC4 block of channel c, in the eight-value mode.
func encodeAlpha(block *[16][4]byte, c int, dst []byte) {
	lo, hi := 255, 0
	for _, p := range block {
		lo = min(lo, int(p[c]))
		hi = max(hi, int(p[c]))
	}
	dst[0], dst[1] = byte(hi), byte(lo)
	var bits uint64
	if hi != lo {
		var pal [8]int
		pal[0], pal[1] = hi, lo
		for i := 1; i < 7; i++ {
			pal[i+1] = ((7-i)*hi + i*lo) / 7
		}
		for i, p := range block {
			best, bd := 0, 1<<30
			for j, v := range pal {
				if d := (int(p[c]) - v) * (int(p[c]) - v); d < bd {
					best, bd = j, d
				}
			}
			bits |= uint64(best) << (3 * i)
		}
	}
	for i := range 6 {
		dst[2+i] = byte(bits >> (8 * i))
	}
}

// bitWriter writes a 128-bit block LSB first.
type bitWriter struct {
	b   []byte
	pos uint
}

func (w *bitWriter) write(v int, n uint) {
	for i := range n {
		if v>>i&1 != 0 {
			p := w.pos + i
			w.b[p>>3] |= 1 << (p & 7)
		}
	}
	w.pos += n
}

// encodeBC7 writes a mode-6 block: RGBA endpoints at 7 bits plus a p-bit,
// 4-bit indices.
func encodeBC7(block *[16][4]byte, dst []byte) {
	clear(dst)
	var lo, hi [4]int
	for c := range 4 {
		lo[c], hi[c] = 255, 0
	}
	for _, p := range block {
		for c := range 4 {
			lo[c] = min(lo[c], int(p[c]))
			hi[c] = max(hi[c], int(p[c]))
		}
	}
	orient(block, 4, &lo, &hi)
	// Endpoint 0 has p-bit 0 and endpoint 1 p-bit 1.
	var e [2][4]int
	for c := range 4 {
		e[0][c] = lo[c] >> 1
		e[1][c] = max(hi[c]-1, 0) >> 1
	}
	full := func(k, c int) int { return e[k][c]<<1 | k }
	wts := bc7Weights4()
	var idx [16]int
	for i, p := range block {
		best, bd := 0, 1<<30
		for j, wi := range wts {
			d := 0
			for c := range 4 {
				v := ((64-wi)*full(0, c) + wi*full(1, c) + 32) >> 6
				d += (v - int(p[c])) * (v - int(p[c]))
			}
			if d < bd {
				best, bd = j, d
			}
		}
		idx[i] = best
	}
	p0, p1 := 0, 1
	if idx[0] >= 8 { // the anchor's top bit must be 0: swap the endpoints
		e[0], e[1] = e[1], e[0]
		p0, p1 = 1, 0
		for i := range idx {
			idx[i] = 15 - idx[i]
		}
	}
	w := bitWriter{b: dst}
	w.write(1<<6, 7) // mode 6
	for c := range 4 {
		w.write(e[0][c], 7)
		w.write(e[1][c], 7)
	}
	w.write(p0, 1)
	w.write(p1, 1)
	for i, v := range idx {
		if i == 0 {
			w.write(v, 3)
		} else {
			w.write(v, 4)
		}
	}
}
