package bc

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// gradient returns a w by h RGBA8 test image with smooth gradients and an
// alpha ramp.
func gradient(w, h uint32) []byte {
	b := make([]byte, w*h*4)
	for y := range h {
		for x := range w {
			o := (y*w + x) * 4
			// Every channel follows x, so a block is a line in colour
			// space; alpha and green fall while red rises.
			v := x * 255 / max(w-1, 1)
			b[o] = byte(v)
			b[o+1] = byte(255 - v)
			b[o+2] = byte(64 + v/2 + y%2)
			b[o+3] = byte(255 - v)
		}
	}
	return b
}

// Each format survives an encode and decode within its precision, on a
// size that is not a multiple of the block size.
func TestRoundTrip(t *testing.T) {
	const w, h = 13, 7
	src := gradient(w, h)
	for _, tc := range []struct {
		f        gfx.TextureFormat
		channels []int
		tol      int
	}{
		{gfx.FormatBC1RGBAUnorm, []int{0, 1, 2}, 24},
		{gfx.FormatBC1RGBAUnormSRGB, []int{0, 1, 2}, 24},
		{gfx.FormatBC3RGBAUnorm, []int{0, 1, 2, 3}, 24},
		{gfx.FormatBC4RUnorm, []int{0}, 12},
		{gfx.FormatBC5RGUnorm, []int{0, 1}, 12},
		{gfx.FormatBC7RGBAUnorm, []int{0, 1, 2, 3}, 12},
		{gfx.FormatBC7RGBAUnormSRGB, []int{0, 1, 2, 3}, 12},
	} {
		enc, err := Encode(tc.f, w, h, src)
		if err != nil {
			t.Fatal(tc.f, err)
		}
		if want := int(gfx.LevelBytes(tc.f, w, h, 0)); len(enc) != want {
			t.Fatalf("%s: %d bytes, want %d", tc.f, len(enc), want)
		}
		dec, err := Decode(tc.f, w, h, enc)
		if err != nil {
			t.Fatal(tc.f, err)
		}
		worst := 0
		for i := 0; i < len(src); i += 4 {
			for _, c := range tc.channels {
				worst = max(worst, abs(int(src[i+c])-int(dec[i+c])))
			}
		}
		if worst > tc.tol {
			t.Errorf("%s: worst channel error %d, want at most %d", tc.f, worst, tc.tol)
		}
		if tc.f == gfx.FormatBC4RUnorm && (dec[1] != 0 || dec[3] != 255) {
			t.Errorf("BC4 decodes to %v, want (r, 0, 0, 255)", dec[:4])
		}
	}
}

// Known blocks decode to known texels: BC1's three-colour mode with its
// transparent entry, BC4's six-value mode with its 0 and 255 entries.
func TestKnownBlocks(t *testing.T) {
	// c0 = c1 ordering picks the 3-colour mode: c0 (black) <= c1 (white).
	bc1 := []byte{0x00, 0x00, 0xFF, 0xFF, 0b11_10_01_00, 0, 0, 0}
	out, err := Decode(gfx.FormatBC1RGBAUnorm, 4, 4, bc1)
	if err != nil {
		t.Fatal(err)
	}
	want := [][4]byte{{0, 0, 0, 255}, {255, 255, 255, 255}, {127, 127, 127, 255}, {0, 0, 0, 0}}
	for i, w := range want {
		if got := [4]byte(out[i*4 : i*4+4]); got != w {
			t.Errorf("BC1 texel %d = %v, want %v", i, got, w)
		}
	}
	// a0 <= a1: six values, then 0 and 255 at indices 6 and 7.
	idx := uint64(6) | uint64(7)<<3 | uint64(1)<<6
	b4 := []byte{10, 20, byte(idx), byte(idx >> 8), byte(idx >> 16), 0, 0, 0}
	out, err = Decode(gfx.FormatBC4RUnorm, 4, 4, b4)
	if err != nil {
		t.Fatal(err)
	}
	if out[0] != 0 || out[4] != 255 || out[8] != 20 || out[12] != 10 {
		t.Errorf("BC4 six-value mode: %v %v %v %v", out[0], out[4], out[8], out[12])
	}
}

func TestErrors(t *testing.T) {
	if _, err := Decode(gfx.FormatBC1RGBAUnorm, 4, 4, make([]byte, 7)); err == nil {
		t.Error("short input accepted")
	}
	if _, err := Decode(gfx.FormatRGBA8Unorm, 4, 4, make([]byte, 64)); err == nil {
		t.Error("uncompressed format accepted")
	}
	mode1 := make([]byte, 16)
	mode1[0] = 0b10 // mode 1
	if _, err := Decode(gfx.FormatBC7RGBAUnorm, 4, 4, mode1); !errors.Is(err, ErrUnsupportedMode) {
		t.Errorf("BC7 mode 1: %v", err)
	}
	if _, err := Encode(gfx.FormatBC1RGBAUnorm, 4, 4, make([]byte, 3)); err == nil {
		t.Error("short RGBA accepted")
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
