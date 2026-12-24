package video

import (
	"errors"
	"image"
	"io"
	"math"
	"runtime"
	"sync"
	"time"
)

// Options configure a Player.
type Options struct {
	// Loop starts over at the end. Otherwise the last frame stays.
	Loop bool
	// Paused starts it on its first frame, to wait for Play.
	Paused bool
	// Speed multiplies time; 0 is 1.
	Speed float64
	// Ahead is how many frames to decode before they are due; 0 is 3. Each
	// holds four bytes a pixel, and up to four more are in use.
	Ahead int
}

// Picture is a decoded frame.
type Picture struct {
	Index int // of the film's frames
	Image *image.NRGBA
	light []float32 // a small square copy, for a light to send out
}

// Player decodes a film on its own goroutines. Its clock stands still
// between calls of Advance, so a game that pauses or slows down takes its
// films along. A decoder that is too slow drops frames and stays in time.
// Its methods are safe for concurrent use.
type Player struct {
	film   Decoder
	length time.Duration
	ahead  int

	mu      sync.Mutex
	changed sync.Cond
	at      time.Duration
	speed   float64
	playing bool
	loop    bool
	ended   bool
	jump    int // counts seeks
	slots   []slot
	light   int // side of Picture.light, or 0
	held    int // the slot that Picture gave out, or -1
	err     error
	closed  bool
	workers sync.WaitGroup
}

type slot struct {
	Picture
	jump   int
	busy   bool
	failed bool
}

// NewPlayer starts to decode a film, which the player then owns.
func NewPlayer(film Decoder, o Options) (*Player, error) {
	w, h := film.Size()
	if err := checkSize(w, h); err != nil {
		return nil, err
	}
	n := film.Frames()
	if n < 1 || film.Start(n) <= 0 {
		return nil, errors.New("video: the film is empty")
	}
	if o.Ahead <= 0 {
		o.Ahead = 3
	}
	p := &Player{film: film, length: film.Start(n), ahead: min(o.Ahead, 64), loop: o.Loop, playing: !o.Paused, speed: 1, held: -1}
	p.changed.L = &p.mu
	if o.Speed != 0 {
		p.SetSpeed(o.Speed)
	}
	workers := 1
	if _, ok := film.(Parallel); ok {
		workers = min(p.ahead, 3, max(runtime.GOMAXPROCS(0)/2, 1))
	}
	// The frames in the window, one on the screen that has left it, and
	// those that leave it while they are decoded.
	p.slots = make([]slot, p.ahead+1+workers)
	for i := range p.slots {
		p.slots[i].Index = -1
	}
	for range workers {
		p.workers.Go(p.run)
	}
	return p, nil
}

// Size is the width and height of the film in pixels.
func (p *Player) Size() (w, h int) { return p.film.Size() }

// Length is how long the film lasts at normal speed.
func (p *Player) Length() time.Duration { return p.length }

// Time is the place in the film.
func (p *Player) Time() time.Duration { p.mu.Lock(); defer p.mu.Unlock(); return p.at }

// Playing reports whether Advance moves the film.
func (p *Player) Playing() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.playing }

// Ended reports whether it stopped at its end.
func (p *Player) Ended() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.ended }

// Err is the last frame that could not be decoded. The film goes on
// without it.
func (p *Player) Err() error { p.mu.Lock(); defer p.mu.Unlock(); return p.err }

// Play goes on from where it is, or from the start once it has ended.
func (p *Player) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended {
		p.seek(0)
	}
	p.playing = true
}

// Pause keeps the current frame.
func (p *Player) Pause() { p.mu.Lock(); defer p.mu.Unlock(); p.playing = false }

// SetLoop changes [Options.Loop].
func (p *Player) SetLoop(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loop != on {
		p.loop = on
		p.changed.Broadcast() // the frames after the last are others
	}
}

// SetSpeed changes [Options.Speed]. A film does not play backwards: a
// negative speed is 0.
func (p *Player) SetSpeed(x float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if x >= 0 && !math.IsInf(x, 0) {
		p.speed = x
	} else {
		p.speed = 0
	}
}

// Seek jumps to a time. A game may also call it every frame, in place of
// Advance, to follow another clock such as the film's sound. Until the
// frame there is decoded, the one before the jump stays.
func (p *Player) Seek(t time.Duration) { p.mu.Lock(); defer p.mu.Unlock(); p.seek(t) }

func (p *Player) seek(t time.Duration) {
	from := frameAt(p.film, p.at)
	p.at, p.ended = min(max(t, 0), p.length-1), false
	if to := frameAt(p.film, p.at); to < from || to > from+p.ahead {
		p.jump++
	}
	p.changed.Broadcast()
}

// Advance moves the film by a step of the game's clock.
func (p *Player) Advance(dt time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.playing || dt <= 0 {
		return
	}
	// In floating point: a long step at a high speed must not overflow.
	at := float64(p.at) + float64(dt)*p.speed
	if at < float64(p.length) {
		p.at = min(time.Duration(at), p.length-1)
	} else if p.loop {
		p.at = min(time.Duration(math.Mod(at, float64(p.length))), p.length-1)
	} else {
		p.at, p.playing, p.ended = p.length-1, false, true
	}
	p.changed.Broadcast()
}

// Picture is the frame to show now. It is nil until the first is decoded,
// and stays as it is until the next call.
func (p *Player) Picture() *Picture {
	p.mu.Lock()
	defer p.mu.Unlock()
	now, n := frameAt(p.film, p.at), p.film.Frames()
	best, late := p.held, n
	if p.held >= 0 && p.slots[p.held].jump == p.jump {
		late = p.late(p.slots[p.held].Index, now, n)
	}
	for i := range p.slots {
		s := &p.slots[i]
		if s.busy || s.failed || s.Index < 0 {
			continue
		}
		if l := p.late(s.Index, now, n); l < late && (l == 0 || s.jump == p.jump) {
			best, late = i, l
		}
	}
	if best != p.held {
		p.held = best
		p.changed.Broadcast() // a slot is free
	}
	if best < 0 {
		return nil
	}
	p.slots[best].jump = p.jump
	return &p.slots[best].Picture
}

// late is by how many frames i is behind now, or n if it is yet to come.
func (p *Player) late(i, now, n int) int {
	if i <= now {
		return now - i
	}
	if p.loop {
		return now - i + n
	}
	return n
}

// Wait returns once the frame of the current time is decoded, or has
// failed. A game that must not miss the first frame calls it before it
// shows the film.
func (p *Player) Wait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for !p.closed {
		now := frameAt(p.film, p.at)
		for i := range p.slots {
			if s := &p.slots[i]; s.Index == now && !s.busy {
				return
			}
		}
		p.changed.Wait()
	}
}

// Close stops decoding and closes the film. Pictures it gave out stay
// valid.
func (p *Player) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.changed.Broadcast()
	p.mu.Unlock()
	p.workers.Wait()
	if c, ok := p.film.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func (p *Player) run() {
	w, h := p.film.Size()
	p.mu.Lock()
	defer p.mu.Unlock()
	for !p.closed {
		s, frame := p.next()
		if s == nil {
			p.changed.Wait()
			continue
		}
		s.Index, s.jump, s.busy, s.failed = frame, p.jump, true, false
		light := p.light
		p.mu.Unlock()
		if s.Image == nil {
			s.Image = image.NewNRGBA(image.Rect(0, 0, w, h))
		}
		err := p.film.Decode(frame, s.Image)
		if err == nil && light > 0 {
			s.light = shrink(s.light, s.Image, light)
		}
		p.mu.Lock()
		s.busy = false
		if err != nil {
			s.failed, p.err = true, err
		}
		p.changed.Broadcast()
	}
}

// next picks the frame to decode and where to put it.
func (p *Player) next() (*slot, int) {
	n := p.film.Frames()
	now := frameAt(p.film, p.at)
	last := now + min(p.ahead, n-1)
	if !p.loop {
		last = min(last, n-1)
	}
	wanted := func(i int) bool { return i >= now && i <= last || i+n <= last }
	missing := -1
	for i := now; i <= last && missing < 0; i++ {
		have := false
		for j := range p.slots {
			have = have || p.slots[j].Index == i%n
		}
		if !have {
			missing = i % n
		}
	}
	if missing < 0 {
		return nil, 0
	}
	for j := range p.slots {
		if s := &p.slots[j]; j != p.held && !s.busy && (s.Index < 0 || !wanted(s.Index)) {
			return s, missing
		}
	}
	return nil, 0
}

// linear are the linear values of sRGB bytes.
var linear = sync.OnceValue(func() (t [256]float32) {
	for i := range t {
		if x := float64(i) / 255; x <= .04045 {
			t[i] = float32(x / 12.92)
		} else {
			t[i] = float32(math.Pow((x+.055)/1.055, 2.4))
		}
	}
	return t
})

// shrink averages a frame into size by size texels of linear light, from
// at most 8 by 8 pixels each: a light blurs the picture anyway.
func shrink(dst []float32, im *image.NRGBA, size int) []float32 {
	if len(dst) != size*size*3 {
		dst = make([]float32, size*size*3)
	}
	table := linear()
	w, h := im.Rect.Dx(), im.Rect.Dy()
	for y := range size {
		y0, y1 := y*h/size, max(y*h/size+1, (y+1)*h/size)
		dy := max((y1-y0)/8, 1)
		for x := range size {
			x0, x1 := x*w/size, max(x*w/size+1, (x+1)*w/size)
			dx := max((x1-x0)/8, 1)
			var sum [3]float32
			n := float32(0)
			for j := y0; j < y1; j += dy {
				for i := x0; i < x1; i += dx {
					px := im.Pix[j*im.Stride+4*i:][:4]
					a := float32(px[3]) / 255
					sum[0] += table[px[0]] * a
					sum[1] += table[px[1]] * a
					sum[2] += table[px[2]] * a
					n++
				}
			}
			for c, v := range sum {
				dst[(y*size+x)*3+c] = v / n
			}
		}
	}
	return dst
}
