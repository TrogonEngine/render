package video

import (
	"cmp"
	"fmt"
	"image"
	_ "image/png" // a format of numbered images
	"io/fs"
	"slices"
	"strings"
	"time"
)

type images struct {
	files fs.FS
	names []string
	w, h  int
	fps   float64
}

// OpenImages plays the images that match a pattern of fs.Glob, such as
// "intro/*.jpg", in the order of the numbers in their names: 2 before 10.
// It reads PNG, JPEG and GIF, and any other format registered with the
// image package. All must have the size of the first.
func OpenImages(files fs.FS, pattern string, fps float64) (Decoder, error) {
	if !(fps >= .001 && fps <= 1000) {
		return nil, fmt.Errorf("video: %v frames a second", fps)
	}
	names, err := fs.Glob(files, pattern)
	if err != nil {
		return nil, fmt.Errorf("video: %w", err)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("video: no images match %q", pattern)
	}
	slices.SortFunc(names, byNumber)
	f, err := files.Open(names[0])
	if err != nil {
		return nil, fmt.Errorf("video: %w", err)
	}
	defer f.Close()
	c, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("video: %s: %w", names[0], err)
	}
	if err := checkSize(c.Width, c.Height); err != nil {
		return nil, err
	}
	return &images{files, names, c.Width, c.Height, fps}, nil
}

// byNumber orders names by the text and the numbers in them.
func byNumber(a, b string) int {
	digits := func(s string) int {
		n := 0
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		return n
	}
	x, y := a, b
	for x != "" && y != "" {
		i, j := digits(x), digits(y)
		if i == 0 || j == 0 {
			if x[0] != y[0] {
				return cmp.Compare(x[0], y[0])
			}
			x, y = x[1:], y[1:]
			continue
		}
		p, q := strings.TrimLeft(x[:i], "0"), strings.TrimLeft(y[:j], "0")
		if c := cmp.Or(cmp.Compare(len(p), len(q)), cmp.Compare(p, q)); c != 0 {
			return c
		}
		x, y = x[i:], y[j:]
	}
	return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(a, b))
}

func (s *images) Parallel()                 {}
func (s *images) Size() (int, int)          { return s.w, s.h }
func (s *images) Frames() int               { return len(s.names) }
func (s *images) Start(i int) time.Duration { return evenStart(i, s.fps) }

func (s *images) Decode(i int, dst *image.NRGBA) error {
	f, err := s.files.Open(s.names[i])
	if err != nil {
		return fmt.Errorf("video: %w", err)
	}
	defer f.Close()
	im, _, err := image.Decode(f)
	if err != nil {
		return fmt.Errorf("video: %s: %w", s.names[i], err)
	}
	if err := put(dst, im); err != nil {
		return fmt.Errorf("%w: %s", err, s.names[i])
	}
	return nil
}
