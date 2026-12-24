package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// TrailSource is a foot, a wheel or a body on soft ground. The lengths are
// those of [gfx.TrailStamp].
type TrailSource struct {
	ID    uint64 // the same from frame to frame
	Shape gfx.TrailShape
	// At is the point under it on the ground as it is without tracks. For a
	// foot that is the middle of the sole, also while it is in the air.
	At               mgl32.Vec3
	Heading          float32
	Half             mgl32.Vec2
	Depth, Rim, Wall float32
	Tread            float32
	// Up says that it does not touch the ground. A foot needs it only for a
	// jump: it prints where it comes to rest.
	Up bool
}

// TrailRecorder turns the motion of sources into the stamps of a packet.
// Each source leaves an unbroken track, whatever the frame rate is.
type TrailRecorder struct {
	last    map[uint64]trailStep
	stamps  []gfx.TrailStamp
	serial  uint64
	seconds float64
}

type trailStep struct {
	at, print mgl32.Vec3 // where it was, and where its last stamp is
	seconds   float64
	printed   bool
}

const (
	// trailMemory is how many stamps each packet repeats, for a renderer
	// that skipped some.
	trailMemory = 512
	trailRest   = .35 // metres per second of a foot that carries weight
	trailJump   = 4   // metres that are no motion
)

// Move tells where a source is at a time of the simulation.
func (t *TrailRecorder) Move(s *TrailSource, seconds float64) {
	if t.last == nil {
		t.last = make(map[uint64]trailStep)
	}
	if seconds < t.seconds {
		clear(t.last) // the scene began again
	}
	t.seconds = seconds
	was, known := t.last[s.ID]
	if known && s.At.Sub(was.at).Len() > trailJump {
		was, known = trailStep{}, false
	}
	now := trailStep{at: s.At, print: was.print, printed: was.printed, seconds: seconds}
	defer func() { t.last[s.ID] = now }()
	if s.Up {
		now.printed = false
		return
	}
	from := s.At
	flat := func(v mgl32.Vec3) float32 { return float32(math.Hypot(float64(v[0]), float64(v[2]))) }
	if s.Shape == gfx.TrailFoot {
		dt := float32(seconds - was.seconds)
		if !known || dt <= 0 {
			if known {
				now.seconds = was.seconds
			}
			return
		}
		if flat(s.At.Sub(was.at)) > trailRest*dt || was.printed && flat(s.At.Sub(was.print)) < .5*s.Half[1] {
			return
		}
	} else if known && was.printed {
		if from = was.print; flat(s.At.Sub(from)) < .01 {
			return
		}
	}
	t.serial++
	now.print, now.printed = s.At, true
	if len(t.stamps) >= 2*trailMemory {
		t.stamps = append(t.stamps[:0], t.stamps[len(t.stamps)-trailMemory:]...)
	}
	t.stamps = append(t.stamps, gfx.TrailStamp{Serial: t.serial, Shape: s.Shape, From: from, To: s.At, Heading: s.Heading, Half: s.Half,
		Depth: s.Depth, Rim: s.Rim, Wall: s.Wall, Tread: s.Tread})
}

// Fill gives the packet the latest stamps.
func (t *TrailRecorder) Fill(p *gfx.FramePacket) {
	p.TrailStamps = append(p.TrailStamps, t.stamps[max(0, len(t.stamps)-trailMemory):]...)
}
