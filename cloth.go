package render

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// ClothPin holds a vertex of the mesh to one of the frame's attachments.
type ClothPin struct {
	Vertex     uint32
	Attachment uint32 // below 32
}

// ClothDesc describes a sheet of cloth. Zero values select plain cotton. A
// mesh of even square cells, cut into triangles any way, moves best.
type ClothDesc struct {
	// Mesh is the sheet at rest, in metres. Vertices at one place act as
	// one point. A triangle fan has too many triangles at its middle.
	Mesh *gfx.MeshData
	Pins []ClothPin
	// Start places a sheet without pins. One with pins starts at the first
	// pin's attachment. The zero matrix is the identity.
	Start mgl32.Mat4

	Weight    float32 // in kg/m², 0.2 by default
	Stretch   float32 // stiffness along the threads in N/m, 4000 by default
	Shear     float32 // stiffness across them in N/m, 200 by default
	Bend      float32 // rigidity in N·m, 0.0001 by default
	Damping   float32 // share of the speed lost in a second, 0.3 by default
	Drag      float32 // of the air, 1 by default
	Thickness float32 // distance to bodies in metres, 0.01 by default
	// SelfCollision keeps the folds of the sheet apart, by three quarters
	// of a cell at least. It costs about as much again.
	SelfCollision bool

	// Steps is the number of solver steps in each tick of 1/120 s, 4 by
	// default and 16 at most. Finer meshes need more to look as stiff.
	Steps int
	// Reach is how far a sheet without pins gets from its start, in metres,
	// 4 by default. It bounds what is drawn.
	Reach float32
	// Processor solves on the CPU, as on devices without compute shaders.
	// Rays without hardware support and probes baked on the processor see
	// only such a cloth move.
	Processor bool
}

// ClothCollider is a box with rounded edges. Without a half size it is a
// sphere, and with one half size a capsule along that axis.
type ClothCollider struct {
	// ID tells one body from another when their order changes between
	// frames. Zero goes by the order.
	ID       uint64
	Position mgl32.Vec3
	Rotation mgl32.Quat // the zero value is no rotation
	Half     mgl32.Vec3
	Radius   float32
	Friction float32 // 0 is slippery, 0.5 holds a table cloth
}

// ClothCapsule returns a capsule between two points.
func ClothCapsule(a, b mgl32.Vec3, radius, friction float32) ClothCollider {
	d := b.Sub(a)
	c := ClothCollider{Position: a.Add(b).Mul(.5), Half: mgl32.Vec3{0, d.Len() / 2, 0}, Radius: radius, Friction: friction}
	if d.Len() > 0 {
		c.Rotation = mgl32.QuatBetweenVectors(mgl32.Vec3{0, 1, 0}, d)
	}
	return c
}

// ClothFrame is the world around a cloth at one time. All positions are in
// the cloth's own space, which only has to stay still: near the cloth it
// keeps the precision of a large world.
type ClothFrame struct {
	Seconds     float64      // of the simulation
	Attachments []mgl32.Mat4 // from the mesh to the cloth's space
	Colliders   []ClothCollider
	Wind        mgl32.Vec3 // metres per second
	Gust        float32    // 0 is a steady wind, 1 a stormy one
	Gravity     mgl32.Vec3 // the zero value is 9.81 m/s² down
}

const (
	clothRate    = 120 // ticks a second
	clothBacklog = 32  // solver steps in a frame at most
	clothSpeed   = 60  // metres a second
)

// Cloth is a sheet that hangs, drapes and flies. The same time gives the same
// cloth at any frame rate, apart from what bodies and pins do between two
// frames, which is taken as a straight line. Use it on the render thread
// between frames.
type Cloth struct {
	r        *Renderer
	id       gfx.MeshID
	desc     ClothDesc
	topology *clothTopology
	params   gpuClothParams
	steps    []gpuClothStep
	live     liveGeometry
	scratch  []byte
	solver   *clothSolver
	compute  *clothCompute

	started      bool
	seconds      float64
	clock        int64
	phase        [3]float64
	ids          []uint64
	attached     uint32 // attachments in use
	first        uint32 // the attachment of the first pin
	center, home mgl32.Vec3
	start        mgl32.Mat4
}

func (d *ClothDesc) defaults() error {
	for _, v := range []struct {
		at *float32
		by float32
	}{{&d.Weight, .2}, {&d.Stretch, 4000}, {&d.Shear, 200}, {&d.Bend, 1e-4}, {&d.Damping, .3}, {&d.Drag, 1}, {&d.Thickness, .01}, {&d.Reach, 4}} {
		if *v.at == 0 {
			*v.at = v.by
		}
		if !finite(*v.at) || *v.at < 0 {
			return errors.New("render: the properties of a cloth are positive")
		}
	}
	if d.Steps == 0 {
		d.Steps = 4
	}
	if d.Steps < 1 || d.Steps > 16 {
		return errors.New("render: a cloth takes 1 to 16 steps in a tick")
	}
	if d.Start == (mgl32.Mat4{}) {
		d.Start = mgl32.Ident4()
	}
	if !finite(d.Start[:]...) {
		return errors.New("render: a cloth starts at a place that is not finite")
	}
	return nil
}

// NewCloth makes a sheet of cloth. Draw Mesh with Transform after each Step
// and Close the cloth when it is no longer needed.
func (r *Renderer) NewCloth(d ClothDesc) (*Cloth, error) {
	if err := r.optionAllowed("cloth"); err != nil {
		return nil, err
	}
	m := d.Mesh
	if m == nil || m.Format > gfx.MeshPosNormalUVTangent || len(m.Vertices) == 0 || len(m.Vertices)%m.Format.Floats() != 0 || len(m.Indices)%3 != 0 ||
		len(m.Skin) != 0 || len(m.Morphs) != 0 || len(m.LODs) != 0 || len(m.Meshlets) != 0 || m.Baked != nil || !finite(m.Vertices...) {
		return nil, errors.New("render: a cloth needs a plain mesh without a skin, targets or levels of detail")
	}
	n := len(m.Vertices) / m.Format.Floats()
	for _, i := range m.Indices {
		if int(i) >= n {
			return nil, fmt.Errorf("render: a cloth with the index %d of %d vertices", i, n)
		}
	}
	if err := d.defaults(); err != nil {
		return nil, err
	}
	t, err := newClothTopology(m, &d)
	if err != nil {
		return nil, err
	}
	source := gfx.MeshData{Label: m.Label, Format: gfx.MeshPosNormalUVTangent, Indices: slices.Clone(m.Indices), Submeshes: slices.Clone(m.Submeshes)}
	b := widenVertices(m)
	source.Vertices = make([]float32, len(b)/4)
	c := &Cloth{r: r, desc: d, topology: t, start: d.Start}
	c.desc.Mesh, c.desc.Pins = nil, nil
	// The mesh is drawn about its first pin, or about its start.
	radius := t.radius*1.05 + d.Thickness
	if len(d.Pins) != 0 {
		c.home = t.particles[t.vertices[d.Pins[0].Vertex].particle].rest
	} else {
		center, _, size := meshBounds(m)
		c.home = center
		radius = size * max(1, d.Start.Col(0).Len(), d.Start.Col(1).Len(), d.Start.Col(2).Len())
	}
	if t.loose {
		radius += d.Reach
	}
	for i := range source.Vertices {
		source.Vertices[i] = readStreamFloat(b[i*4:])
		if k := i % 12; k < 3 {
			source.Vertices[i] -= c.home[k]
		}
	}
	for _, p := range d.Pins {
		c.attached, c.first = max(c.attached, p.Attachment+1), d.Pins[0].Attachment
	}
	if c.id, err = r.createMesh(&source, false); err != nil {
		return nil, err
	}
	msh, _ := r.meshes.Get(meshHandle(c.id))
	msh.cloth = c
	msh.center, msh.half, msh.radius = mgl32.Vec3{}, mgl32.Vec3{radius, radius, radius}, radius
	c.live.data = floatBytes(source.Vertices)
	if !d.Processor && msh.storage && r.dev.Caps().Backend.DesktopCompute() {
		if err := c.initCompute(msh.vbuf); err != nil {
			c.freeCompute()
			if !errors.Is(err, gfx.ErrUnsupported) {
				return nil, errors.Join(err, c.Close())
			}
		}
	}
	if c.compute == nil {
		c.solver = newClothSolver(t, c.step())
		c.scratch = slices.Clone(c.live.data)
	}
	if !r.cfg.DisableRayTracing {
		r.rt.registerStream(c.id, &source, &c.live, r)
	}
	return c, nil
}

// Mesh is the handle for FramePacket.Instances.
func (c *Cloth) Mesh() gfx.MeshID { return c.id }

// GPU reports whether compute passes solve the cloth.
func (c *Cloth) GPU() bool { return c.compute != nil }

// Transform places the mesh in the cloth's space after a Step.
func (c *Cloth) Transform() mgl32.Mat4 { return mgl32.Translate3D(c.center.Elem()) }

// Reset lays the sheet out anew at the next Step, after a jump of whatever
// holds it. Start is used without pins, as in ClothDesc.
func (c *Cloth) Reset(start mgl32.Mat4) {
	if start == (mgl32.Mat4{}) {
		start = mgl32.Ident4()
	}
	c.started, c.start = false, start
}

// step is the time of a solver step.
func (c *Cloth) step() float32 { return 1 / float32(clothRate*c.desc.Steps) }

func (c *Cloth) validate(f *ClothFrame) error {
	if !(math.Abs(f.Seconds) < 1e9) || !finite(f.Gust) || f.Gust < 0 || !finite(f.Wind[:]...) || !finite(f.Gravity[:]...) || f.Wind.Len() > 200 || f.Gravity.Len() > 1000 {
		return errors.New("render: a cloth needs a finite time, wind and gravity")
	}
	if len(f.Attachments) < int(c.attached) || len(f.Colliders) > clothBodies {
		return fmt.Errorf("render: a cloth with %d of %d attachments and %d of at most %d colliders", len(f.Attachments), c.attached, len(f.Colliders), clothBodies)
	}
	for i := range c.attached {
		if !finite(f.Attachments[i][:]...) {
			return fmt.Errorf("render: the cloth attachment %d is not finite", i)
		}
	}
	for i, b := range f.Colliders {
		if !finite(b.Position[:]...) || !finite(b.Half[:]...) || !finite(b.Rotation.W, b.Rotation.V[0], b.Rotation.V[1], b.Rotation.V[2], b.Radius, b.Friction) ||
			min(b.Half[0], b.Half[1], b.Half[2], b.Radius, b.Friction) < 0 {
			return fmt.Errorf("render: invalid cloth collider %d", i)
		}
	}
	return nil
}

// Step brings the cloth to the time of the frame. A cloth nobody sees need
// not be stepped: it stands still and costs nothing. After a pause of more
// than a quarter of a second it takes up from where it was. A time before the
// last one, or a pin that leaps by more than three metres, resets it.
func (c *Cloth) Step(f ClothFrame) error {
	if c.r == nil {
		return gfx.ErrClosed
	}
	r := c.r
	if err := errors.Join(r.optionAllowed("a cloth step"), c.validate(&f)); err != nil {
		return err
	}
	m, ok := r.meshes.Get(meshHandle(c.id))
	if !ok {
		return gfx.ErrInvalidHandle
	}
	center := c.start.Mul4x1(c.home.Vec4(1)).Vec3()
	if c.attached > 0 {
		center = f.Attachments[c.first].Mul4x1(c.home.Vec4(1)).Vec3()
		if leap := center.Sub(c.center).Len(); c.started && leap > 3 && float64(leap) > clothSpeed*(f.Seconds-c.seconds) {
			c.started = false
		}
		if !c.started {
			c.start = f.Attachments[c.first]
		}
	}
	c.started = c.started && f.Seconds >= c.seconds
	fresh := !c.started
	p := &c.params
	changed := c.body(&f, fresh)
	if !fresh && f.Seconds == c.seconds && !changed {
		return nil
	}

	now := int64(math.Floor(f.Seconds*clothRate + 1e-6))
	ticks := now - c.clock
	if fresh {
		ticks = 0
	}
	ticks = min(ticks, int64(clothBacklog/c.desc.Steps))
	c.steps = c.steps[:0]
	share := func(at float64) float32 {
		return float32(min(max((at/clothRate-c.seconds)/max(f.Seconds-c.seconds, 1e-9), 0), 1))
	}
	last := share(float64(now - ticks))
	for k := range ticks * int64(c.desc.Steps) {
		next := share(float64(now-ticks) + float64(k+1)/float64(c.desc.Steps))
		c.steps = append(c.steps, gpuClothStep{FromTime: last, ToTime: next})
		last = next
	}

	gravity := f.Gravity
	if gravity == (mgl32.Vec3{}) {
		gravity = mgl32.Vec3{0, -9.81, 0}
	}
	h := c.step()
	fold := max(c.desc.Thickness, .75*c.topology.spacing)
	p.Counts = [4]uint32{uint32(len(c.topology.particles)), uint32(len(c.topology.vertices)), uint32(len(f.Colliders)), p.Counts[3]}
	p.Gravity = gravity.Mul(h).Vec4(h)
	p.Wind = f.Wind.Vec4(1. / clothRate)
	air := .6 * c.desc.Drag / c.desc.Weight // half the density of air
	p.Air = mgl32.Vec4{1.3 * air, .06 * air, f.Gust, float32(math.Exp(float64(-c.desc.Damping * h)))}
	// The waves travel with the wind. Adding up their phases keeps them
	// whole when it turns.
	passed := min(max(f.Seconds-c.seconds, 0), 1)
	for i, w := range [3]struct {
		k mgl32.Vec3
		f float32
	}{{mgl32.Vec3{1.3, .7, 1.1}, .7}, {mgl32.Vec3{-2.9, 2.3, 3.7}, 1.9}, {mgl32.Vec3{7.1, 5.3, -6.1}, 4.3}} {
		next := c.phase[i]
		if !fresh {
			next += float64(w.k.Dot(f.Wind)+w.f) * passed
		}
		p.Phase[i], p.PhaseNow[i] = float32(c.phase[i]), float32(next)
		c.phase[i] = math.Mod(next, 2*math.Pi)
	}
	p.Anchor = center.Vec4(float32(max(f.Seconds*clothRate-float64(now), 0)))
	p.Contact = mgl32.Vec4{c.desc.Thickness, fold, clothSpeed * h, float32(c.desc.Steps)}

	if err := c.solve(fresh, m); err != nil {
		// The state may be half way: lay the sheet out anew.
		c.started = false
		return err
	}
	c.started, c.seconds, c.clock, c.center = true, f.Seconds, now, center
	c.live.publish(r, c.id, m.vbuf, false)
	return nil
}

func (c *Cloth) solve(fresh bool, m *mesh) error {
	if c.compute != nil {
		return c.dispatch(fresh)
	}
	if fresh {
		c.solver.reset(c.start)
	}
	for k := 0; k < len(c.steps); k += c.desc.Steps {
		c.solver.tick(&c.params, c.steps[k:k+c.desc.Steps], c.desc.SelfCollision)
	}
	c.solver.shape(&c.params, c.scratch)
	if err := c.r.dev.WriteBuffer(m.vbuf, 0, c.scratch); err != nil {
		return err
	}
	c.live.data, c.scratch = c.scratch, c.live.data
	return nil
}

// body records where pins and bodies were and are, and whether any moved.
func (c *Cloth) body(f *ClothFrame, fresh bool) bool {
	p := &c.params
	changed := false
	for i := range c.attached {
		h := &p.Holds[i]
		was := h.RowsNow
		for k := range 3 {
			h.RowsNow[k] = f.Attachments[i].Row(k)
		}
		if h.Rows = was; fresh {
			h.Rows = h.RowsNow
		}
		changed = changed || h.Rows != h.RowsNow
	}
	old, ids := p.Colliders, slices.Clone(c.ids)
	c.ids = c.ids[:0]
	for i, b := range f.Colliders {
		if b.Rotation == (mgl32.Quat{}) {
			b.Rotation = mgl32.QuatIdent()
		}
		q := b.Rotation.Normalize()
		s := gpuClothCollider{AtNow: b.Position.Vec4(b.Radius), TurnNow: q.V.Vec4(q.W), Half: b.Half.Vec4(b.Friction)}
		s.At, s.Turn = s.AtNow, s.TurnNow
		at := i
		if b.ID != 0 {
			at = slices.Index(ids, b.ID)
		}
		if !fresh && at >= 0 && at < len(ids) && ids[at] == b.ID {
			s.At, s.Turn = old[at].AtNow, old[at].TurnNow
			s.At[3] = b.Radius
			if s.Turn.Dot(s.TurnNow) < 0 {
				s.TurnNow = s.TurnNow.Mul(-1)
			}
		}
		p.Colliders[i] = s
		c.ids = append(c.ids, b.ID)
	}
	return changed
}

// Close releases the cloth and its mesh.
func (c *Cloth) Close() error {
	if c.r == nil {
		return nil
	}
	return c.r.DestroyMesh(c.id)
}

func (c *Cloth) free(r *Renderer) {
	if c == nil {
		return
	}
	c.freeCompute()
	*c = Cloth{}
}
