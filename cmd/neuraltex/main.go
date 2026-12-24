// Command neuraltex bakes a PNG or JPEG to a neural mip chain and reads
// individual mips back to PNG for inspection. Both operations run offline.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/neuraltexture"
)

func main() {
	in := flag.String("in", "", "input PNG, JPEG or .tntc")
	out := flag.String("out", "", "output .tntc for images, .png for an encoded texture")
	linear := flag.Bool("linear", false, "treat image RGB as linear data instead of sRGB")
	mip := flag.Int("mip", 0, "mip to extract from a .tntc file, starting at zero")
	flag.Parse()
	if err := convert(*in, *out, *linear, *mip); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func convert(in, out string, linear bool, mip int) error {
	if in == "" || out == "" {
		return errors.New("specify both -in and -out")
	}
	src, err := os.Open(in)
	if err != nil {
		return err
	}
	defer src.Close()
	if strings.EqualFold(filepath.Ext(in), ".tntc") {
		if !strings.EqualFold(filepath.Ext(out), ".png") || linear || mip < 0 {
			return errors.New("extract with -out file.png and a nonnegative -mip")
		}
		return extract(src, out, mip)
	}
	if !strings.EqualFold(filepath.Ext(out), ".tntc") || mip != 0 {
		return errors.New("encode with -out file.tntc and no -mip")
	}
	cfg, _, err := image.DecodeConfig(src)
	if err != nil {
		return err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 1<<26 {
		return errors.New("image exceeds neural texture dimensions")
	}
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	img, _, err := image.Decode(src)
	if err != nil {
		return err
	}
	tex := mipChain(img, linear)
	data, err := neuraltexture.Compress(tex)
	if err != nil {
		return err
	}
	if err = os.WriteFile(out, data, 0644); err != nil {
		return err
	}
	var raw int
	for _, level := range tex.Mips {
		raw += len(level)
	}
	fmt.Printf("%dx%d %s, %d mips, %d RGBA bytes, %d encoded bytes (%.2fx)\n",
		tex.Width, tex.Height, tex.Format, len(tex.Mips), raw, len(data), float64(raw)/float64(len(data)))
	return nil
}

func extract(src io.Reader, out string, mip int) error {
	// The largest valid 64-megatexel chain and its decoder fit in 128 MiB.
	data, err := io.ReadAll(io.LimitReader(src, 1<<27))
	if err != nil {
		return err
	}
	d, err := neuraltexture.Open(data)
	if err != nil {
		return err
	}
	pix, err := d.DecodeLevel(mip)
	if err != nil {
		return err
	}
	w, h := d.Size()
	w, h = gfx.MipSize(w, h, uint32(mip))
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	img := &image.NRGBA{Pix: pix, Stride: int(w) * 4, Rect: image.Rect(0, 0, int(w), int(h))}
	if err = errors.Join(png.Encode(f, img), f.Close()); err != nil {
		return err
	}
	fmt.Printf("mip %d, %dx%d %s, %s\n", mip, w, h, d.Format(), out)
	return nil
}

func mipChain(src image.Image, linear bool) *gfx.TextureData {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), src, b.Min, draw.Src)
	t := &gfx.TextureData{Width: uint32(w), Height: uint32(h), Format: gfx.FormatRGBA8UnormSRGB, Mips: [][]byte{img.Pix}}
	if linear {
		t.Format = gfx.FormatRGBA8Unorm
	}
	// Decode sRGB before averaging. Alpha and data maps are always linear.
	var lookup [256]float64
	for i := range lookup {
		v := float64(i) / 255
		if v <= .04045 {
			lookup[i] = v / 12.92
		} else {
			lookup[i] = math.Pow((v+.055)/1.055, 2.4)
		}
	}
	pixels := img.Pix
	for w > 1 || h > 1 {
		nw, nh := max(1, w/2), max(1, h/2)
		next := make([]byte, nw*nh*4)
		for y := range nh {
			y0, y1 := y*h/nh, (y+1)*h/nh
			for x := range nw {
				// Include the last column and row of odd-sized levels.
				x0, x1 := x*w/nw, (x+1)*w/nw
				var sum [4]float64
				for j := y0; j < y1; j++ {
					for i := x0; i < x1; i++ {
						at := (j*w + i) * 4
						for c, v := range pixels[at : at+4] {
							if linear || c == 3 {
								sum[c] += float64(v) / 255
							} else {
								sum[c] += lookup[v]
							}
						}
					}
				}
				for c, total := range sum {
					v := total / float64((x1-x0)*(y1-y0))
					if !linear && c != 3 {
						if v <= .0031308 {
							v *= 12.92
						} else {
							v = 1.055*math.Pow(v, 1/2.4) - .055
						}
					}
					next[4*(y*nw+x)+c] = byte(math.Round(255 * v))
				}
			}
		}
		t.Mips = append(t.Mips, next)
		pixels, w, h = next, nw, nh
	}
	return t
}
