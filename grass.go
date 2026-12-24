package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Plants that bend away from what moves through them ([gfx.GrassField]). A
// map around the camera holds a damped spring for each place. Only the
// places somebody touched are solved, on the processor: these are few, and
// so it works on every backend. The vertex shaders read the map from a
// texture (grass.wgsl).

// DefaultGrassGrid is [Config.GrassGrid] when that is zero.
const DefaultGrassGrid = 256

// grassReach is how far beside a body the blades that touch it stand.
const grassReach = .14

type grassCell struct {
	lean, speed [2]float32
	rest        [2]float32 // where the spring pulls to: trodden plants rise slowly
}

type grassField struct {
	texture gfx.TextureID // one cell without a lean until a field is used
	failed  bool
	side    int
	on      bool
	moved   bool // the plants lean otherwise than in the last frame
	stale   bool // the texture still says that they moved
	size    float32
	first   [2]int64
	origin  [3]float64
	prior   [3]float64 // the origin of the last frame
	seconds float64
	cells   []grassCell
	active  []int32
	live    []bool // whether a cell is in active
	last    map[uint64]grassStep
	frame   uint64
	data    []byte
	lo, hi  mgl32.Vec2 // around the active cells, in the packet's coordinates
}

type grassStep struct {
	at    [2]float64 // in the world
	frame uint64
}

func (g *grassField) free(r *Renderer) {
	r.Defer(g.texture.Resource())
	*g = grassField{}
}

func (g *grassField) create(r *Renderer, side uint32) error {
	id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "grass", Width: side, Height: side, Format: gfx.FormatRGBA16Float,
		Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture})
	if err != nil {
		return err
	}
	if err := r.dev.WriteTexture(id, 0, 0, make([]byte, side*side*8)); err != nil {
		r.Defer(id.Resource())
		return err
	}
	r.Defer(g.texture.Resource())
	g.texture = id
	return nil
}

// grow makes the map with the first field. The views' groups hold the
// texture, so they are made again, as after a change of the scene settings.
func (g *grassField) grow(r *Renderer) error {
	if g.side != 0 || g.failed {
		return nil
	}
	side := r.cfg.GrassGrid
	if side == 0 {
		side = DefaultGrassGrid
	}
	err := fmt.Errorf("GrassGrid %d is not a power of two from 32 to 1024", side)
	if side >= 32 && side <= 1024 && side&(side-1) == 0 {
		err = g.create(r, uint32(side))
	}
	if err != nil {
		g.failed = true
		if errors.Is(err, gfx.ErrDeviceLost) {
			return err
		}
		r.log.Warn("render: plants do not bend away", "err", err)
		return nil
	}
	g.side = side
	g.cells, g.live, g.data = make([]grassCell, side*side), make([]bool, side*side), make([]byte, side*side*8)
	for i := range r.views {
		r.freeTargets(&r.views[i], false)
	}
	r.views = r.views[:0]
	if !r.builtins {
		return nil
	}
	s := &r.shared
	for f := range 6 {
		b := frameBindings{Frame: s.capFrameU[f], BendField: g.texture}
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "capture.frame", Layout: r.lay.frame, Entries: b.entries()})
		if err != nil {
			return err
		}
		r.Defer(s.capFrameG[f].Resource())
		s.capFrameG[f] = id
	}
	return nil
}

func (g *grassField) cell() float64 { return float64(g.size) / float64(g.side) }

func checkGrass(f *gfx.GrassField, pushers []gfx.GrassPusher) error {
	if f.Size == 0 {
		return nil
	}
	ok := f.Size >= 1 && f.Size <= 1000 && finite(f.Center[:]...) && f.Swing >= 0 && f.Swing <= 100 && f.Damping >= 0 && f.Damping <= 1 &&
		f.Recovery >= 0 && f.Recovery <= 1e4 && !math.IsNaN(f.Seconds) && !math.IsInf(f.Seconds, 0)
	for _, o := range f.Origin {
		ok = ok && math.Abs(o) <= 1e9
	}
	for i := range pushers {
		b := &pushers[i]
		ok = ok && finite(b.At[:]...) && b.Radius >= 0 && b.Radius <= 100 && b.Strength >= 0 && b.Strength <= 1
	}
	if !ok {
		return errors.New("render: invalid field of plants")
	}
	return nil
}

// forget lets every blade stand.
func (g *grassField) forget() {
	for _, i := range g.active {
		g.cells[i], g.live[i] = grassCell{}, false
		clear(g.data[8*i : 8*i+8])
	}
	g.stale = g.stale || len(g.active) > 0
	g.active = g.active[:0]
	clear(g.last)
}

// prepare brings the map to the packet, before anything reads it.
func (g *grassField) prepare(r *Renderer, p *gfx.FramePacket) error {
	f := &p.Grass
	g.moved = false
	if err := checkGrass(f, p.GrassPushers); err != nil {
		return err
	}
	if f.Size == 0 {
		if g.on {
			g.moved = len(g.active) > 0
			g.forget()
			g.on = false
		}
		return nil
	}
	if err := g.grow(r); err != nil || g.side == 0 {
		return err
	}
	fresh := !g.on || g.size != f.Size || f.Seconds < g.seconds
	if fresh {
		g.moved = len(g.active) > 0
		g.forget()
		g.seconds, g.prior = f.Seconds, f.Origin
	} else {
		g.prior = g.origin
	}
	g.on, g.size, g.origin = true, f.Size, f.Origin
	dt := f.Seconds - g.seconds
	g.seconds = f.Seconds
	g.follow(f)
	// A slow frame takes several steps, so that the plants spring back when
	// the body leaves them and not when the frame ends.
	steps := int(min(30, max(1, math.Ceil(dt*60-.01))))
	for i := range steps {
		g.swing(f, float32(dt/float64(steps)))
		g.push(f, p.GrassPushers, i, steps, dt)
	}
	g.show()
	if !g.moved && !g.stale {
		return nil
	}
	g.stale = g.moved
	return r.dev.WriteTexture(g.texture, 0, 0, g.data)
}

// follow moves the square with the camera and drops what it leaves.
func (g *grassField) follow(f *gfx.GrassField) {
	var first [2]int64
	cell, n := g.cell(), int64(g.side)
	for i, axis := range [2]int{0, 2} {
		first[i] = int64(math.Floor((f.Origin[axis]+float64(f.Center[axis]))/cell - float64(g.side)/2))
	}
	if first == g.first {
		return
	}
	old := g.first
	g.first = first
	kept := g.active[:0]
	for _, i := range g.active {
		x, z := old[0]+(int64(i)%n-old[0])&(n-1), old[1]+(int64(i)/n-old[1])&(n-1)
		if x < first[0] || z < first[1] || x >= first[0]+n || z >= first[1]+n {
			g.drop(i)
			continue
		}
		kept = append(kept, i)
	}
	g.active = kept
}

func (g *grassField) drop(i int32) {
	g.cells[i], g.live[i] = grassCell{}, false
	clear(g.data[8*i : 8*i+8])
	g.moved = true
}

// swing solves the springs exactly for the time that passed, so the frame
// rate has no part in it.
func (g *grassField) swing(f *gfx.GrassField, dt float32) {
	if dt <= 0 {
		return
	}
	rate, damp, recovery := f.Swing, f.Damping, f.Recovery
	if rate == 0 {
		rate = 1.7
	}
	if damp == 0 {
		damp = .22
	}
	if recovery == 0 {
		recovery = 1.5
	}
	damp = min(damp, .999)
	rise := float32(math.Exp(-float64(dt / recovery)))
	// Neighbours swing at four slightly different rates.
	type spring struct{ c, s, w2, zw float32 }
	var springs [4]spring
	for k := range springs {
		w := 2 * math.Pi * float64(rate) * (.88 + .08*float64(k))
		zw := w * float64(damp)
		wd := math.Sqrt(w*w - zw*zw)
		e := math.Exp(-zw * float64(dt))
		sin, cos := math.Sincos(wd * float64(dt))
		springs[k] = spring{float32(e * cos), float32(e * sin / wd), float32(w * w), float32(zw)}
	}
	kept := g.active[:0]
	for _, i := range g.active {
		c := &g.cells[i]
		q := &springs[uint32(i)*0x9e3779b1>>30]
		big := float32(0)
		for k := range 2 {
			u, v := c.lean[k]-c.rest[k], c.speed[k]
			c.rest[k] *= rise
			u, v = u*q.c+(v+q.zw*u)*q.s, v*q.c-(q.zw*v+q.w2*u)*q.s
			c.lean[k], c.speed[k] = c.rest[k]+u, v
			big = max(big, mgl32.Abs(u), mgl32.Abs(v)*.1, mgl32.Abs(c.rest[k]))
		}
		if big < .004 {
			g.drop(i)
			continue
		}
		kept = append(kept, i)
	}
	g.active = kept
}

// push bends what lies on one of the steps of the way of each pusher since
// the last frame.
func (g *grassField) push(f *gfx.GrassField, pushers []gfx.GrassPusher, step, steps int, dt float64) {
	if g.last == nil {
		g.last = make(map[uint64]grassStep)
	}
	if step == 0 {
		g.frame++
	}
	cell := g.cell()
	n := int64(g.side)
	for i := range pushers {
		b := &pushers[i]
		now := [2]float64{f.Origin[0] + float64(b.At[0]), f.Origin[2] + float64(b.At[2])}
		was, known := g.last[b.ID]
		if !known || math.Hypot(now[0]-was.at[0], now[1]-was.at[1]) > 4 {
			was.at = now
		}
		if left := float64(steps - step); left > 1 {
			// last holds where the step before ended.
			for k := range now {
				now[k] = was.at[k] + (now[k]-was.at[k])/left
			}
		}
		g.last[b.ID] = grassStep{now, g.frame}
		way := [2]float64{now[0] - was.at[0], now[1] - was.at[1]}
		length := math.Hypot(way[0], way[1])
		var drag [2]float64 // blades are also pulled along
		if length > 1e-6 && dt > 0 {
			pull := .7 * min(1, length*float64(steps)/dt/1.2)
			drag = [2]float64{way[0] / length * pull, way[1] / length * pull}
		}
		strength := b.Strength
		if strength == 0 {
			strength = 1
		}
		core, reach := .6*float64(b.Radius), 1.2*float64(b.Radius)+grassReach
		var lo, hi [2]int64
		for k := range 2 {
			lo[k] = max(g.first[k], int64(math.Floor((min(now[k], was.at[k])-reach)/cell)))
			hi[k] = min(g.first[k]+n-1, int64(math.Floor((max(now[k], was.at[k])+reach)/cell)))
		}
		for z := lo[1]; z <= hi[1]; z++ {
			for x := lo[0]; x <= hi[0]; x++ {
				at := [2]float64{(float64(x) + .5) * cell, (float64(z) + .5) * cell}
				t := 0.0
				if length > 1e-6 {
					t = min(1, max(0, ((at[0]-was.at[0])*way[0]+(at[1]-was.at[1])*way[1])/(length*length)))
				}
				out := [2]float64{at[0] - was.at[0] - t*way[0], at[1] - was.at[1] - t*way[1]}
				d := math.Hypot(out[0], out[1])
				if d >= reach {
					continue
				}
				s := min(1, (reach-d)/(reach-core))
				s = s * s * (3 - 2*s) * float64(strength)
				dir := [2]float64{out[0]/reach*1.6 + drag[0], out[1]/reach*1.6 + drag[1]}
				l := math.Hypot(dir[0], dir[1])
				if l < 1e-4 {
					dir, l = [2]float64{1, 0}, 1 // right under it
				}
				g.bend(int32((z&(n-1))*n+x&(n-1)), [2]float32{float32(dir[0] / l), float32(dir[1] / l)}, float32(s))
			}
		}
	}
	for id, s := range g.last {
		if s.frame != g.frame {
			delete(g.last, id)
		}
	}
}

// bend makes a place lean at least by much towards dir.
func (g *grassField) bend(i int32, dir [2]float32, much float32) {
	c := &g.cells[i]
	lean := c.lean[0]*dir[0] + c.lean[1]*dir[1]
	if lean < much {
		for k := range 2 {
			c.lean[k] += dir[k] * (much - lean)
		}
		if l := float32(math.Hypot(float64(c.lean[0]), float64(c.lean[1]))); l > 1 {
			c.lean[0] /= l
			c.lean[1] /= l
		}
		if v := c.speed[0]*dir[0] + c.speed[1]*dir[1]; v < 0 {
			c.speed[0] -= dir[0] * v
			c.speed[1] -= dir[1] * v
		}
	}
	if .9*much > float32(math.Hypot(float64(c.rest[0]), float64(c.rest[1]))) {
		c.rest = [2]float32{.9 * c.lean[0], .9 * c.lean[1]}
	}
	if !g.live[i] {
		g.live[i] = true
		g.active = append(g.active, i)
	}
}

// show writes how the plants lean now, beside how they leant.
func (g *grassField) show() {
	inf := float32(math.Inf(1))
	g.lo, g.hi = mgl32.Vec2{inf, inf}, mgl32.Vec2{-inf, -inf}
	cell, n := g.cell(), int64(g.side)
	for _, i := range g.active {
		b := g.data[8*i:][:8]
		copy(b[4:], b[:4])
		binary.LittleEndian.PutUint16(b, halfBits(g.cells[i].lean[0]))
		binary.LittleEndian.PutUint16(b[2:], halfBits(g.cells[i].lean[1]))
		g.moved = g.moved || !slices.Equal(b[:4], b[4:])
		for k, at := range [2]int64{int64(i) % n, int64(i) / n} {
			x := float32(float64(g.first[k]+(at-g.first[k])&(n-1))*cell - g.origin[2*k])
			g.lo[k], g.hi[k] = min(g.lo[k], x-float32(cell)), max(g.hi[k], x+2*float32(cell))
		}
	}
}

// halfBits rounds a small number to half precision.
func halfBits(x float32) uint16 {
	b := math.Float32bits(x)
	sign := uint16(b >> 16 & 0x8000)
	e := int(b>>23&0xff) - 112
	switch {
	case e <= 0:
		return sign | uint16(math.RoundToEven(math.Abs(float64(x))*(1<<24)))
	case e >= 31:
		return sign | 0x7bff
	}
	return sign | min(0x7bff, uint16((b&0x7fffffff-112<<23+1<<12)>>13))
}

// touches reports whether an instance stands where plants lean.
func (g *grassField) touches(model *mgl32.Mat4, m *mesh) bool {
	at := model.Mul4x1(m.center.Vec4(1))
	reach := m.radius * maxScale(*model)
	return at[0]+reach >= g.lo[0] && at[0]-reach <= g.hi[0] && at[2]+reach >= g.lo[1] && at[2]-reach <= g.hi[1]
}

func (g *grassField) fill(f *gpuFrame) {
	if !g.on || len(g.active) == 0 && !g.stale {
		return
	}
	cell, n := g.cell(), int64(g.side-1)
	place := func(k int, origin *[3]float64) float32 {
		return float32((float64(g.first[k])+.5)*cell - origin[2*k])
	}
	f.GrassArea = mgl32.Vec4{place(0, &g.origin), place(1, &g.origin), float32(1 / cell)}
	f.GrassInfo = [4]uint32{uint32(g.first[0] & n), uint32(g.first[1] & n), uint32(g.side)}
	f.GrassPrior = mgl32.Vec4{place(0, &g.prior), place(1, &g.prior)}
}
