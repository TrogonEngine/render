package render

import (
	"cmp"
	"fmt"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// SmokeConfig describes a simulated volume. Zero fields take defaults.
type SmokeConfig struct {
	// Grid is the number of voxels along each side of the cube, 8 to 128, or
	// 64 for 0. A voxel takes 60 bytes, and time in proportion.
	Grid int
	// Turbulence breaks the flow up into puffs and eddies: 0 to 4, 1 by
	// default. A negative value leaves it smooth.
	Turbulence float32
	// Fade and Cooling are the shares of the smoke and of its heat that go
	// in a second, as rates: .35 and 1.8 by default. Fast cooling makes
	// short flames.
	Fade, Cooling float32
	// Look says how the smoke takes light. Its Volume and Transform are not
	// used. Zero fields are those of grey smoke over an orange flame.
	Look gfx.Volume
}

// Smoke is one of several simulated volumes. It moves, overlaps and shades
// other volumes like any gfx.Volume.
type Smoke struct {
	r      *Renderer
	cfg    SmokeConfig
	id     gfx.VolumeID
	width  float32 // of the last step, 0 before the first
	clock  float64
	odd    bool // which state holds the last step
	size   uint64
	state  [3]gfx.BufferID
	push   gfx.BufferID
	params gfx.BufferID
	pool   gfx.BufferID // that the groups write
	groups [2]gfx.BindGroupID
	data   [gpuPlumeSmokeSize]byte
	cmd    gfx.CommandList
}

type smokePrograms struct {
	layout                                                 gfx.BindGroupLayoutID
	reset, carry, force, spread, red, black, settle, index gfx.PipelineID
}

func (s *smokePrograms) build(r *Renderer) (err error) {
	if s.index != 0 {
		return nil
	}
	desc := layoutPlumeSmokeCompute()
	if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	if err = r.computePipelines("plume_smoke.wgsl", "smoke", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{
		"cs_smoke_reset": &s.reset, "cs_smoke_carry": &s.carry, "cs_smoke_force": &s.force, "cs_smoke_spread": &s.spread,
		"cs_smoke_red": &s.red, "cs_smoke_black": &s.black, "cs_smoke_settle": &s.settle, "cs_smoke_index": &s.index}); err != nil {
		s.free(r)
	}
	return err
}

func (s *smokePrograms) free(r *Renderer) {
	for _, id := range [...]gfx.PipelineID{s.reset, s.carry, s.force, s.spread, s.red, s.black, s.settle, s.index} {
		r.Defer(id.Resource())
	}
	r.Defer(s.layout.Resource())
	*s = smokePrograms{}
}

// What the highest codes of a simulated volume stand for: the simulation
// keeps within them.
const (
	smokeDensity = 12
	smokeHeat    = 8
	smokeSweeps  = 10 // of the pressure, each over both colours
)

// NewSmoke makes a simulated volume. Config.VolumeMemory bounds them all.
func (r *Renderer) NewSmoke(cfg SmokeConfig) (_ *Smoke, err error) {
	n := cmp.Or(cfg.Grid, 64)
	if n < 8 || n > 128 {
		return nil, fmt.Errorf("render: a smoke grid is 8 to 128 voxels a side")
	}
	cfg.Grid = n
	cfg.Turbulence = max(0, cmp.Or(cfg.Turbulence, 1))
	cfg.Fade, cfg.Cooling = cmp.Or(cfg.Fade, .35), cmp.Or(cfg.Cooling, 1.8)
	if !(cfg.Turbulence <= 4 && cfg.Fade >= 0 && cfg.Fade <= 60 && cfg.Cooling >= 0 && cfg.Cooling <= 60) {
		return nil, fmt.Errorf("render: invalid smoke turbulence, fade or cooling")
	}
	l := &cfg.Look
	l.Density = cmp.Or(l.Density, 2.4)
	l.Kelvin = cmp.Or(l.Kelvin, 2900)
	l.Glow = cmp.Or(l.Glow, 2)
	if l.Albedo == (mgl32.Vec3{}) {
		l.Albedo = mgl32.Vec3{.62, .6, .58}
	}
	if err := checkLook(l); err != nil {
		return nil, err
	}
	if err := r.openPlumes(); err != nil {
		return nil, err
	}
	p := &r.plumes
	voxels, bricks := uint64(n*n*n), uint32(n+6)/8
	index := uint64(bricks * bricks * bricks)
	s := &Smoke{r: r, cfg: cfg, size: voxels * 56}
	if voxels*16 > r.cullLimit() || (voxels+63)/64 > r.limits.MaxComputeWorkgroupsPerDimension {
		return nil, fmt.Errorf("render: a smoke grid of %d voxels a side: %w", n, gfx.ErrUnsupported)
	}
	if p.simulated+s.size+uint64(p.words)*4 > r.volumeMemory() {
		return nil, fmt.Errorf("render: another smoke needs %d MB, more than Config.VolumeMemory has left", s.size>>20)
	}
	if err := p.programs.build(r); err != nil {
		return nil, err
	}
	var at plumeRange
	defer func() {
		if err != nil {
			s.drop(r)
			p.release(at)
		}
	}()
	for _, b := range []struct {
		to    *gfx.BufferID
		name  string
		size  uint64
		usage gfx.BufferUsage
	}{{&s.state[0], "state", voxels * 16, gfx.BufferStorage}, {&s.state[1], "state", voxels * 16, gfx.BufferStorage}, {&s.state[2], "state", voxels * 16, gfx.BufferStorage},
		{&s.push, "pressure", voxels * 8, gfx.BufferStorage}, {&s.params, "params", gpuPlumeSmokeSize, gfx.BufferUniform | gfx.BufferCopyDst}} {
		if *b.to, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "smoke." + b.name, Size: b.size, Usage: b.usage, Tag: gfx.MemMesh}); err != nil {
			return nil, err
		}
	}
	if at, err = p.reserve(r, uint32(index+voxels)); err != nil {
		return nil, err
	}
	if err = r.dev.WriteBuffer(p.pool, uint64(at.first)*4, make([]byte, (index+voxels)*4)); err != nil {
		return nil, err
	}
	p.simulated += s.size
	if p.smokes == nil {
		p.smokes = make(map[*Smoke]struct{})
	}
	p.smokes[s] = struct{}{}
	s.id = gfx.VolumeID(p.volumes.Insert(plumeVolume{at: at, bricks: [3]uint32{bricks, bricks, bricks}, whole: uint32(n), density: smokeDensity, heat: 1, soot: 3}))
	return s, nil
}

// bind makes the groups again when the pool has moved.
func (s *Smoke) bind(r *Renderer) error {
	p := &r.plumes
	if s.pool == p.pool {
		return nil
	}
	var groups [2]gfx.BindGroupID
	for i := range groups {
		b := plumeSmokeComputeBindings{Smoke: s.params, SmokeOld: s.state[2*i], SmokeMoved: s.state[1], SmokeNew: s.state[2-2*i], SmokePush: s.push, SmokePool: p.pool}
		var err error
		if groups[i], err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "smoke", Layout: p.programs.layout, Entries: b.entries()}); err != nil {
			r.Defer(groups[0].Resource())
			return err
		}
	}
	for _, g := range s.groups {
		r.Defer(g.Resource())
	}
	s.groups, s.pool = groups, p.pool
	return nil
}

// Step advances the simulation. Call it between frames, once for each tick.
// The field moves along with step.Min. The same steps give the same smoke.
func (s *Smoke) Step(step SmokeStep) error {
	r := s.r
	if r == nil || r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: step smoke between frames")
	}
	v, ok := r.plumes.volumes.Get(volumeHandle(s.id))
	if !ok {
		return gfx.ErrInvalidHandle
	}
	n := s.cfg.Grid
	if !(step.Width >= .1 && step.Width <= 1000 && step.Seconds > 0 && step.Seconds <= .1 && step.Wind.LenSqr() <= 900) ||
		!finite(step.Min[:]...) || len(step.Sources) > 8 {
		return fmt.Errorf("render: invalid smoke step")
	}
	scale := float32(n-1) / step.Width
	u := gpuPlumeSmoke{Grid: [4]uint32{uint32(n), uint32(len(step.Sources)), v.at.first + v.bricks[0]*v.bricks[1]*v.bricks[2], v.at.first},
		Step: mgl32.Vec4{step.Seconds, scale, float32(s.clock), s.cfg.Turbulence}, Wind: step.Wind.Vec4(s.cfg.Fade),
		Cool: mgl32.Vec4{s.cfg.Cooling, 1. / smokeDensity, 1. / smokeHeat}}
	for i, a := range step.Sources {
		p := a.Position.Sub(step.Min).Mul(scale)
		if !(min(p[0], p[1], p[2]) >= 0 && max(p[0], p[1], p[2]) <= float32(n-1) && a.Radius*scale >= 1 && a.Radius <= step.Width &&
			min(a.Heat, a.Density, a.Updraft) >= 0 && max(a.Heat, a.Density, a.Updraft) <= 100) {
			return fmt.Errorf("render: invalid smoke source %d", i)
		}
		u.Source[i] = p.Vec4(1 / (a.Radius * scale))
		u.Rates[i] = mgl32.Vec4{a.Density, a.Heat, a.Updraft}
	}
	if err := s.bind(r); err != nil {
		return err
	}
	fresh := step.Reset || step.Width != s.width
	if fresh {
		u.Step[2] = 0
	}
	u.Encode(s.data[:])
	if err := r.dev.WriteBuffer(s.params, 0, s.data[:]); err != nil {
		return err
	}
	c, side := &s.cmd, 0
	if s.odd {
		side = 1
	}
	c.Reset()
	voxels, bricks := uint32(n*n*n), v.bricks[0]*v.bricks[1]*v.bricks[2]
	run := func(pipe gfx.PipelineID, group int, items uint32) {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(groupPlumeSmokeCompute, s.groups[group])
		c.Dispatch((items+63)/64, 1, 1)
		c.EndPass()
	}
	p := &r.plumes.programs
	if fresh {
		run(p.reset, 1-side, voxels) // writes what this step reads
	}
	run(p.carry, side, voxels)
	run(p.force, side, voxels)
	run(p.spread, side, voxels)
	for range smokeSweeps {
		run(p.red, side, voxels)
		run(p.black, side, voxels)
	}
	run(p.settle, side, voxels)
	run(p.index, side, bricks)
	idx, err := r.dev.Submit(c)
	if err != nil {
		return err
	}
	r.last = idx
	if fresh {
		s.clock = 0
	}
	s.clock += float64(step.Seconds)
	if s.clock > 4096 {
		s.clock -= 4096 // the noise keeps its precision
	}
	s.odd, s.width = !s.odd, step.Width
	v.min, v.max = step.Min, step.Min.Add(mgl32.Vec3{step.Width, step.Width, step.Width})
	r.plumes.revision++
	r.viewCache.valid = false
	return nil
}

// Append draws the smoke in this frame, where its last step put it.
func (s *Smoke) Append(p *gfx.FramePacket) {
	if s.r == nil || s.width == 0 {
		return
	}
	v := s.cfg.Look
	v.Volume, v.Transform = s.id, mgl32.Ident4()
	p.Volumes = append(p.Volumes, v)
}

// Close releases the smoke. A packet must not show it afterwards.
func (s *Smoke) Close() error {
	r := s.r
	if r == nil || r.closed {
		return nil
	}
	s.drop(r)
	delete(r.plumes.smokes, s)
	r.plumes.simulated -= s.size
	return r.DestroyVolume(s.id)
}

func (s *Smoke) drop(r *Renderer) {
	s.r = nil
	for _, g := range s.groups {
		r.Defer(g.Resource())
	}
	for _, b := range append(s.state[:], s.push, s.params) {
		r.Defer(b.Resource())
	}
}
