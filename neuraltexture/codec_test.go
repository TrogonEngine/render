package neuraltexture

import (
	"bytes"
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestCodec(t *testing.T) {
	src := &gfx.TextureData{Width: 127, Height: 95, Format: gfx.FormatRGBA8UnormSRGB, OmittedMips: 1}
	for i := range gfx.MipCount(src.Width, src.Height) {
		w, h := gfx.MipSize(src.Width, src.Height, i)
		pixels := make([]byte, 0, w*h*4)
		for y := range h {
			for x := range w {
				v := math.Sin(float64(x)*.21) * math.Cos(float64(y)*.1)
				pixels = append(pixels, byte(127+110*v), byte(x*255/w), byte(y*255/h), 255)
			}
		}
		src.Mips = append(src.Mips, pixels)
	}
	data, err := Compress(src)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Compress(src)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("non-deterministic", err)
	}
	dst, err := Decode(data)
	if err != nil || dst.Format != src.Format || dst.OmittedMips != 1 || len(dst.Mips) != len(src.Mips) {
		t.Fatal(err)
	}
	var sum float64
	var count int
	for i, img := range dst.Mips {
		if len(img) != len(src.Mips[i]) {
			t.Fatal(i)
		}
		for j, x := range img {
			if j%4 == 3 && x != 255 {
				t.Fatal("alpha", i, j, x)
			}
			diff := float64(x) - float64(src.Mips[i][j])
			sum += diff * diff
			count++
		}
	}
	psnr := 10 * math.Log10(255*255*float64(count)/sum)
	t.Logf("%d -> %d bytes, %.1f dB", count, len(data), psnr)
	if len(data) > count/3 || psnr < 38 {
		t.Fatal("compression or quality regression")
	}
	for _, bad := range [][]byte{nil, data[:100], data[:len(data)-1], append(data, 0)} {
		if _, err := Decode(bad); err == nil {
			t.Fatal("invalid payload accepted")
		}
	}
	data[6] = 255
	if _, err := Decode(data); err == nil {
		t.Fatal("oversized image")
	}
	src.Mips[1] = nil
	if _, err := Compress(src); err == nil {
		t.Fatal("malformed mip")
	}
}

func TestPackedTail(t *testing.T) {
	tex := &gfx.TextureData{Width: 19, Height: 13, Format: gfx.FormatRGBA8UnormSRGB, OmittedMips: 3}
	for i := range gfx.MipCount(tex.Width, tex.Height) {
		w, h := gfx.MipSize(tex.Width, tex.Height, i)
		pix := make([]byte, 4*w*h)
		for j := range w * h {
			copy(pix[j*4:], []byte{byte(j), byte(j * 2), byte(3 * j), 255})
			if i == 1 {
				pix[4*j+3] = byte(j * 8)
			}
		}
		tex.Mips = append(tex.Mips, pix)
	}
	data, err := Compress(tex)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(data)
	d, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	for first := range d.Levels() {
		header, blocks, err := d.PackedTail(first)
		if err != nil {
			t.Fatal(err)
		}
		compact, err := Decode(append(header, blocks...))
		if err != nil || len(compact.Mips) != d.Levels()-first || compact.OmittedMips != uint32(first)+3 {
			t.Fatal(first, err)
		}
		want, err := d.DecodeLevel(first)
		if err != nil || !bytes.Equal(want, compact.Mips[0]) {
			t.Fatal("inconsistent tail", first, err)
		}
		mask, err := d.AlphaPlane(first)
		if err != nil || (mask != nil) != (first == 1) {
			t.Fatal("coverage", first, err)
		}
		if mask != nil {
			for i := range len(want) / 4 {
				if mask[i] != want[4*i+3] {
					t.Fatal("alpha mismatch", i)
				}
			}
		}
	}
	if !bytes.Equal(data, original) {
		t.Fatal("tail changed original payload")
	}
	for _, bad := range []int{-1, d.Levels()} {
		if _, _, err := d.PackedTail(bad); err == nil {
			t.Fatal("invalid tail")
		}
		if _, err := d.AlphaPlane(bad); err == nil {
			t.Fatal("invalid alpha")
		}
		if _, err := d.DecodeLevel(bad); err == nil {
			t.Fatal("invalid mip")
		}
	}
}
