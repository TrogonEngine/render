package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"math/bits"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// LightImage is a picture that a light sends out ([gfx.Light.Image]): the
// slide of a projector, a stained-glass window, the screen of a television.
// More than one frame makes a flipbook.
type LightImage struct {
	// Size is the picture's side in texels: a power of two from 16 to 256.
	Size int
	// Frames hold Size*Size linear RGB texels each, row by row from the top
	// left. They may be brighter than 1.
	Frames [][]float32
	// FPS plays the frames in a loop, by the packets' Elapsed. Zero shows
	// the frame that [Renderer.ShowLightImage] picks, the first by default.
	FPS float32
	// Smooth fades each frame into the next.
	Smooth bool
}

const (
	maxLightImages     = 63
	maxLightImageBytes = 64 << 20
	lightImageRow      = 32 // bytes of a picture's row in the table
)

// NewLightImage makes a light image of a Go image of columns by rows
// frames, read like text; 1 by 1 is a still. size is the side of a frame in
// the light: the frame is resampled to that square, whatever its shape, and
// the light stretches it back over its own.
func NewLightImage(im image.Image, columns, rows, size int) (*LightImage, error) {
	if im == nil || im.Bounds().Empty() || columns < 1 || rows < 1 || columns > im.Bounds().Dx() || rows > im.Bounds().Dy() || columns*rows > 4096 {
		return nil, errors.New("render: light image has no frames")
	}
	if err := checkLightImageSize(size); err != nil {
		return nil, err
	}
	b := im.Bounds()
	w, h := b.Dx()/columns, b.Dy()/rows
	out := &LightImage{Size: size}
	for f := range columns * rows {
		at := b.Min.Add(image.Pt(f%columns*w, f/columns*h))
		px := make([]float32, size*size*3)
		for y := range size {
			y0 := y * h / size
			y1 := max(y0+1, (y+1)*h/size)
			for x := range size {
				x0 := x * w / size
				x1 := max(x0+1, (x+1)*w/size)
				var sum [3]float32
				for j := y0; j < y1; j++ {
					for i := x0; i < x1; i++ {
						r, g, b, _ := im.At(at.X+i, at.Y+j).RGBA()
						sum[0] += linear16(r)
						sum[1] += linear16(g)
						sum[2] += linear16(b)
					}
				}
				for c, v := range sum {
					px[(y*size+x)*3+c] = v / float32((x1-x0)*(y1-y0))
				}
			}
		}
		out.Frames = append(out.Frames, px)
	}
	return out, nil
}

func linear16(v uint32) float32 {
	x := float64(v) / 65535
	if x <= .04045 {
		return float32(x / 12.92)
	}
	return float32(math.Pow((x+.055)/1.055, 2.4))
}

func checkLightImageSize(size int) error {
	if size < 16 || size > 256 || bits.OnesCount(uint(size)) != 1 {
		return fmt.Errorf("render: a light image of %d texels: want a power of two from 16 to 256", size)
	}
	return nil
}

// lightImages are the pictures in the shared lighting buffer, past the
// ground's columns: a table with a row per picture, then every frame with
// its blurred levels. Lights see far and rough surfaces through a blur as
// wide as the light looks from there, so each level is a Gaussian that
// weighs only the picture: its edges do not darken.
type lightImages struct {
	offset uint32 // of the table, in vec4s
	sets   []lightImageSet
	table  []byte
	data   []byte // what the GPU holds after the table, for a new device
	lights []gfx.Light
	filter lightImageFilter
}

type lightImageSet struct {
	size, frames int
	first        uint32 // texel index of frame 0
	fps          float32
	smooth       bool
	time         float64 // in frames
	means        []mgl32.Vec3
}

// texels counts a picture and its levels down to one texel.
func lightImageTexels(size int) int { return (4*size*size - 1) / 3 }

// init validates the pictures and lays them out after tableBytes.
func (s *lightImages) init(images []*LightImage, at int) error {
	if len(images) > maxLightImages {
		return fmt.Errorf("render: at most %d light images", maxLightImages)
	}
	s.offset = uint32(at / 16)
	if len(images) == 0 {
		return nil
	}
	s.table = make([]byte, len(images)*lightImageRow)
	texels := 0
	for i, im := range images {
		if im == nil || len(im.Frames) == 0 {
			return fmt.Errorf("render: light image %d has no frames", i+1)
		}
		if err := checkLightImageSize(im.Size); err != nil {
			return err
		}
		if !(im.FPS >= 0 && im.FPS <= 1000) {
			return fmt.Errorf("render: light image %d plays at %v frames a second", i+1, im.FPS)
		}
		first := (at+len(s.table))/4 + texels
		s.sets = append(s.sets, lightImageSet{size: im.Size, frames: len(im.Frames), first: uint32(first), fps: im.FPS, smooth: im.Smooth,
			means: make([]mgl32.Vec3, len(im.Frames))})
		texels += lightImageTexels(im.Size) * len(im.Frames)
		if texels*4 > maxLightImageBytes {
			return fmt.Errorf("render: light images take more than %d MiB", maxLightImageBytes>>20)
		}
	}
	s.data = make([]byte, (texels*4+15)&^15)
	for i, im := range images {
		for f, px := range im.Frames {
			if _, err := s.encode(i, f, px); err != nil {
				return err
			}
		}
		s.row(i)
	}
	return nil
}

func (s *lightImages) bytes() int { return len(s.table) + len(s.data) }

func (s *lightImages) upload(r *Renderer) error {
	if len(s.sets) == 0 {
		return nil
	}
	if err := r.dev.WriteBuffer(r.shared.ltc, uint64(s.offset)*16, s.table); err != nil {
		return err
	}
	return r.dev.WriteBuffer(r.shared.ltc, uint64(s.offset)*16+uint64(len(s.table)), s.data)
}

// encode filters one frame into data and returns the bytes it changed.
func (s *lightImages) encode(i, frame int, rgb []float32) (at int, err error) {
	set := &s.sets[i]
	if frame < 0 || frame >= set.frames || len(rgb) != set.size*set.size*3 {
		return 0, fmt.Errorf("render: light image %d, frame %d: want %d linear values", i+1, frame, set.size*set.size*3)
	}
	for _, v := range rgb {
		if !(v >= 0 && v <= 65000) {
			return 0, fmt.Errorf("render: light image %d, frame %d: value %v", i+1, frame, v)
		}
	}
	at = (int(set.first)+frame*lightImageTexels(set.size))*4 - int(s.offset)*16 - len(s.table)
	set.means[frame] = s.filter.pyramid(s.data[at:], rgb, set.size)
	return at, nil
}

// row writes a picture's table row: where its frame and the next begin, how
// much of the next shows, its levels, and one over its mean. Lights hold
// their colour times the mean, so that whatever does not know the picture
// (reflections, probes, water) still has the right amount of light.
func (s *lightImages) row(i int) (changed bool) {
	set := &s.sets[i]
	now, next, part := set.now()
	mean := set.mean()
	var b [lightImageRow]byte
	step := uint32(lightImageTexels(set.size))
	binary.LittleEndian.PutUint32(b[0:], set.first+uint32(now)*step)
	binary.LittleEndian.PutUint32(b[4:], set.first+uint32(next)*step)
	putF32(b[8:], part)
	binary.LittleEndian.PutUint32(b[12:], uint32(bits.TrailingZeros(uint(set.size))))
	for c, v := range mean {
		if v > 1e-6 {
			putF32(b[16+c*4:], 1/v)
		}
	}
	if [lightImageRow]byte(s.table[i*lightImageRow:]) == b {
		return false
	}
	copy(s.table[i*lightImageRow:], b[:])
	return true
}

func (s *lightImageSet) now() (frame, next int, part float32) {
	whole, fraction := math.Modf(s.time)
	frame = int(whole) % s.frames
	if s.smooth && fraction > 0 && s.frames > 1 {
		return frame, (frame + 1) % s.frames, float32(fraction)
	}
	return frame, frame, 0
}

func (s *lightImageSet) mean() mgl32.Vec3 {
	now, next, part := s.now()
	return s.means[now].Mul(1 - part).Add(s.means[next].Mul(part))
}

// playing reports whether a light of the packet shows a running flipbook:
// its views then change on their own.
func (s *lightImages) playing(p *gfx.FramePacket) bool {
	if len(s.sets) == 0 {
		return false
	}
	for i := range p.Lights {
		if k := int(p.Lights[i].Image); k > 0 && k <= len(s.sets) && s.sets[k-1].fps > 0 && s.sets[k-1].frames > 1 {
			return true
		}
	}
	return false
}

// advance plays the flipbooks and returns the packet's lights with the mean
// of their pictures in their colour, or nil when none has a picture.
func (s *lightImages) advance(r *Renderer, p *gfx.FramePacket) ([]gfx.Light, error) {
	for i := range s.sets {
		if set := &s.sets[i]; set.fps > 0 && p.Elapsed > 0 {
			set.time = math.Mod(set.time+float64(p.Elapsed)*float64(set.fps), float64(set.frames))
		}
		if s.row(i) {
			if err := r.dev.WriteBuffer(r.shared.ltc, uint64(s.offset)*16+uint64(i*lightImageRow), s.table[i*lightImageRow:][:lightImageRow]); err != nil {
				return nil, err
			}
		}
	}
	used := false
	for i := range p.Lights {
		used = used || p.Lights[i].Image != 0
	}
	if !used {
		return nil, nil
	}
	s.lights = append(s.lights[:0], p.Lights...)
	for i := range s.lights {
		l := &s.lights[i]
		if int(l.Image) > len(s.sets) || l.Type == gfx.LightTube {
			l.Image = 0
		}
		if l.Image != 0 {
			m := s.sets[l.Image-1].mean()
			if l.Range == 0 {
				l.Range = effectiveRange(l) // the picture's brightest part, not its mean
			}
			l.Color = mgl32.Vec3{l.Color[0] * m[0], l.Color[1] * m[1], l.Color[2] * m[2]}
		}
	}
	return s.lights, nil
}

// UpdateLightImage replaces one frame of a light image between frames, for
// a screen that shows a video or the game itself. image counts from one, as
// [gfx.Light.Image] does; rgb is as in [LightImage.Frames]. It filters the
// picture on the CPU: about a millisecond at 128 texels.
func (r *Renderer) UpdateLightImage(image, frame int, rgb []float32) error {
	if r.closed {
		return gfx.ErrClosed
	}
	s := &r.shared.images
	if image < 1 || image > len(s.sets) {
		return fmt.Errorf("render: no light image %d", image)
	}
	at, err := s.encode(image-1, frame, rgb)
	if err != nil {
		return err
	}
	r.invalidate()
	n := lightImageTexels(s.sets[image-1].size) * 4
	return r.dev.WriteBuffer(r.shared.ltc, uint64(s.offset)*16+uint64(len(s.table)+at), s.data[at:at+n])
}

// LightImageSize is the side of a light image in texels, or 0 if there is
// none.
func (r *Renderer) LightImageSize(image int) int {
	if image < 1 || image > len(r.shared.images.sets) {
		return 0
	}
	return r.shared.images.sets[image-1].size
}

// ShowLightImage moves a light image to a frame; between two of them, a
// Smooth one fades. Playback goes on from there.
func (r *Renderer) ShowLightImage(image int, frame float32) error {
	s := &r.shared.images
	if image < 1 || image > len(s.sets) || !(frame >= 0 && frame < float32(s.sets[image-1].frames)) {
		return fmt.Errorf("render: no frame %v in light image %d", frame, image)
	}
	s.sets[image-1].time = float64(frame)
	r.invalidate()
	return nil
}

// carry takes over the pictures of a renderer whose device was lost.
func (s *lightImages) carry(r *Renderer, old *lightImages) error {
	if len(s.sets) != len(old.sets) || len(s.data) != len(old.data) || s.offset != old.offset {
		return nil
	}
	s.sets, s.table, s.data = old.sets, old.table, old.data
	return s.upload(r)
}

// lightImageFilter holds the working levels of one picture.
type lightImageFilter struct{ from, to, rows []float32 }

// levelBlur is the sigma of every level's Gaussian in its own texels.
const levelBlur = .6

// pyramid writes a picture and its levels as RGB9E5 texels and returns the
// picture's mean.
func (f *lightImageFilter) pyramid(dst []byte, rgb []float32, size int) mgl32.Vec3 {
	f.from = append(f.from[:0], rgb...)
	n := 0
	for {
		for i := 0; i < len(f.from); i += 3 {
			binary.LittleEndian.PutUint32(dst[n*4:], packRGB9E5(f.from[i], f.from[i+1], f.from[i+2]))
			n++
		}
		if size == 1 {
			break
		}
		// The blur a level adds to the one before, in that one's texels.
		sigma := levelBlur * math.Sqrt(3)
		if n == size*size && len(f.from) == len(rgb) {
			sigma = levelBlur * 2
		}
		f.halve(size, sigma)
		f.from, f.to = f.to, f.from
		size /= 2
	}
	var mean mgl32.Vec3
	for i := 0; i < len(rgb); i += 3 {
		mean = mean.Add(mgl32.Vec3{rgb[i], rgb[i+1], rgb[i+2]})
	}
	return mean.Mul(3 / float32(len(rgb)))
}

// halve blurs from, size texels across, into to at half its size.
func (f *lightImageFilter) halve(size int, sigma float64) {
	const reach = 4
	half := size / 2
	var tap [2 * reach]float32
	for i := range tap {
		d := (float64(i) - reach + .5) / sigma
		tap[i] = float32(math.Exp(-.5 * d * d))
	}
	f.rows = resized(f.rows, size*half*3)
	f.to = resized(f.to, half*half*3)
	blur := func(dst, src []float32, step int) {
		for x := range half {
			var sum [3]float32
			var weight float32
			for i, w := range tap {
				if at := 2*x + 1 - reach + i; at >= 0 && at < size {
					s := src[at*step:]
					sum[0] += w * s[0]
					sum[1] += w * s[1]
					sum[2] += w * s[2]
					weight += w
				}
			}
			d := dst[x*step:]
			if step != 3 {
				d = dst[x*half*3:]
			}
			d[0], d[1], d[2] = sum[0]/weight, sum[1]/weight, sum[2]/weight
		}
	}
	for y := range size {
		blur(f.rows[y*half*3:], f.from[y*size*3:], 3)
	}
	for x := range half {
		blur(f.to[x*3:], f.rows[x*3:], half*3)
	}
}

func resized(s []float32, n int) []float32 {
	if cap(s) < n {
		return make([]float32, n)
	}
	return s[:n]
}

// packRGB9E5 is the shared-exponent format of the graphics APIs: nine bits a
// channel and five of exponent, bias 15.
func packRGB9E5(r, g, b float32) uint32 {
	top := max(r, g, b)
	if top < 1e-7 {
		return 0
	}
	_, e := math.Frexp(float64(top))
	exp := max(e, -15)
	scale := math.Ldexp(1, 9-exp)
	if math.Floor(float64(top)*scale+.5) == 512 {
		exp++
		scale /= 2
	}
	q := func(v float32) uint32 { return uint32(float64(v)*scale + .5) }
	return q(r) | q(g)<<9 | q(b)<<18 | uint32(exp+15)<<27
}
