package video

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

// avi is a motion JPEG film in an AVI file: Microsoft's "AVI RIFF File
// Reference", with the OpenDML 2.0 extension for files over a gigabyte.
type avi struct {
	r      io.ReaderAt
	w, h   int
	fps    float64
	frames []chunk
	spare  sync.Pool // of *[]byte
}

// chunk is where the data of a frame lies.
type chunk struct {
	at   int64
	size uint32
}

// maxFrameBytes is the most one compressed frame may take.
const maxFrameBytes = 64 << 20

// OpenAVI reads a motion JPEG AVI file, as cameras write it, or
//
//	ffmpeg -i film.mp4 -c:v mjpeg -q:v 4 -an film.avi
//
// It plays the first video stream and ignores sound. Every picture stands
// alone, so seeking is exact and quick.
func OpenAVI(r io.ReaderAt, size int64) (Decoder, error) {
	a := &avi{r: r}
	w := aviWalk{avi: a, r: r, stream: -1}
	for at := int64(0); at+12 <= size; {
		id, n, kind, err := w.header(at)
		if err != nil {
			return nil, err
		}
		if id != "RIFF" || at == 0 && kind != "AVI " {
			if at == 0 {
				return nil, errors.New("video: not an AVI file")
			}
			break // something else after the film
		}
		// A recording that was cut off has a wrong length, or none.
		end := min(at+8+int64(n), size)
		if n == 0 {
			end = size
		}
		if err := w.list(at+12, end, 0); err != nil {
			return nil, err
		}
		at = end + end&1
	}
	if w.stream < 0 || !w.format {
		return nil, errors.New("video: AVI file without pictures")
	}
	if len(a.frames) == 0 {
		return nil, errors.New("video: AVI file has no frames")
	}
	if a.frames[0].size == 0 {
		return nil, errors.New("video: AVI file starts with an empty frame")
	}
	return a, nil
}

// aviWalk reads the tree of chunks.
type aviWalk struct {
	*avi
	r       io.ReaderAt
	streams int
	stream  int // the one to play, or -1
	mine    bool
	format  bool
	prefix  string // of the data chunks of the stream
}

// header reads the head of the chunk at a place. kind is that of a list.
func (w *aviWalk) header(at int64) (id string, n uint32, kind string, err error) {
	var h [12]byte
	got, err := w.r.ReadAt(h[:], at)
	if got < 8 {
		return "", 0, "", fmt.Errorf("video: AVI chunk at %d: %w", at, io.ErrUnexpectedEOF)
	}
	return string(h[:4]), binary.LittleEndian.Uint32(h[4:]), string(h[8:got]), nil
}

func (w *aviWalk) list(at, end int64, depth int) error {
	if depth > 8 {
		return errors.New("video: AVI lists too deep")
	}
	for at+8 <= end {
		id, n, kind, err := w.header(at)
		if err != nil {
			return err
		}
		data, next := at+8, at+8+int64(n)+int64(n&1)
		switch {
		case id == "LIST" && (kind == "hdrl" || kind == "strl" || kind == "movi" || kind == "rec "):
			if err := w.list(data+4, min(next, end), depth+1); err != nil {
				return err
			}
		case id == "strh" && n >= 36:
			var h [36]byte
			if _, err := w.r.ReadAt(h[:], data); err != nil {
				return fmt.Errorf("video: AVI stream: %w", err)
			}
			w.mine = w.stream < 0 && string(h[:4]) == "vids"
			if w.mine {
				w.stream, w.prefix = w.streams, fmt.Sprintf("%02d", w.streams)
				scale, rate := binary.LittleEndian.Uint32(h[20:]), binary.LittleEndian.Uint32(h[24:])
				if w.fps = float64(rate) / float64(scale); !(w.fps >= .001 && w.fps <= 1000) {
					return fmt.Errorf("video: AVI film of %d/%d frames a second", rate, scale)
				}
			}
			w.streams++
		case id == "strf" && w.mine && n >= 20:
			w.mine = false
			var h [20]byte
			if _, err := w.r.ReadAt(h[:], data); err != nil {
				return fmt.Errorf("video: AVI format: %w", err)
			}
			w.w, w.h = int(int32(binary.LittleEndian.Uint32(h[4:]))), int(int32(binary.LittleEndian.Uint32(h[8:])))
			if w.h < 0 && w.h > math.MinInt32 {
				w.h = -w.h
			}
			if err := checkSize(w.w, w.h); err != nil {
				return err
			}
			if codec := strings.ToUpper(string(h[16:20])); codec != "MJPG" && codec != "JPEG" && codec != "AVRN" {
				return fmt.Errorf("video: AVI film in %q, want motion JPEG", codec)
			}
			w.format = true
		case w.format && (id == w.prefix+"dc" || id == w.prefix+"db"):
			if n > maxFrameBytes {
				return fmt.Errorf("video: AVI frame of %d bytes", n)
			}
			if next-int64(n&1) > end {
				return nil // the file ends within this frame
			}
			w.frames = append(w.frames, chunk{data, n})
		}
		at = next
	}
	return nil
}

func (a *avi) Parallel()                 {}
func (a *avi) Size() (int, int)          { return a.w, a.h }
func (a *avi) Frames() int               { return len(a.frames) }
func (a *avi) Start(i int) time.Duration { return evenStart(i, a.fps) }

func (a *avi) Decode(i int, dst *image.NRGBA) error {
	for i > 0 && a.frames[i].size == 0 {
		i-- // a dropped frame repeats the one before
	}
	c := a.frames[i]
	buf, _ := a.spare.Get().(*[]byte)
	if buf == nil {
		buf = new([]byte)
	}
	defer a.spare.Put(buf)
	if cap(*buf) < int(c.size) {
		*buf = make([]byte, c.size)
	}
	*buf = (*buf)[:c.size]
	if _, err := a.r.ReadAt(*buf, c.at); err != nil && err != io.EOF {
		return fmt.Errorf("video: AVI frame %d: %w", i, err)
	}
	im, err := jpeg.Decode(bytes.NewReader(withTables(*buf)))
	if err != nil {
		return fmt.Errorf("video: AVI frame %d: %w", i, err)
	}
	if err := put(dst, im); err != nil {
		return fmt.Errorf("%w (AVI frame %d; interlaced films are not supported)", err, i)
	}
	return nil
}

// segment finds a marker segment ahead of a JPEG's pixels, or -1 and where
// the pixels start.
func segment(data []byte, marker byte) (at, n int) {
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		if data[i+1] == 0xff {
			i++ // padding
			continue
		}
		size := 2 + int(binary.BigEndian.Uint16(data[i+2:]))
		if data[i+1] == marker {
			return i, min(size, len(data)-i)
		}
		if data[i+1] == 0xda {
			return -1, i
		}
		i += size
	}
	return -1, len(data)
}

// huffman is the segment with the example tables of the JPEG standard,
// annex K.3. The encoder of the standard library writes just these.
var huffman = sync.OnceValue(func() []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		panic(err)
	}
	at, n := segment(b.Bytes(), 0xc4)
	return b.Bytes()[at : at+n]
})

// withTables adds the Huffman tables that many cameras leave out of motion
// JPEG frames, because they are always the same.
func withTables(data []byte) []byte {
	at, pixels := segment(data, 0xc4)
	if at >= 0 || pixels >= len(data) {
		return data
	}
	out := make([]byte, 0, len(data)+len(huffman()))
	out = append(out, data[:pixels]...)
	out = append(out, huffman()...)
	return append(out, data[pixels:]...)
}
