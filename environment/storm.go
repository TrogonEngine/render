package environment

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Storm triggers strikes of lightning over a region. It has no state: the
// strikes at a time follow from the time and the seed, so a replay, a rewind
// and all players of a game get the same ones.
type Storm struct {
	Seed      uint32
	PerMinute float32
	// Center is the middle of the region at the height of the clouds, and
	// Radius its size. Ground is the height that bolts hit, or nil for 0.
	Center mgl32.Vec3
	Radius float32
	Ground func(x, z float32) float32
	// Clouds, if set, lets strikes start only where it rains.
	Clouds *gfx.CloudCover
	// InCloud is the share of strikes that stay in the clouds, 0 to 1.
	InCloud float32
	// Strike is the pattern for the others' colour, power, width and Soft.
	Strike gfx.Strike
}

const strikeLasts = 2 // seconds, more than any does

func stormHash(seed uint32, slot int64, i uint32) float32 {
	h := seed ^ uint32(slot)*0x9e3779b9 ^ uint32(slot>>32)*0x7feb352d ^ i*0x85ebca6b
	h ^= h >> 16
	h *= 0x7feb352d
	h ^= h >> 15
	h *= 0x846ca68b
	return float32((h^h>>16)>>8) / (1 << 24)
}

// Append adds the strikes to be seen at a time to dst, and those of the next
// second, for which the renderer gets ready.
func (s *Storm) Append(dst []gfx.Strike, seconds float64) []gfx.Strike {
	s.each(seconds-strikeLasts, seconds+1, func(at float64, k gfx.Strike) {
		k.Age = float32(seconds - at)
		if !k.Done() {
			dst = append(dst, k)
		}
	})
	return dst
}

// Between calls f with each strike triggered from one time up to another,
// not included. A game plays their thunder, after its Delay.
func (s *Storm) Between(from, to float64, f func(at float64, k gfx.Strike)) {
	s.each(from, to, f)
}

func (s *Storm) each(from, to float64, f func(at float64, k gfx.Strike)) {
	if !(s.PerMinute > 0) || !(to > from) || !(to-from < 1e6) {
		return
	}
	// One strike at a random time of each slot.
	slot := 60 / float64(min(s.PerMinute, 600))
	for i := int64(math.Floor(from / slot)); float64(i)*slot < to; i++ {
		at := (float64(i) + float64(stormHash(s.Seed, i, 0))) * slot
		if at < from || at >= to {
			continue
		}
		if k, ok := s.strike(i); ok {
			f(at, k)
		}
	}
}

func (s *Storm) strike(slot int64) (gfx.Strike, bool) {
	rand := func(i uint32) float32 { return stormHash(s.Seed, slot, i) }
	k := s.Strike
	k.Seed, k.Age = uint32(rand(1)*(1<<24)), 0
	var x, z float32
	for try := uint32(0); ; try++ {
		if try == 8 {
			return k, false // it hardly rains
		}
		away := s.Radius * float32(math.Sqrt(float64(rand(10+2*try))))
		sin, cos := math.Sincos(2 * math.Pi * float64(rand(11+2*try)))
		x, z = s.Center[0]+away*float32(cos), s.Center[2]+away*float32(sin)
		if s.Clouds == nil || s.Clouds.At(x, z).Rain > .15 {
			break
		}
	}
	high := s.Center[1]
	k.From = mgl32.Vec3{x, high * (1.1 + .35*rand(2)), z}
	reach := .5 * high
	tx, tz := x+reach*(2*rand(3)-1), z+reach*(2*rand(4)-1)
	if rand(5) < s.InCloud {
		k.NoBolt = true
		k.To = mgl32.Vec3{x + 2*(tx-x) + 1, high * (1.1 + .5*rand(6)), z + 2*(tz-z)}
		return k, true
	}
	var ground float32
	if s.Ground != nil {
		ground = s.Ground(tx, tz)
	}
	k.To = mgl32.Vec3{tx, ground, tz}
	return k, true
}
