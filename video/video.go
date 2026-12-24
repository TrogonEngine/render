// Package video plays films on surfaces of the world. A [Decoder] gives the
// pictures: a motion JPEG AVI ([OpenAVI]), an animated GIF ([OpenGIF]),
// numbered images ([OpenImages]), or a decoder of your own. A [Player] runs
// one on its own goroutine, ahead of a clock that the game moves, and a
// [Screen] copies the current picture to a texture for any material.
package video

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"math"
	"time"
)

// Decoder gives the frames of a film. A Player calls it from one goroutine
// at a time, mostly with rising frames, one apart. If it is also an
// io.Closer, the Player closes it.
type Decoder interface {
	// Size is the width and height of every frame in pixels.
	Size() (w, h int)
	// Frames is how many frames there are, at least one.
	Frames() int
	// Start is when frame i begins, from 0 on. Start(Frames()) is the
	// length of the film. It must be quick and safe for concurrent use.
	Start(i int) time.Duration
	// Decode draws frame i over the whole of dst, which has the film's size
	// and may hold anything.
	Decode(i int, dst *image.NRGBA) error
}

// Parallel marks a Decoder whose Decode may run on several goroutines at
// once, because its frames do not depend on each other.
type Parallel interface {
	Decoder
	Parallel()
}

// maxSide bounds what a damaged or hostile file can make us allocate.
const maxSide = 8192

// Open reads a film in a format this package knows, by its first bytes. The
// reader must stay open for as long as the film plays.
func Open(r io.ReaderAt, size int64) (Decoder, error) {
	var head [12]byte
	if _, err := r.ReadAt(head[:], 0); err != nil && err != io.EOF {
		return nil, err
	}
	switch {
	case bytes.HasPrefix(head[:], []byte("RIFF")) && string(head[8:]) == "AVI ":
		return OpenAVI(r, size)
	case bytes.HasPrefix(head[:], []byte("GIF8")):
		return OpenGIF(r, size)
	}
	return nil, errors.New("video: not an AVI or GIF file")
}

func checkSize(w, h int) error {
	if w < 1 || h < 1 || w > maxSide || h > maxSide {
		return fmt.Errorf("video: a film of %dx%d pixels", w, h)
	}
	return nil
}

// frameAt is the frame that shows at t, which lies within the film.
func frameAt(d Decoder, t time.Duration) int {
	lo, hi := 0, d.Frames()-1
	for lo < hi {
		if mid := (lo + hi + 1) / 2; d.Start(mid) <= t {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// evenStart is when frame i of a steady film begins.
func evenStart(i int, fps float64) time.Duration {
	return time.Duration(math.Round(float64(i) / fps * float64(time.Second)))
}

// put copies a decoded picture into dst, which has its size.
func put(dst *image.NRGBA, src image.Image) error {
	if src.Bounds().Size() != dst.Rect.Size() {
		return fmt.Errorf("video: a frame of %v in a film of %v", src.Bounds().Size(), dst.Rect.Size())
	}
	switch s := src.(type) {
	case *image.YCbCr, *image.Gray:
		// Opaque, so that premultiplied is the same. image/draw is much
		// quicker into that type.
		draw.Draw(&image.RGBA{Pix: dst.Pix, Stride: dst.Stride, Rect: dst.Rect}, dst.Rect, src, src.Bounds().Min, draw.Src)
	case *image.NRGBA:
		for y := range dst.Rect.Dy() {
			copy(dst.Pix[y*dst.Stride:][:4*dst.Rect.Dx()], s.Pix[y*s.Stride:])
		}
	default:
		draw.Draw(dst, dst.Rect, src, src.Bounds().Min, draw.Src)
	}
	return nil
}
