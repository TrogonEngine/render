package surfaces

import (
	"bytes"
	"image"
	"image/png"
	"testing"
	"testing/fstest"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestMapImport(t *testing.T) {
	makePNG := func(p []byte) *fstest.MapFile {
		var b bytes.Buffer
		if err := png.Encode(&b, &image.NRGBA{Pix: p, Stride: 8, Rect: image.Rect(0, 0, 2, 2)}); err != nil {
			t.Fatal(err)
		}
		return &fstest.MapFile{Data: b.Bytes()}
	}
	src := fstest.MapFS{"b": makePNG(bytes.Repeat([]byte{40, 22, 11, 255}, 4)), "n": makePNG(bytes.Repeat([]byte{255, 145, 150, 255, 0, 145, 150, 255}, 2)), "h": makePNG(bytes.Repeat([]byte{185, 10, 9, 255}, 4))}
	maps := Maps{Color: "b", Normal: "n", Height: "h", Roughness: "b", DirectX: true}
	set, err := Import(src, "test", maps)
	if err != nil {
		t.Fatal(err)
	}
	if set.Color.Format != gfx.FormatRGBA8UnormSRGB || set.Packed.Format != gfx.FormatRGBA8Unorm || set.Normal.Mips[0][1] != 110 || !bytes.Equal(set.Packed.Mips[0][:4], []byte{185, 40, 0, 255}) || set.Packed.Mips[1][1] <= 40 {
		t.Fatal("incorrect texture packing or variance filter")
	}
	for _, bad := range []string{"missing", "../b"} {
		maps.Color = bad
		if _, err := Import(src, "test", maps); err == nil {
			t.Fatal("accepted invalid source")
		}
	}
}
