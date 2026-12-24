// Package neuraltexture compresses RGBA8 mip chains for storage. A small
// autoencoder is fitted to each texture offline. All levels share its
// quantized decoder. Decoding requires neither a GPU nor a model runtime.
package neuraltexture

import (
	"encoding/binary"
	"fmt"
	"image"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	side        = 4
	channels    = 4
	inputs      = side * side * channels
	hidden      = 8
	blockBytes  = channels*2 + hidden
	headerBytes = 20
	modelBytes  = inputs * hidden
	magic       = "TNTC"
)

type patch [inputs]float32
type code [hidden]float32
type weights [hidden]patch

// A block stores a centre and maximum absolute deviation per channel.
// This keeps flat channels (especially opaque alpha) exact and lets a
// single network learn shapes independently of colour and contrast.
func extract(pixels []byte, w, h, index int, dst []byte) patch {
	cols := (w + side - 1) / side
	x, y := index%cols*side, index/cols*side
	var mean [channels]int
	var b patch
	for i := range side * side {
		at := (min(h-1, y+i/side)*w + min(w-1, x+i%side)) * channels
		for c, v := range pixels[at : at+channels] {
			b[i*channels+c] = float32(v)
			mean[c] += int(v)
		}
	}
	for c, m := range mean {
		dst[c] = byte((m + 8) / 16)
		dst[c+channels] = 0
	}
	for j := range b {
		c := j % channels
		b[j] -= float32(dst[c])
		dst[c+channels] = max(dst[c+channels], byte(math.Abs(float64(b[j]))))
	}
	for j := range b {
		b[j] /= float32(max(1, dst[channels+j%channels]))
	}
	return b
}

func (w *weights) encode(x *patch) (z code) {
	for k := range hidden {
		var a float32
		for j, v := range x {
			a += w[k][j] * v
		}
		z[k] = float32(math.Tanh(float64(a)))
	}
	return
}

func (w *weights) decode(z code) (y patch) {
	for k, a := range z {
		for j, v := range w[k] {
			y[j] += a * v
		}
	}
	return
}

// Initialize with the horizontal and vertical slopes of each channel,
// then minimize reconstruction error by backpropagation through tanh.
// Training work is bounded independently of texture dimensions.
func train(t *gfx.TextureData) (encoder, decoder weights) {
	for j := range inputs {
		pixel, c := j/channels, j%channels
		for axis, i := range [2]int{pixel % side, pixel / side} {
			d := float32(2*i-3) / 9
			encoder[2*c+axis][j] = d * .2
			decoder[2*c+axis][j] = d * 5
		}
	}
	n := blocks(t.Width, t.Height)
	samples := make([]patch, min(n, 384))
	var buf [blockBytes]byte
	for i := range samples {
		index := int((uint64(i)*2 + 1) * uint64(n) / (2 * uint64(len(samples))))
		samples[i] = extract(t.Mips[0], int(t.Width), int(t.Height), index, buf[:])
	}
	for epoch := range 24 {
		rate := .012 / float32(1+epoch/4)
		for i := range samples {
			x := &samples[i]
			z := encoder.encode(x)
			residual := decoder.decode(z)
			for j := range residual {
				residual[j] -= x[j]
			}
			for k, a := range z {
				var delta float32
				for j, e := range residual {
					delta += decoder[k][j] * e
					decoder[k][j] = min(4, max(-4, decoder[k][j]-rate*a*e))
				}
				step := rate * .025 * (1 - a*a) * delta
				for j, v := range x {
					encoder[k][j] -= step * v
				}
			}
		}
	}
	return
}

func blocks(w, h uint32) int { return int((w+3)/4) * int((h+3)/4) }
func size(w, h, levels uint32) (int, error) {
	if w == 0 || h == 0 || w > 16384 || h > 16384 || uint64(w)*uint64(h) > 1<<26 || levels == 0 || levels > gfx.MipCount(w, h) {
		return 0, fmt.Errorf("neuraltexture: invalid dimensions or mip count")
	}
	total := headerBytes + modelBytes
	for i := range levels {
		mw, mh := gfx.MipSize(w, h, i)
		total += blocks(mw, mh) * blockBytes
	}
	return total, nil
}

func quantize(v float32) byte { return byte(int8(math.Round(float64(min(1, max(-1, v))) * 127))) }

// Compress encodes linear or sRGB RGBA8. Payloads contain one 512-byte
// decoder, a 20-byte header and 16 bytes per 4x4 block, including edges.
func Compress(t *gfx.TextureData) ([]byte, error) {
	if t == nil || (t.Format != gfx.FormatRGBA8Unorm && t.Format != gfx.FormatRGBA8UnormSRGB) {
		return nil, fmt.Errorf("neuraltexture: expected RGBA8 or RGBA8 sRGB")
	}
	length, err := size(t.Width, t.Height, uint32(len(t.Mips)))
	if err != nil {
		return nil, err
	}
	for i, p := range t.Mips {
		if uint64(len(p)) != gfx.LevelBytes(t.Format, t.Width, t.Height, uint32(i)) {
			return nil, fmt.Errorf("neuraltexture: invalid mip %d", i)
		}
	}
	out := make([]byte, length)
	copy(out, magic)
	binary.LittleEndian.PutUint32(out[4:], t.Width)
	binary.LittleEndian.PutUint32(out[8:], t.Height)
	binary.LittleEndian.PutUint32(out[12:], t.OmittedMips)
	out[16] = byte(len(t.Mips))
	if t.Format.IsSRGB() {
		out[17] = 1
	}
	encoder, decoder := train(t)
	pos := headerBytes
	for _, row := range decoder {
		for _, v := range row {
			out[pos] = quantize(v / 4)
			pos++
		}
	}
	for i, p := range t.Mips {
		w, h := gfx.MipSize(t.Width, t.Height, uint32(i))
		for b := range blocks(w, h) {
			block := out[pos : pos+blockBytes]
			x := extract(p, int(w), int(h), b, block)
			for k, a := range encoder.encode(&x) {
				block[8+k] = quantize(a)
			}
			pos += blockBytes
		}
	}
	return out, nil
}

// Decoder reads arbitrary texels from a compressed chain. The caller keeps
// the original payload immutable for its lifetime.
type Decoder struct {
	encoded []byte
	info    gfx.TextureData
	model   [hidden][inputs]int8
}

// Open validates the entire payload and loads only the shared network.
func Open(src []byte) (*Decoder, error) {
	if len(src) < headerBytes || string(src[:4]) != magic || src[17] > 1 || src[18] != 0 || src[19] != 0 {
		return nil, fmt.Errorf("neuraltexture: invalid header")
	}
	w, h := binary.LittleEndian.Uint32(src[4:]), binary.LittleEndian.Uint32(src[8:])
	length, err := size(w, h, uint32(src[16]))
	if err != nil || len(src) != length {
		return nil, fmt.Errorf("neuraltexture: invalid dimensions or payload length")
	}
	d := &Decoder{encoded: src}
	t := &d.info
	t.Width, t.Height, t.Format = w, h, gfx.FormatRGBA8Unorm
	t.OmittedMips = binary.LittleEndian.Uint32(src[12:])
	t.Mips = make([][]byte, src[16])
	if src[17] != 0 {
		t.Format = gfx.FormatRGBA8UnormSRGB
	}
	pos := headerBytes
	for k := range d.model {
		for j := range d.model[k] {
			d.model[k][j] = int8(src[pos])
			pos++
		}
	}
	for i := range d.info.Mips {
		mw, mh := gfx.MipSize(w, h, uint32(i))
		end := pos + blocks(mw, mh)*blockBytes
		d.info.Mips[i] = src[pos:end:end]
		pos = end
	}
	return d, nil
}

func (d *Decoder) Size() (width, height uint32) { return d.info.Width, d.info.Height }
func (d *Decoder) Levels() int                  { return len(d.info.Mips) }
func (d *Decoder) Format() gfx.TextureFormat    { return d.info.Format }

func (d *Decoder) OmittedMips() uint32 { return d.info.OmittedMips }

// PackedTail returns a header with decoder weights and a borrowed slice
// of encoded blocks, starting at mip first. Writing both slices in order
// produces a complete payload without copying or retraining the network.
func (d *Decoder) PackedTail(first int) (prefix, data []byte, err error) {
	if first < 0 || first >= d.Levels() || uint64(first)+uint64(d.info.OmittedMips) > math.MaxUint32 {
		return nil, nil, fmt.Errorf("neuraltexture: invalid starting mip")
	}
	const start = headerBytes + modelBytes
	prefix = d.encoded[:start:start]
	if first == 0 {
		return prefix, d.encoded[start:], nil
	}
	prefix = append([]byte(nil), prefix...)
	w, h := gfx.MipSize(d.info.Width, d.info.Height, uint32(first))
	binary.LittleEndian.PutUint32(prefix[4:], w)
	binary.LittleEndian.PutUint32(prefix[8:], h)
	binary.LittleEndian.PutUint32(prefix[12:], d.info.OmittedMips+uint32(first))
	prefix[16] = byte(d.Levels() - first)
	pos := start
	for _, mip := range d.info.Mips[:first] {
		pos += len(mip)
	}
	return prefix, d.encoded[pos:], nil
}

// Both codes and weights use signed bytes. Keep the multiply-accumulate
// integral through rounding so CPU pages and the GPU agree on cutouts.
func (d *Decoder) value(block []byte, j int) byte {
	c := j % channels
	center, scale := int(block[c]), int(block[channels+c])
	if scale == 0 {
		return byte(center)
	}
	sum := 0
	for k := range hidden {
		sum += int(d.model[k][j]) * int(int8(block[8+k]))
	}
	const divisor = 127 * 127
	return byte(min(255, max(0, (center*divisor+4*scale*sum+divisor/2)/divisor)))
}

// LastAlphaLevel returns the last mip that may contain non-opaque texels,
// or -1 when the whole chain is opaque. This checks block metadata only,
// so a streaming budget can skip large levels without decoding them.
func (d *Decoder) LastAlphaLevel() int {
	for i := d.Levels() - 1; i >= 0; i-- {
		for b := d.info.Mips[i]; len(b) > 0; b = b[blockBytes:] {
			if b[3] != 255 || b[7] != 0 {
				return i
			}
		}
	}
	return -1
}

// AlphaPlane returns a four-byte-aligned ray coverage mask without
// reconstructing the RGB planes. Opaque textures return nil.
func (d *Decoder) AlphaPlane(level int) ([]byte, error) {
	if level < 0 || level >= d.Levels() {
		return nil, fmt.Errorf("neuraltexture: invalid mip")
	}
	mw, mh := gfx.MipSize(d.info.Width, d.info.Height, uint32(level))
	w, h := int(mw), int(mh)
	var plane []byte
	src := d.info.Mips[level]
	for y := 0; y < h; y += side {
		for x := 0; x < w; x += side {
			b := src[:blockBytes]
			src = src[blockBytes:]
			if b[3] == 255 && b[7] == 0 {
				continue
			}
			for dy := range min(side, h-y) {
				for dx := range min(side, w-x) {
					a := d.value(b, (dy*side+dx)*channels+3)
					if a == 255 {
						continue
					}
					if plane == nil {
						plane = make([]byte, (w*h+3)&^3)
						for i := range w * h {
							plane[i] = 255
						}
					}
					plane[(y+dy)*w+x+dx] = a
				}
			}
		}
	}
	return plane, nil
}

// SampleGrid decodes just the blocks selected by the destination-to-source
// coordinates. Adjacent scanlines in the same block row share inference.
func (d *Decoder) SampleGrid(level int, dst *image.NRGBA, xAt, yAt func(int) int) error {
	if level < 0 || level >= d.Levels() || dst == nil || xAt == nil || yAt == nil {
		return fmt.Errorf("neuraltexture: invalid mip or destination")
	}
	w, h := gfx.MipSize(d.info.Width, d.info.Height, uint32(level))
	cols := (int(w) + side - 1) / side
	src := d.info.Mips[level]
	for j := dst.Rect.Min.Y; j < dst.Rect.Max.Y; {
		var rows [side]int
		count := 0
		for count < side && j+count < dst.Rect.Max.Y {
			y := yAt(j + count)
			if uint(y) >= uint(h) {
				return fmt.Errorf("neuraltexture: sample outside mip")
			}
			if count > 0 && y/side != rows[0]/side {
				break
			}
			rows[count] = y
			count++
		}
		last := -1
		var result [inputs]byte
		for i := dst.Rect.Min.X; i < dst.Rect.Max.X; i++ {
			x := xAt(i)
			if uint(x) >= uint(w) {
				return fmt.Errorf("neuraltexture: sample outside mip")
			}
			off := (rows[0]/side*cols + x/side) * blockBytes
			block := src[off : off+blockBytes]
			if off != last {
				for j := range result {
					result[j] = d.value(block, j)
				}
				last = off
			}
			for dy, y := range rows[:count] {
				at := dst.PixOffset(i, j+dy)
				base := (y%side*side + x%side) * channels
				copy(dst.Pix[at:at+channels], result[base:base+channels])
			}
		}
		j += count
	}
	return nil
}

// DecodeLevel reconstructs a single mip, for example a low-resolution
// lighting proxy independent of the full texture upload.
func (d *Decoder) DecodeLevel(i int) ([]byte, error) {
	if i < 0 || i >= d.Levels() {
		return nil, fmt.Errorf("neuraltexture: invalid mip")
	}
	w, h := gfx.MipSize(d.info.Width, d.info.Height, uint32(i))
	dst := image.NewNRGBA(image.Rect(0, 0, int(w), int(h)))
	identity := func(x int) int { return x }
	if err := d.SampleGrid(i, dst, identity, identity); err != nil {
		return nil, err
	}
	return dst.Pix, nil
}

// Decode expands the quantized latent grid into a standard renderer
// texture, preserving colour space and the original mip chain.
func Decode(src []byte) (*gfx.TextureData, error) {
	d, err := Open(src)
	if err != nil {
		return nil, err
	}
	t := d.info
	t.Mips = make([][]byte, d.Levels())
	for i := range t.Mips {
		t.Mips[i], err = d.DecodeLevel(i)
		if err != nil {
			return nil, err
		}
	}
	return &t, nil
}
