package render

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	maxLiquidShapes = 16
	maxLiquidCells  = 1 << 18
	liquidRadius    = 1.15 // of a drawn particle, in spacings
)

// LiquidConfig describes a liquid of particles. Zero fields take defaults.
type LiquidConfig struct {
	// Min and Max are the corners of the box that holds the liquid. Its
	// walls are solid. With Open only the floor is, and what crosses the
	// other sides is gone.
	Min, Max mgl32.Vec3
	Open     bool
	// Spacing is the distance between particles at rest, .05 m by default.
	// Halving it takes eight times the particles for the same water.
	Spacing float32
	// Particles is the most there can be: 32768 by default, at most 262144.
	// What a source adds past that is lost. A particle takes 112 bytes.
	Particles int
	// Substeps and Iterations trade time for stiffness: 2 and 3 by default.
	// Fast water needs substeps, deep water iterations.
	Substeps, Iterations int
	// Viscosity is from 0 for thin water to 1 for syrup, .05 by default. A
	// negative value is none.
	Viscosity float32
	// Cohesion holds drops together, from 0 to 1.
	Cohesion float32
	// Foam is how easily fast water turns white, 1 by default. A negative
	// value is never.
	Foam float32
	// Gravity is {0, -9.81, 0} for the zero vector.
	Gravity mgl32.Vec3
	// Field is solid ground of any shape, from its signed distances.
	Field *LiquidField
	// Look says how the liquid takes light. Its Liquid is not used.
	Look gfx.Liquid
}

// LiquidField holds distances to a solid at the points of a grid, negative
// inside it.
type LiquidField struct {
	Min      mgl32.Vec3
	Cell     float32
	Size     [3]int    // points along each axis, at least 2
	Distance []float32 // along X first, then Y, then Z
}

// NewLiquidField samples a distance function over a box.
func NewLiquidField(from, to mgl32.Vec3, cell float32, distance func(mgl32.Vec3) float32) (*LiquidField, error) {
	f := &LiquidField{Min: from, Cell: cell}
	n := 1.
	for i := range f.Size {
		side := math.Ceil(float64((to[i]-from[i])/cell)) + 1
		if !(cell > 0 && side >= 2 && side <= 1024) {
			return nil, fmt.Errorf("render: invalid box or cell of a liquid field")
		}
		f.Size[i] = int(side)
		n *= side
	}
	if n > maxLiquidField {
		return nil, fmt.Errorf("render: a liquid field of %.0f points, more than %d", n, maxLiquidField)
	}
	f.Distance = make([]float32, 0, int(n))
	for z := range f.Size[2] {
		for y := range f.Size[1] {
			for x := range f.Size[0] {
				f.Distance = append(f.Distance, distance(from.Add(mgl32.Vec3{float32(x), float32(y), float32(z)}.Mul(cell))))
			}
		}
	}
	return f, nil
}

// NewLiquidGround is the field of a terrain of the given heights.
func NewLiquidGround(from, to mgl32.Vec3, cell float32, height func(x, z float32) float32) (*LiquidField, error) {
	return NewLiquidField(from, to, cell, func(p mgl32.Vec3) float32 {
		// The height above a slope, turned into the distance to it.
		h := height(p[0], p[2])
		dx, dz := (height(p[0]+cell, p[2])-h)/cell, (height(p[0], p[2]+cell)-h)/cell
		return (p[1] - h) / float32(math.Sqrt(float64(1+dx*dx+dz*dz)))
	})
}

const maxLiquidField = 1 << 22

func (f *LiquidField) validate() error {
	n := 1
	for _, s := range f.Size {
		if s < 2 || s > 1024 {
			return fmt.Errorf("render: a liquid field has 2 to 1024 points along each axis")
		}
		n *= s
	}
	if n > maxLiquidField || len(f.Distance) != n || !(f.Cell > 0) || !finite(f.Cell) || !finite(f.Min[:]...) || !finite(f.Distance...) {
		return fmt.Errorf("render: invalid liquid field")
	}
	return nil
}

// LiquidShapeType is the form of a [LiquidShape].
type LiquidShapeType uint8

const (
	LiquidSphere LiquidShapeType = iota
	LiquidBox
	LiquidCapsule
)

// LiquidShape is a solid that the liquid flows around, or a drain.
type LiquidShape struct {
	Type   LiquidShapeType
	Center mgl32.Vec3
	// End is the other end of a capsule, and Center the first.
	End mgl32.Vec3
	// Half is half the size of a box, before Radius rounds it.
	Half     mgl32.Vec3
	Rotation mgl32.Quat // of a box; the zero value is none
	Radius   float32
	// Velocity and Spin say how the shape moves, so that it drags the
	// liquid along. Friction is from 0 to 1.
	Velocity, Spin mgl32.Vec3
	Friction       float32
	// Drain removes the liquid inside the shape, which is not solid then.
	Drain bool
}

// LiquidSource pours liquid out of a round opening.
type LiquidSource struct {
	Position mgl32.Vec3
	Velocity mgl32.Vec3 // out of the opening, at least .1 m/s
	Radius   float32
}

// LiquidBlock is a box of liquid added at once.
type LiquidBlock struct {
	Min, Max, Velocity mgl32.Vec3
}

// LiquidStep is one tick of a liquid.
type LiquidStep struct {
	Seconds float32 // at most .05
	Shapes  []LiquidShape
	Sources []LiquidSource
	Blocks  []LiquidBlock
	Reset   bool // starts empty
}

// Liquid is a simulated liquid. It lives on the GPU: the game cannot read it
// back, and two runs may differ in small drops.
type Liquid struct {
	r         *Renderer
	id        gfx.LiquidID
	cfg       LiquidConfig
	cells     [3]uint32
	used      uint32    // slots that may hold a particle
	carry     []float32 // distance that each source has poured
	kernel    mgl32.Vec4
	size      uint64
	place     gfx.BufferID
	buffers   [8]gfx.BufferID // all, the place first
	group     gfx.BindGroupID
	look      gfx.BufferID
	params    gfx.BufferID
	lookGroup gfx.BindGroupID
	lastLook  []byte
	seed      uint32
	added     []byte
	data      [gpuLiquidSize]byte
	cmd       gfx.CommandList
	async     liquidAsync
}

type liquidPrograms struct {
	layout                                                                       gfx.BindGroupLayoutID
	clear, add, count, scan, sums, starts, sort, live, press, part, keep, finish gfx.PipelineID
	showLayout                                                                   gfx.BindGroupLayoutID
	show                                                                         gfx.PipelineID // see liquid_async.go
}

func (s *liquidPrograms) all() map[string]*gfx.PipelineID {
	return map[string]*gfx.PipelineID{"cs_liquid_clear": &s.clear, "cs_liquid_add": &s.add, "cs_liquid_count": &s.count,
		"cs_liquid_scan": &s.scan, "cs_liquid_sums": &s.sums, "cs_liquid_starts": &s.starts, "cs_liquid_sort": &s.sort, "cs_liquid_live": &s.live,
		"cs_liquid_press": &s.press, "cs_liquid_part": &s.part, "cs_liquid_keep": &s.keep, "cs_liquid_finish": &s.finish}
}

func (s *liquidPrograms) build(r *Renderer) (err error) {
	if s.finish != 0 {
		return nil
	}
	desc := layoutLiquidCompute()
	if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	if err = r.computePipelines("liquid_sim.wgsl", "liquid", []gfx.BindGroupLayoutID{s.layout}, s.all()); err != nil {
		s.free(r)
	}
	return err
}

func (s *liquidPrograms) free(r *Renderer) {
	for _, id := range s.all() {
		r.Defer(id.Resource())
	}
	r.Defer(s.layout.Resource())
	r.Defer(s.show.Resource())
	r.Defer(s.showLayout.Resource())
	*s = liquidPrograms{}
}

// liquidState is empty until the first liquid.
type liquidState struct {
	liquids  core.Arena[*Liquid]
	programs liquidPrograms
	bytes    uint64
	drawn    []liquidItem
	late     bool // the frame shows a liquid without its last step
}

func (s *liquidState) close(r *Renderer) {
	for _, l := range s.liquids.All() {
		(*l).drop(r)
	}
	s.programs.free(r)
	*s = liquidState{}
}

func liquidHandle(id gfx.LiquidID) core.Handle[*Liquid] { return core.Handle[*Liquid](id) }

// liquidKernel returns the reach, one over the density at rest, the
// softness of the constraint and the scale of the kernel's slope.
func liquidKernel(spacing float32) mgl32.Vec4 {
	const reach = 2 // spacings
	var sum float64
	for x := -reach; x <= reach; x++ {
		for y := -reach; y <= reach; y++ {
			for z := -reach; z <= reach; z++ {
				t := max(0, 1-float64(x*x+y*y+z*z)/(reach*reach))
				sum += t * t * t
			}
		}
	}
	return mgl32.Vec4{reach * spacing, float32(1 / sum), .05 / (spacing * spacing), float32(45/(math.Pi*reach*reach*reach*reach)) / spacing}
}

// NewLiquid makes a liquid, empty. It counts towards Config.VolumeMemory.
func (r *Renderer) NewLiquid(cfg LiquidConfig) (_ *Liquid, err error) {
	if r.closed {
		return nil, gfx.ErrClosed
	}
	cfg.Spacing = cmp.Or(cfg.Spacing, .05)
	cfg.Particles = cmp.Or(cfg.Particles, 32768)
	cfg.Substeps, cfg.Iterations = cmp.Or(cfg.Substeps, 2), cmp.Or(cfg.Iterations, 3)
	cfg.Viscosity, cfg.Foam = max(0, cmp.Or(cfg.Viscosity, .05)), max(0, cmp.Or(cfg.Foam, 1))
	if cfg.Gravity == (mgl32.Vec3{}) {
		cfg.Gravity = mgl32.Vec3{0, -9.81, 0}
	}
	if !(cfg.Spacing >= .001 && cfg.Spacing <= 10) || cfg.Particles < 64 || cfg.Particles > 1<<18 || cfg.Substeps < 1 || cfg.Substeps > 8 ||
		cfg.Iterations < 1 || cfg.Iterations > 16 || !(cfg.Viscosity <= 1 && cfg.Cohesion >= 0 && cfg.Cohesion <= 1 && cfg.Foam <= 10 && cfg.Gravity.Len() <= 1000) {
		return nil, fmt.Errorf("render: a liquid's spacing, particles, steps or material are out of range")
	}
	if err := liquidLookOf(&cfg.Look); err != nil {
		return nil, err
	}
	l := &Liquid{cfg: cfg, kernel: liquidKernel(cfg.Spacing)}
	cells := 1.
	for i := range l.cells {
		n := math.Ceil(float64((cfg.Max[i] - cfg.Min[i]) / l.kernel[0]))
		if !(n >= 2 && n <= maxLiquidCells) || !finite(cfg.Min[i], cfg.Max[i]) {
			return nil, fmt.Errorf("render: a liquid's box must be at least 4 spacings wide")
		}
		l.cells[i] = uint32(n)
		cells *= n
	}
	if cells > maxLiquidCells {
		return nil, fmt.Errorf("render: a liquid's box holds %.0f cells of two spacings, more than %d: use a smaller box or a larger spacing", cells, maxLiquidCells)
	}
	field := []float32{0}
	if cfg.Field != nil {
		if err := cfg.Field.validate(); err != nil {
			return nil, err
		}
		field = cfg.Field.Distance
	}
	l.cfg.Field = nil // the GPU keeps it
	lim := &r.limits
	n, words := uint64(cfg.Particles), 3+3*uint64(cells)+uint64(cells)/256+1
	if !r.builtins || !r.dev.Caps().Backend.DesktopCompute() || lim.MaxStorageBuffersPerShaderStage < 7 || lim.MaxUniformBufferBindingSize < gpuLiquidSize ||
		max(n*32, words*4, uint64(len(field))*4) > r.cullLimit() || lim.MaxComputeWorkgroupsPerDimension < 2*maxLiquidCells/64+1 || r.checkWorkgroup("liquid", 256, 1) != nil {
		return nil, fmt.Errorf("render: liquids need desktop compute: %w", gfx.ErrUnsupported)
	}
	l.size = n*112 + words*4 + uint64(len(field))*4
	l.async.dev = r.asyncDevice()
	async := l.async.dev != nil
	if async {
		l.size += 2 * n * 16
	}
	if used := r.plumes.simulated + uint64(r.plumes.words)*4; used+l.size > r.volumeMemory() {
		return nil, fmt.Errorf("render: another liquid needs %d MB, more than Config.VolumeMemory has left", l.size>>20)
	}
	p := &r.liquids.programs
	if err := p.build(r); err != nil {
		return nil, err
	}
	if async {
		if err := p.buildShow(r); err != nil {
			return nil, err
		}
	}
	defer func() {
		if err != nil {
			l.drop(r)
		}
	}()
	const store, write = gfx.BufferStorage, gfx.BufferCopyDst
	for i, b := range []struct {
		name  string
		size  uint64
		usage gfx.BufferUsage
	}{{"place", n * 16, store | gfx.BufferVertex}, {"speed", n * 16, store}, {"old_place", n * 16, store}, {"old_speed", n * 16, store}, {"guess", n * 16, store},
		{"cells", words * 4, store | write}, {"added", n * 32, store | write}, {"field", uint64(len(field)) * 4, store | write}} {
		if l.buffers[i], err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "liquid." + b.name, Size: b.size, Usage: b.usage, Tag: gfx.MemMesh, Async: async}); err != nil {
			return nil, err
		}
	}
	l.place = l.buffers[0]
	if async {
		if err = l.async.create(r, l); err != nil {
			return nil, err
		}
	}
	data := make([]byte, 0, len(field)*4)
	for _, d := range field {
		data = binary.LittleEndian.AppendUint32(data, math.Float32bits(d))
	}
	l.r = r
	if err = l.writeStep(l.buffers[7], data); err != nil {
		return nil, err
	}
	for _, b := range []struct {
		to   *gfx.BufferID
		size uint64
	}{{&l.look, gpuLiquidLookSize}} {
		if *b.to, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "liquid.look", Size: b.size, Usage: gfx.BufferUniform | write, Tag: gfx.MemUniform}); err != nil {
			return nil, err
		}
	}
	lb := liquidLookBindings{Liquid: l.look}
	if l.lookGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "liquid.look", Layout: r.lay.liquidLook, Entries: lb.entries()}); err != nil {
		return nil, err
	}
	if cfg.Field != nil {
		l.cfg.Field = &LiquidField{Min: cfg.Field.Min, Cell: cfg.Field.Cell, Size: cfg.Field.Size}
	}
	r.liquids.bytes += l.size
	l.id = gfx.LiquidID(r.liquids.liquids.Insert(l))
	return l, nil
}

// liquidLookOf fills the defaults of a look and checks it.
func liquidLookOf(v *gfx.Liquid) error {
	if v.Absorption == (mgl32.Vec3{}) {
		v.Absorption = mgl32.Vec3{1.5, .34, .24}
		v.Scatter = cmp.Or(v.Scatter, .5)
	}
	if v.Color == (mgl32.Vec3{}) {
		v.Color = mgl32.Vec3{.35, .55, .6}
	}
	v.Roughness = cmp.Or(v.Roughness, .06)
	if !finite(append(v.Absorption[:], v.Color[0], v.Color[1], v.Color[2], v.Scatter, v.Roughness)...) ||
		min(v.Absorption[0], v.Absorption[1], v.Absorption[2], v.Color[0], v.Color[1], v.Color[2], v.Scatter, v.Roughness) < 0 || v.Roughness > 1 {
		return fmt.Errorf("render: a liquid's look has a negative or infinite value")
	}
	return nil
}

// Step advances the liquid. Call it between frames, once for each tick.
func (l *Liquid) Step(step LiquidStep) error {
	r := l.r
	if r == nil || r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: step a liquid between frames")
	}
	if !(step.Seconds > 0 && step.Seconds <= .05) || len(step.Shapes) > maxLiquidShapes {
		return fmt.Errorf("render: a liquid's step is up to .05 s, with up to %d shapes", maxLiquidShapes)
	}
	cfg := &l.cfg
	s := cfg.Spacing
	dt := step.Seconds / float32(cfg.Substeps)
	u := gpuLiquid{Lo: cfg.Min.Vec4(s / 2), Hi: cfg.Max.Vec4(0), Grid: [4]uint32{l.cells[0], l.cells[1], l.cells[2], l.cells[0] * l.cells[1] * l.cells[2]},
		Kernel: l.kernel, Step: mgl32.Vec4{dt, cfg.Viscosity, cfg.Cohesion * .1},
		// Nothing passes through a whole cell in one substep.
		Gravity: cfg.Gravity.Vec4(l.kernel[0] / dt), Froth: mgl32.Vec4{cfg.Foam}}
	if cfg.Open {
		u.Hi[3] = 1
	}
	if f := cfg.Field; f != nil {
		u.Field, u.FieldSize = f.Min.Vec4(1/f.Cell), [4]uint32{uint32(f.Size[0]), uint32(f.Size[1]), uint32(f.Size[2])}
	}
	for i := range step.Shapes {
		g, err := liquidShapeOf(&step.Shapes[i])
		if err != nil {
			return fmt.Errorf("render: liquid shape %d: %w", i, err)
		}
		u.Shapes[i] = g
	}
	used := l.used
	if step.Reset {
		used = 0
		l.carry = l.carry[:0]
		l.seed = 0
	}
	if err := l.pour(&step, uint32(cfg.Particles)); err != nil {
		return err
	}
	fresh := uint32(len(l.added) / 32)
	used = min(uint32(cfg.Particles), used+fresh)
	u.Count = [4]uint32{used, uint32(cfg.Particles), fresh, uint32(len(step.Shapes))}
	// A liquid that was never stepped has nothing to draw. Its slots past
	// used are never read.
	l.async.begin(r)
	if err := l.write(&u, fresh, step.Reset || l.used == 0); err != nil {
		return err
	}
	l.used = used
	if used == 0 {
		l.async.used[l.async.last] = 0
		return nil
	}
	c, p := &l.cmd, &r.liquids.programs
	c.Reset()
	run := func(pipe gfx.PipelineID, groups uint32) {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(groupLiquidCompute, l.group)
		c.Dispatch(groups, 1, 1)
		c.EndPass()
	}
	per := func(items, group uint32) uint32 { return (items + group - 1) / group }
	cells, all := u.Grid[3], per(used, 64)
	if fresh > 0 {
		run(p.add, per(fresh, 64))
	}
	for range cfg.Substeps {
		run(p.clear, per(2*cells+2, 64))
		run(p.count, all)
		run(p.scan, per(cells+1, 256))
		run(p.sums, 1)
		run(p.starts, per(cells+1, 64))
		run(p.sort, all)
		run(p.live, 1)
		for range cfg.Iterations {
			run(p.press, all)
			run(p.part, all)
			run(p.keep, all)
		}
		run(p.finish, all)
	}
	if err := l.submitStep(c, used); err != nil {
		return err
	}
	r.viewCache.valid = false
	return nil
}

// write uploads what a step needs.
func (l *Liquid) write(u *gpuLiquid, fresh uint32, empty bool) error {
	r := l.r
	if l.group == 0 {
		b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "liquid.params", Size: gpuLiquidSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform, Async: l.async.dev != nil})
		if err != nil {
			return err
		}
		q := &l.buffers
		g := liquidComputeBindings{Liquid: b, Place: q[0], Speed: q[1], OldPlace: q[2], OldSpeed: q[3], Guess: q[4], Cells: q[5], Added: q[6], Field: q[7]}
		if l.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "liquid", Layout: r.liquids.programs.layout, Entries: g.entries()}); err != nil {
			r.Defer(b.Resource())
			return err
		}
		l.params = b
	}
	u.Encode(l.data[:])
	if err := l.writeStep(l.params, l.data[:]); err != nil {
		return err
	}
	if fresh > 0 {
		if err := l.writeStep(l.buffers[6], l.added); err != nil {
			return err
		}
	}
	if empty {
		return l.writeStep(l.buffers[5], make([]byte, 4)) // no live particles
	}
	return nil
}

func liquidShapeOf(s *LiquidShape) (g gpuLiquidShape, err error) {
	if !finite(s.Center[:]...) || !finite(s.End[:]...) || !finite(s.Half[:]...) || !finite(s.Velocity[:]...) || !finite(s.Spin[:]...) || !finite(s.Radius, s.Rotation.W) ||
		!finite(s.Rotation.V[:]...) || !(s.Friction >= 0 && s.Friction <= 1) || s.Radius < 0 || min(s.Half[0], s.Half[1], s.Half[2]) < 0 || s.Type > LiquidCapsule {
		return g, fmt.Errorf("a value is out of range")
	}
	g.A, g.B = s.Center.Vec4(s.Radius), s.Half.Vec4(float32(s.Type))
	if s.Type == LiquidCapsule {
		g.B = s.End.Vec4(float32(s.Type))
	}
	if s.Drain {
		g.B[3] += 4
	}
	q := s.Rotation
	if q.Len() < 1e-6 {
		q = mgl32.QuatIdent()
	}
	q = q.Normalize()
	g.X, g.Y, g.Z = q.Rotate(mgl32.Vec3{1, 0, 0}).Vec4(s.Friction), q.Rotate(mgl32.Vec3{0, 1, 0}).Vec4(0), q.Rotate(mgl32.Vec3{0, 0, 1}).Vec4(0)
	g.Drive, g.Spin = s.Velocity.Vec4(0), s.Spin.Vec4(0)
	return g, nil
}

// pour writes the particles that a step adds.
func (l *Liquid) pour(step *LiquidStep, most uint32) error {
	l.added = l.added[:0]
	s := l.cfg.Spacing
	add := func(p, v mgl32.Vec3) bool {
		if uint32(len(l.added)/32) >= most {
			return false
		}
		// A regular grid would fall as one.
		l.seed++
		for i := range p {
			h := (l.seed*3 + uint32(i)) * 0x9e3779b1
			h = (h ^ h>>15) * 0x85ebca6b
			p[i] += (float32(h>>16)/65536 - .5) * .1 * s
		}
		for _, x := range [8]float32{p[0], p[1], p[2], 0, v[0], v[1], v[2], 0} {
			l.added = binary.LittleEndian.AppendUint32(l.added, math.Float32bits(x))
		}
		return true
	}
	for i := range step.Blocks {
		b := &step.Blocks[i]
		if !finite(b.Min[:]...) || !finite(b.Max[:]...) || !finite(b.Velocity[:]...) {
			return fmt.Errorf("render: invalid liquid block %d", i)
		}
		lo, hi := b.Min, b.Max
		for a := range lo {
			lo[a], hi[a] = max(lo[a], l.cfg.Min[a])+s/2, min(hi[a], l.cfg.Max[a])
		}
	fill:
		for y := lo[1]; y < hi[1]; y += s {
			for z := lo[2]; z < hi[2]; z += s {
				for x := lo[0]; x < hi[0]; x += s {
					if !add(mgl32.Vec3{x, y, z}, b.Velocity) {
						break fill
					}
				}
			}
		}
	}
	for len(l.carry) < len(step.Sources) {
		l.carry = append(l.carry, s)
	}
	for i := range step.Sources {
		q := &step.Sources[i]
		pace := q.Velocity.Len()
		if !(pace >= .1 && pace <= 100 && q.Radius > 0 && q.Radius <= 1000*s) || !finite(q.Position[:]...) {
			return fmt.Errorf("render: invalid liquid source %d", i)
		}
		way := q.Velocity.Mul(1 / pace)
		side := way.Cross(mgl32.Vec3{0, 1, 0})
		if side.Len() < .1 {
			side = way.Cross(mgl32.Vec3{1, 0, 0})
		}
		side = side.Normalize()
		up := side.Cross(way)
		l.carry[i] += pace * step.Seconds
		for ; l.carry[i] >= s; l.carry[i] -= s {
			at := q.Position.Add(way.Mul(l.carry[i] - s))
			n := int(q.Radius / s)
			for a := -n; a <= n; a++ {
				for b := -n; b <= n; b++ {
					if float32(a*a+b*b)*s*s <= q.Radius*q.Radius {
						add(at.Add(side.Mul(float32(a)*s)).Add(up.Mul(float32(b)*s)), q.Velocity)
					}
				}
			}
		}
	}
	return nil
}

// Append draws the liquid in this frame.
func (l *Liquid) Append(p *gfx.FramePacket) {
	if l.r == nil || l.used == 0 {
		return
	}
	v := l.cfg.Look
	v.Liquid = l.id
	p.Liquids = append(p.Liquids, v)
}

// Close releases the liquid. A packet must not show it afterwards.
func (l *Liquid) Close() error {
	r := l.r
	if r == nil || r.closed {
		return nil
	}
	r.liquids.liquids.Remove(liquidHandle(l.id))
	r.liquids.bytes -= l.size
	l.drop(r)
	r.viewCache.valid = false
	return nil
}

func (l *Liquid) drop(r *Renderer) {
	l.r = nil
	l.async.drop(r)
	r.Defer(l.group.Resource())
	r.Defer(l.lookGroup.Resource())
	for _, b := range append(l.buffers[:], l.look, l.params) {
		r.Defer(b.Resource())
	}
}

// liquidItem is a liquid of the frame's packet.
type liquidItem struct {
	*Liquid
	center mgl32.Vec3
	reach  float32
}

// prepareLiquids gathers the packet's liquids.
func (r *Renderer) prepareLiquids(p *gfx.FramePacket) {
	s := &r.liquids
	s.drawn, s.late = s.drawn[:0], false
	r.stats.Liquids = gfx.LiquidStats{Bytes: s.bytes}
	for i := range p.Liquids {
		v := p.Liquids[i]
		at, ok := s.liquids.Get(liquidHandle(v.Liquid))
		s.late = s.late || ok && (*at).beside()
		if !ok || !(*at).visible() || liquidLookOf(&v) != nil {
			continue
		}
		if len(s.drawn) == gfx.MaxLiquids {
			r.stats.Liquids.Overflow++
			continue
		}
		l := *at
		c := &l.cfg
		u := gpuLiquidLook{Lo: c.Min.Vec4(0), Hi: c.Max.Vec4(0), Absorb: v.Absorption.Vec4(v.Scatter), Body: v.Color.Vec4(0),
			// The chords through all the spheres along a ray add up to more
			// than the liquid holds, as they overlap.
			Look: mgl32.Vec4{c.Spacing * liquidRadius, float32(1 / (4. / 3 * math.Pi * math.Pow(liquidRadius*1.15, 3))), v.Roughness}}
		var data [gpuLiquidLookSize]byte
		u.Encode(data[:])
		if !bytes.Equal(l.lastLook, data[:]) {
			if r.dev.WriteBuffer(l.look, 0, data[:]) != nil {
				continue
			}
			l.lastLook = append(l.lastLook[:0], data[:]...)
		}
		_, used := l.shown()
		r.stats.Liquids.Particles += int(used)
		s.drawn = append(s.drawn, liquidItem{l, c.Min.Add(c.Max).Mul(.5), c.Max.Sub(c.Min).Len()/2 + c.Spacing*2})
	}
}
