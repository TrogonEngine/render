package video

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"io"
	"slices"
	"time"
)

// gifFilm is an animated GIF. image/gif would hold all its frames in
// memory, so this one only notes where each lies, and hands them to
// image/gif one by one as a file with a single frame.
type gifFilm struct {
	r      io.ReaderAt
	w, h   int
	head   []byte // up to and with the global colour table
	frames []gifFrame
	starts []time.Duration

	at     int // the frame that canvas shows, or -1
	canvas *image.NRGBA
	saved  *image.NRGBA // what a frame drawn over the last picture hides
}

type gifFrame struct {
	at, end  int64 // its graphic control and image blocks
	rect     image.Rectangle
	disposal byte
}

// OpenGIF reads an animated GIF. Its transparent parts stay transparent.
// Jumping back in a long one is slow: each frame changes the one before.
func OpenGIF(r io.ReaderAt, size int64) (Decoder, error) {
	g := &gifFilm{r: r, at: -1, starts: []time.Duration{0}}
	in := &counter{r: bufio.NewReader(io.NewSectionReader(r, 0, size))}
	head := in.bytes(13)
	if in.err != nil || string(head[:4]) != "GIF8" {
		return nil, errors.New("video: not a GIF file")
	}
	g.w, g.h = int(head[6])|int(head[7])<<8, int(head[8])|int(head[9])<<8
	if err := checkSize(g.w, g.h); err != nil {
		return nil, err
	}
	g.head = slices.Clone(head)
	g.head = append(g.head, in.bytes(colours(head[10]))...)
	control := int64(-1)
	var delay time.Duration
	var disposal byte
	for in.err == nil {
		at := in.n
		switch b := in.bytes(1); b[0] {
		case 0x21: // extension
			if in.bytes(1)[0] == 0xf9 {
				c := in.bytes(6)
				// Browsers show a frame with no time, or a very short one,
				// for a tenth of a second. Films rely on it.
				if delay = time.Duration(int(c[2])|int(c[3])<<8) * 10 * time.Millisecond; delay <= 10*time.Millisecond {
					delay = 100 * time.Millisecond
				}
				control, disposal = at, c[1]>>2&7
			} else {
				in.blocks()
			}
		case 0x2c: // image
			d := in.bytes(9)
			x, y := int(d[0])|int(d[1])<<8, int(d[2])|int(d[3])<<8
			w, h := int(d[4])|int(d[5])<<8, int(d[6])|int(d[7])<<8
			f := gifFrame{at: at, disposal: disposal, rect: image.Rect(x, y, x+w, y+h)}
			if control >= 0 {
				f.at = control
			}
			in.bytes(colours(d[8]))
			in.bytes(1) // LZW code size
			in.blocks()
			if in.err != nil {
				break
			}
			if !f.rect.In(image.Rect(0, 0, g.w, g.h)) {
				return nil, fmt.Errorf("video: GIF frame %d lies outside the picture", len(g.frames))
			}
			f.end = in.n
			if delay == 0 {
				delay = 100 * time.Millisecond
			}
			g.frames = append(g.frames, f)
			g.starts = append(g.starts, g.starts[len(g.starts)-1]+delay)
			control, delay, disposal = -1, 0, 0
		case 0x3b:
			in.err = io.EOF
		default:
			return nil, fmt.Errorf("video: GIF block %#x", b[0])
		}
	}
	if len(g.frames) == 0 {
		return nil, errors.New("video: GIF file has no frames")
	}
	return g, nil
}

// colours is the size of the colour table that a packed field announces.
func colours(packed byte) int {
	if packed&0x80 == 0 {
		return 0
	}
	return 3 << (packed&7 + 1)
}

// counter reads and knows where it is. After an error it reads zeros.
type counter struct {
	r   *bufio.Reader
	n   int64
	err error
	buf [768]byte
}

func (c *counter) bytes(n int) []byte {
	b := c.buf[:n]
	clear(b)
	if c.err == nil {
		var got int
		got, c.err = io.ReadFull(c.r, b)
		c.n += int64(got)
	}
	return b
}

// blocks skips data blocks up to the empty one that ends them.
func (c *counter) blocks() {
	for c.err == nil {
		n := c.bytes(1)[0]
		if n == 0 {
			return
		}
		c.bytes(int(n))
	}
}

func (g *gifFilm) Size() (int, int)          { return g.w, g.h }
func (g *gifFilm) Frames() int               { return len(g.frames) }
func (g *gifFilm) Start(i int) time.Duration { return g.starts[i] }

func (g *gifFilm) Decode(i int, dst *image.NRGBA) error {
	if g.canvas == nil {
		g.canvas = image.NewNRGBA(image.Rect(0, 0, g.w, g.h))
	}
	if i < g.at || g.at < 0 {
		clear(g.canvas.Pix)
		g.at = -1
	}
	for g.at < i {
		if g.at >= 0 {
			switch f := g.frames[g.at]; f.disposal {
			case 2:
				draw.Draw(g.canvas, f.rect, image.Transparent, image.Point{}, draw.Src)
			case 3:
				draw.Draw(g.canvas, f.rect, g.saved, f.rect.Min, draw.Src)
			}
		}
		f := g.frames[g.at+1]
		data := make([]byte, len(g.head)+int(f.end-f.at)+1)
		n := copy(data, g.head)
		if _, err := g.r.ReadAt(data[n:len(data)-1], f.at); err != nil {
			g.at = -1
			return fmt.Errorf("video: GIF frame %d: %w", i, err)
		}
		data[len(data)-1] = 0x3b
		im, err := gif.Decode(bytes.NewReader(data))
		if err != nil {
			g.at = -1
			return fmt.Errorf("video: GIF frame %d: %w", i, err)
		}
		if f.disposal == 3 {
			if g.saved == nil {
				g.saved = image.NewNRGBA(g.canvas.Rect)
			}
			draw.Draw(g.saved, f.rect, g.canvas, f.rect.Min, draw.Src)
		}
		draw.Draw(g.canvas, f.rect, im, f.rect.Min, draw.Over)
		g.at++
	}
	copy(dst.Pix, g.canvas.Pix)
	return nil
}
