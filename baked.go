package render

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Baked motion ([gfx.BakedMotion]). It takes the way of the morph targets:
// the steps are in the mesh's buffer of deltas, an instance's play is a
// record among the active weights, and morph.wgsl turns both into a vertex.
// So every pass and every material that can morph can play, and a play that
// goes on changes nothing but the time.

const (
	// bakedState marks a state (morphed.state) as a play: more weights than
	// an instance can have.
	bakedState = 1<<morphCountBits - 1
	// bakedClipWords is the size of a clip ahead of the steps: the box, the
	// first word, the steps (bit 31: it loops), the rate and the vertices.
	bakedClipWords = 10
	// bakedEpoch is how often in seconds the records are written anew, so
	// that the time in them stays short and exact.
	bakedEpoch    = 256
	maxBakedClips = 1 << 15
)

// bakedMesh is what the CPU keeps of a mesh's motion.
type bakedMesh struct {
	clips []gfx.BakedClip
}

// bakedPlays is the frame's plays. It is part of morphs.
type bakedPlays struct {
	clock  uint32 // one-based place of the time among the weights
	time   float32
	epoch  float64
	moved  bool // since the frame drawn last
	last   float64
	drawn  bool
	states []playState // by FramePacket.Plays
}

// playState is the shape a play gives a mesh. Many instances may share one.
type playState struct {
	mesh  gfx.MeshID
	shape uint32 // one-based in morphs.active
}

// packBaked lays a motion out as baked.wgsl reads it.
func packBaked(m *gfx.MeshData, verts uint32) (*bakedMesh, []uint32, error) {
	b := m.Baked
	if len(m.Skin) != 0 || len(m.Morphs) != 0 {
		return nil, nil, fmt.Errorf("render: mesh %q has a baked motion beside a skin or morph targets", m.Label)
	}
	if err := b.Validate(int(verts)); err != nil {
		return nil, nil, fmt.Errorf("render: mesh %q: %w", m.Label, err)
	}
	head := len(b.Clips) * bakedClipWords
	if len(b.Clips) > maxBakedClips || uint64(head)+uint64(len(b.Data)) > math.MaxUint32 {
		return nil, nil, fmt.Errorf("render: mesh %q has %d baked clips", m.Label, len(b.Clips))
	}
	words := make([]uint32, head, head+len(b.Data))
	for i := range b.Clips {
		c := &b.Clips[i]
		w := words[i*bakedClipWords:]
		for a := range 3 {
			w[a], w[3+a] = math.Float32bits(c.Min[a]), math.Float32bits((c.Max[a]-c.Min[a])/65535)
		}
		w[6], w[7] = uint32(head)+c.First*verts*gfx.BakedWords, c.Steps
		if c.Loop {
			w[7] |= 1 << 31
		}
		w[8], w[9] = math.Float32bits(c.Rate), verts
	}
	out := &bakedMesh{clips: append([]gfx.BakedClip(nil), b.Clips...)}
	return out, append(words, b.Data...), nil
}

// bakedBounds is the box of the mesh at rest and in all its clips.
func bakedBounds(m *gfx.MeshData, center, half mgl32.Vec3) (mgl32.Vec3, mgl32.Vec3, float32) {
	lo, hi := m.Baked.Bounds()
	for a := range 3 {
		lo[a], hi[a] = min(lo[a], center[a]-half[a]), max(hi[a], center[a]+half[a])
	}
	half = hi.Sub(lo).Mul(.5)
	return lo.Add(half), half, half.Len()
}

// begin sets the frame's time.
func (s *bakedPlays) begin(p *gfx.FramePacket) {
	s.clock = 0
	s.epoch, s.time = playEpoch(p.PlaySeconds)
	s.moved = !s.drawn || p.PlaySeconds != s.last
	s.last, s.drawn = p.PlaySeconds, true
	s.states = append(s.states[:0], make([]playState, len(p.Plays))...)
}

// playEpoch splits a packet's time into an epoch and the seconds since.
func playEpoch(seconds float64) (epoch float64, since float32) {
	if !(math.Abs(seconds) < 1e12) {
		seconds = 0
	}
	epoch = math.Floor(seconds/bakedEpoch) * bakedEpoch
	return epoch, float32(seconds - epoch)
}

// playStart is where in a clip a play is at the epoch. A loop's rounds are
// left out.
func playStart(c *gfx.BakedClip, start, speed float32, epoch float64) float32 {
	at := float64(start) + epoch*float64(speed)
	if length := float64(c.Steps) / float64(c.Rate); c.Loop {
		at = math.Mod(at, length)
	}
	return float32(min(max(at, -1e9), 1e9))
}

// playInstance adds the play of the packet's instance i to the weights.
func (r *Renderer) playInstance(p *gfx.FramePacket, i int, m *mesh) (morphed, error) {
	in, s := &p.Instances[i], &r.morphs
	if uint64(in.Play) > uint64(len(p.Plays)) {
		return morphed{}, fmt.Errorf("render: instance %d has play %d of %d", i, in.Play, len(p.Plays))
	}
	if mat, ok := r.material(in.Material); ok && mat.lit.Shader != LitShader && s.custom[mat.lit.Shader] == 0 {
		return morphed{}, nil
	}
	known := &s.plays.states[in.Play-1]
	if known.shape == 0 || known.mesh != in.Mesh {
		play, clips := p.Plays[in.Play-1], m.morphs.baked.clips
		if uint64(max(play.Clip, play.Next)) >= uint64(len(clips)) {
			return morphed{}, fmt.Errorf("render: instance %d plays clips %d and %d of %d", i, play.Clip, play.Next, len(clips))
		}
		if !finite(play.Blend, play.Start, play.NextStart, play.Speed, play.NextSpeed) {
			return morphed{}, fmt.Errorf("render: play %d is not finite", in.Play)
		}
		shape, ok := r.packPlay(&play, clips)
		if !ok {
			return morphed{}, nil
		}
		s.active = append(s.active, shape)
		*known = playState{in.Mesh, uint32(len(s.active))}
	}
	if len(s.states) == 0 {
		s.states = append(s.states, make([]uint32, len(p.Instances))...)
	}
	s.states[i] = known.shape
	r.stats.Morphs.Instances++
	return s.active[known.shape-1], nil
}

func (r *Renderer) packPlay(play *gfx.ClipPlay, clips []gfx.BakedClip) (morphed, bool) {
	s := &r.morphs
	limit := min(r.cullLimit()/gpuMorphActiveSize, 1<<(32-morphCountBits))
	if uint64(s.count)+3 > limit {
		r.stats.Morphs.Overflow++
		return morphed{}, false
	}
	write := func(x, y, z float32, w uint32) bool {
		at := len(s.data)
		end := at + gpuMorphActiveSize
		if cap(s.data) < end {
			s.data = append(s.data, make([]byte, end-at)...)
		}
		s.data = s.data[:end]
		s.count++
		if updateRecord16(s.data[at:], x, y, z, w) || at >= s.previous {
			s.uploads.add(at, end)
			return true
		}
		return false
	}
	if s.plays.clock == 0 {
		s.plays.clock = s.count + 1
		write(s.plays.time, 0, 0, 0)
	}
	blend := min(max(play.Blend, 0), 1)
	a, b := &clips[play.Clip], &clips[play.Next]
	first := s.count
	changed := write(playStart(a, play.Start, play.Speed, s.plays.epoch), play.Speed, blend, play.Clip|play.Next<<16)
	changed = write(playStart(b, play.NextStart, play.NextSpeed, s.plays.epoch), play.NextSpeed, 0, first-(s.plays.clock-1)) || changed
	plays := play.Speed != 0 && blend < 1 || play.NextSpeed != 0 && blend > 0
	return morphed{state: first<<morphCountBits | bakedState, changed: changed || plays && s.plays.moved}, true
}

// rayActive returns what the CPU's ray tracing needs to deform a vertex: the
// active weights, or the two records of a play and the time.
func rayActive(state uint32, data []byte) []byte {
	first, count := state>>morphCountBits, state&bakedState
	if count != bakedState {
		return data[first*gpuMorphActiveSize:][:count*gpuMorphActiveSize]
	}
	play := data[first*gpuMorphActiveSize:][:2*gpuMorphActiveSize]
	clock := first - binary.LittleEndian.Uint32(play[gpuMorphActiveSize+12:])
	return append(append(make([]byte, 0, 3*gpuMorphActiveSize), play...), data[clock*gpuMorphActiveSize:][:gpuMorphActiveSize]...)
}

// playActive is the same for a play that is not among the weights.
func playActive(p *gfx.FramePacket, number uint32, clips []gfx.BakedClip) []byte {
	if number == 0 || uint64(number) > uint64(len(p.Plays)) {
		return nil
	}
	play := p.Plays[number-1]
	if uint64(max(play.Clip, play.Next)) >= uint64(len(clips)) {
		return nil
	}
	epoch, since := playEpoch(p.PlaySeconds)
	out := make([]byte, 3*gpuMorphActiveSize)
	updateRecord16(out, playStart(&clips[play.Clip], play.Start, play.Speed, epoch), play.Speed, min(max(play.Blend, 0), 1), play.Clip|play.Next<<16)
	updateRecord16(out[gpuMorphActiveSize:], playStart(&clips[play.Next], play.NextStart, play.NextSpeed, epoch), play.NextSpeed, 0, 0)
	updateRecord16(out[2*gpuMorphActiveSize:], since, 0, 0, 0)
	return out
}

// baked decodes a vertex for the CPU's ray tracing, as baked.wgsl does for
// the GPU.
func (v rtVertex) baked(i uint32, words []uint32, active []byte) rtVertex {
	record := func(k int) (x, y, z float32, w uint32) {
		b := active[k*gpuMorphActiveSize:]
		f := func(at int) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b[at:])) }
		return f(0), f(4), f(8), binary.LittleEndian.Uint32(b[12:])
	}
	start, speed, blend, clips := record(0)
	start2, speed2, _, _ := record(1)
	now, _, _, _ := record(2)
	var pos, normal mgl32.Vec3
	for k, share := range [2]float32{1 - blend, blend} {
		if share == 0 {
			continue
		}
		clip, at := clips&0xffff, start+speed*now
		if k == 1 {
			clip, at = clips>>16, start2+speed2*now
		}
		w := words[clip*bakedClipWords:]
		f := func(k int) float32 { return math.Float32frombits(w[k]) }
		steps, loop := w[7]&^(1<<31), w[7]>>31 != 0
		a, b, t := bakedSteps(at*f(8), steps, loop)
		for _, part := range [2]struct {
			step  uint32
			share float32
		}{{a, share * (1 - t)}, {b, share * t}} {
			q := words[w[6]+(part.step*w[9]+i)*gfx.BakedWords:]
			p := mgl32.Vec3{f(0) + f(3)*float32(q[0]&0xffff), f(1) + f(4)*float32(q[0]>>16), f(2) + f(5)*float32(q[1]&0xffff)}
			pos, normal = pos.Add(p.Mul(part.share)), normal.Add(gfx.UnfoldNormal(q[2]).Mul(part.share))
		}
	}
	v.pos = pos
	if normal.LenSqr() > 1e-12 {
		v.normal = normal.Normalize()
	}
	return v
}

func bakedSteps(at float32, steps uint32, loop bool) (a, b uint32, t float32) {
	n := float32(steps)
	if loop {
		at -= float32(math.Floor(float64(at/n))) * n
	} else {
		at = min(max(at, 0), n-1)
	}
	a = min(uint32(at), steps-1)
	b = a + 1
	if b == steps {
		b = a
		if loop {
			b = 0
		}
	}
	return a, b, min(at-float32(a), 1)
}
