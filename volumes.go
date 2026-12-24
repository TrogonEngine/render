package render

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	plumeShader       = "trogon.volumes"
	plumeShadowShader = "trogon.volume_shadows"

	// The volumes are lit before anything is drawn, and shade the ambient
	// occlusion once it is there.
	passPlumeLight  gfx.PassOrder = 171
	passPlumeShadow gfx.PassOrder = 194

	plumeGrid     = 24 // points along a side of a volume's light grid
	plumeLitWords = plumeGrid*plumeGrid*plumeGrid*2 + 64*4
	plumeLamps    = 8
	plumeSlabs    = 8 // of a group of volumes that overlap

	defaultVolumeMemory = 256 << 20
	firstPlumePool      = 16 << 20
)

// plumeState draws the packet's volumes. Nothing of it exists before the
// first volume or smoke does.
type plumeState struct {
	volumes core.Arena[plumeVolume]

	pool     gfx.BufferID // bricks of all volumes
	words    uint32       // its size
	free     []plumeRange // unused parts, in order
	light    gfx.BufferID
	uniform  gfx.BufferID
	revision uint64 // of the pool's contents

	compute, pass, store gfx.BindGroupLayoutID
	group                gfx.BindGroupID
	glow, lit, grow      gfx.PipelineID
	smokes               map[*Smoke]struct{}
	programs             smokePrograms
	simulated, bytes     uint64 // GPU memory of the simulations, and of all
	drawn                []plumeItem
	unlit                bool // the light grids wait for this frame's pass
	last                 []byte
	lastRevision         uint64
	warned               bool
	uniforms             gpuPlumes
	data                 [gpuPlumesSize]byte
}

type plumeRange struct{ first, words uint32 }

type plumeVolume struct {
	at      plumeRange
	bricks  [3]uint32
	whole   uint32 // points along a side of a simulation, 0 for a sparse volume
	min     mgl32.Vec3
	max     mgl32.Vec3
	density float32 // of the highest codes
	heat    float32
	glow    float32
	soot    float32 // extinction of the highest heat by itself
}

// plumeItem is a volume of the frame with its corners in packet space.
type plumeItem struct {
	corners [8]mgl32.Vec3
	center  mgl32.Vec3
}

func volumeHandle(id gfx.VolumeID) core.Handle[plumeVolume] { return core.Handle[plumeVolume](id) }

func plumeKey() gfx.PipelineKey {
	k := fullscreenKey(plumeShader, 0, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

func plumeShadowKey() gfx.PipelineKey {
	k := fullscreenKey(plumeShadowShader, 0, aoFormat)
	k.Blend = gfx.BlendMultiply
	return k
}

func plumeVertexLayout() []gfx.VertexBufferLayout {
	return []gfx.VertexBufferLayout{{Stride: 32, Instance: true, Attributes: []gfx.VertexAttribute{
		{Format: gfx.VertexUint32x4, Location: 0}, {Format: gfx.VertexFloat32x4, Offset: 16, Location: 1}}}}
}

func (r *Renderer) volumeMemory() uint64 {
	n := cmp.Or(r.cfg.VolumeMemory, defaultVolumeMemory)
	return n - min(n, r.liquids.bytes)
}

// openPlumes makes what all volumes share, once.
func (r *Renderer) openPlumes() (err error) {
	s := &r.plumes
	if s.pool != 0 {
		return nil
	}
	if r.closed {
		return gfx.ErrClosed
	}
	l := &r.limits
	if !r.builtins || !r.dev.Caps().Backend.DesktopCompute() || l.MaxStorageBuffersPerShaderStage < 7 || l.MaxUniformBufferBindingSize < gpuPlumesSize ||
		r.cullLimit() < firstPlumePool || l.MaxComputeWorkgroupsPerDimension < 4096 || r.checkWorkgroup("volumes", 64, 1) != nil {
		return fmt.Errorf("render: volumes need desktop compute: %w", gfx.ErrUnsupported)
	}
	defer func() {
		if err != nil {
			s.close(r)
		}
	}()
	for _, l := range []struct {
		to   *gfx.BindGroupLayoutID
		desc gfx.BindGroupLayoutDesc
	}{{&s.compute, layoutPlumeCompute()}, {&s.store, layoutPlumePoolCompute()}} {
		if *l.to, err = r.dev.CreateBindGroupLayout(&l.desc); err != nil {
			return err
		}
	}
	if err = r.computePipelines("plume_light.wgsl", "volumes", []gfx.BindGroupLayoutID{s.compute}, map[string]*gfx.PipelineID{"cs_plume_glow": &s.glow, "cs_plume_light": &s.lit}); err != nil {
		return err
	}
	if err = r.computePipelines("plume_store.wgsl", "volumes", []gfx.BindGroupLayoutID{s.store}, map[string]*gfx.PipelineID{"cs_plume_grow": &s.grow}); err != nil {
		return err
	}
	if s.uniform, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "volumes", Size: gpuPlumesSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
		return err
	}
	if s.light, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "volumes.light", Size: gfx.MaxVolumes * plumeLitWords * 4, Usage: gfx.BufferStorage, Tag: gfx.MemMesh}); err != nil {
		return err
	}
	return s.resize(r, firstPlumePool/4)
}

// resize moves the pool into a larger buffer.
func (s *plumeState) resize(r *Renderer, words uint32) error {
	pool, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "volumes.pool", Size: uint64(words) * 4, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err != nil {
		return err
	}
	b := plumeComputeBindings{Plumes: s.uniform, PlumePool: pool, PlumeLight: s.light}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "volumes", Layout: s.compute, Entries: b.entries()})
	if err != nil {
		return errors.Join(err, r.dev.Release(pool.Resource()))
	}
	if s.pool != 0 {
		b := plumePoolComputeBindings{PlumeOld: s.pool, PlumeOut: pool}
		copies, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "volumes.grow", Layout: s.store, Entries: b.entries()})
		if err == nil {
			var cmd gfx.CommandList
			groups := (s.words/4 + 63) / 64
			cmd.BeginCompute()
			cmd.SetPipeline(s.grow)
			cmd.SetBindGroup(groupPlumePoolCompute, copies)
			cmd.Dispatch(min(groups, 65535), (groups+65534)/65535, 1)
			cmd.EndPass()
			r.last, err = r.dev.Submit(&cmd)
		}
		r.Defer(copies.Resource())
		if err != nil {
			return errors.Join(err, r.dev.Release(group.Resource()), r.dev.Release(pool.Resource()))
		}
	}
	r.Defer(s.pool.Resource())
	r.Defer(s.group.Resource())
	s.release(plumeRange{s.words, words - s.words})
	s.pool, s.group, s.words = pool, group, words
	return nil
}

// reserve finds room for a volume, and grows the pool up to the budget.
func (s *plumeState) reserve(r *Renderer, words uint32) (plumeRange, error) {
	words = (words + 3) &^ 3
	for {
		for i := range s.free {
			f := &s.free[i]
			if f.words >= words {
				at := plumeRange{f.first, words}
				f.first, f.words = f.first+words, f.words-words
				if f.words == 0 {
					s.free = slices.Delete(s.free, i, i+1)
				}
				return at, nil
			}
		}
		most := min(r.volumeMemory()-min(r.volumeMemory(), s.simulated), r.cullLimit(), 1<<33) / 4
		size := uint64(s.words) * 2
		for size < uint64(s.words)+uint64(words) {
			size *= 2
		}
		if size = min(size, most) &^ 3; size < uint64(s.words)+uint64(words) {
			return plumeRange{}, fmt.Errorf("render: volumes need more than Config.VolumeMemory or the device allows: %d MB", most*4>>20)
		}
		if err := s.resize(r, uint32(size)); err != nil {
			return plumeRange{}, err
		}
	}
}

func (s *plumeState) release(at plumeRange) {
	if at.words == 0 {
		return
	}
	i, _ := slices.BinarySearchFunc(s.free, at, func(a, b plumeRange) int { return cmp.Compare(a.first, b.first) })
	s.free = slices.Insert(s.free, i, at)
	if i+1 < len(s.free) && at.first+at.words == s.free[i+1].first {
		s.free[i].words += s.free[i+1].words
		s.free = slices.Delete(s.free, i+1, i+2)
	}
	if i > 0 && s.free[i-1].first+s.free[i-1].words == s.free[i].first {
		s.free[i-1].words += s.free[i].words
		s.free = slices.Delete(s.free, i, i+1)
	}
}

func (s *plumeState) close(r *Renderer) {
	for k := range s.smokes {
		k.drop(r)
	}
	for _, id := range []gfx.BufferID{s.pool, s.light, s.uniform} {
		r.Defer(id.Resource())
	}
	for _, id := range []gfx.PipelineID{s.glow, s.lit, s.grow} {
		r.Defer(id.Resource())
	}
	r.Defer(s.group.Resource())
	for _, id := range []gfx.BindGroupLayoutID{s.compute, s.store} {
		r.Defer(id.Resource())
	}
	s.programs.free(r)
	*s = plumeState{}
}

var _ gfx.Volumes = (*Renderer)(nil)

// CreateVolume implements [gfx.Volumes].
func (r *Renderer) CreateVolume(d *gfx.VolumeData) (gfx.VolumeID, error) {
	if err := d.Validate(); err != nil {
		return 0, err
	}
	if err := r.openPlumes(); err != nil {
		return 0, err
	}
	var v plumeVolume
	if err := r.fillVolume(&v, d); err != nil {
		return 0, err
	}
	return gfx.VolumeID(r.plumes.volumes.Insert(v)), nil
}

// UpdateVolume implements [gfx.Volumes].
func (r *Renderer) UpdateVolume(id gfx.VolumeID, d *gfx.VolumeData) error {
	v, ok := r.plumes.volumes.Get(volumeHandle(id))
	if !ok || v.whole != 0 {
		return fmt.Errorf("%w: volume %x", gfx.ErrInvalidHandle, uint64(id))
	}
	if err := d.Validate(); err != nil {
		return err
	}
	return r.fillVolume(v, d)
}

func (r *Renderer) fillVolume(v *plumeVolume, d *gfx.VolumeData) error {
	s := &r.plumes
	words := uint32(len(d.Index) + len(d.Points))
	at := v.at
	if at.words < words || at.words > 4*words+4096 {
		var err error
		if at, err = s.reserve(r, words); err != nil {
			return err
		}
	}
	// One write: a frame never shows the index of one volume with the
	// points of another.
	data := make([]byte, 0, int(words)*4)
	for _, x := range d.Index {
		data = binary.LittleEndian.AppendUint32(data, x)
	}
	for _, x := range d.Points {
		data = binary.LittleEndian.AppendUint32(data, x)
	}
	if err := r.dev.WriteBuffer(s.pool, uint64(at.first)*4, data); err != nil {
		if at != v.at {
			s.release(at)
		}
		return err
	}
	if at != v.at {
		s.release(v.at)
	}
	*v = plumeVolume{at: at, bricks: d.Bricks, min: d.Min, max: d.Max, density: d.Density, heat: d.Temperature, glow: d.Emission}
	s.revision++
	r.viewCache.valid = false
	return nil
}

// DestroyVolume implements [gfx.Volumes].
func (r *Renderer) DestroyVolume(id gfx.VolumeID) error {
	v, ok := r.plumes.volumes.Get(volumeHandle(id))
	if !ok {
		return fmt.Errorf("%w: volume %x", gfx.ErrInvalidHandle, uint64(id))
	}
	r.plumes.release(v.at)
	r.plumes.volumes.Remove(volumeHandle(id))
	r.viewCache.valid = false
	return nil
}

func checkLook(v *gfx.Volume) error {
	if !finite(v.Density, v.Anisotropy, v.Kelvin, v.Glow) || !finite(v.Albedo[:]...) || !finite(v.Emission[:]...) ||
		min(v.Density, v.Kelvin, v.Glow, v.Albedo[0], v.Albedo[1], v.Albedo[2], v.Emission[0], v.Emission[1], v.Emission[2]) < 0 {
		return errors.New("render: a volume's look has a negative or infinite value")
	}
	return nil
}

// preparePlumes gathers the packet's volumes, before the views are filled.
func (r *Renderer) preparePlumes(p *gfx.FramePacket) error {
	s := &r.plumes
	s.drawn = s.drawn[:0]
	s.unlit = false
	r.stats.Volumes = gfx.VolumeStats{}
	if s.pool == 0 {
		return nil
	}
	r.stats.Volumes.Bytes = uint64(s.words)*4 + s.simulated
	if len(p.Volumes) == 0 {
		return nil
	}
	u := &s.uniforms
	*u = gpuPlumes{}
	for i := range p.Volumes {
		in := &p.Volumes[i]
		v, ok := s.volumes.Get(volumeHandle(in.Volume))
		if !ok || !(v.max[0] > v.min[0]) {
			continue
		}
		if len(s.drawn) == gfx.MaxVolumes {
			r.stats.Volumes.Overflow++
			continue
		}
		if err := checkLook(in); err != nil || !finite(in.Transform[:]...) || mgl32.Abs(in.Transform.Det()) < 1e-12 {
			if !s.warned {
				s.warned = true
				r.log.Warn("render: a volume with an invalid look or transform is not drawn", "volume", in.Volume)
			}
			continue
		}
		k := len(s.drawn)
		cells := mgl32.Vec3{float32(v.bricks[0]), float32(v.bricks[1]), float32(v.bricks[2])}.Mul(gfx.VolumeBrick)
		if v.whole > 0 {
			side := float32(v.whole - 1)
			cells = mgl32.Vec3{side, side, side}
		}
		size := v.max.Sub(v.min)
		step := mgl32.Vec3{size[0] / cells[0], size[1] / cells[1], size[2] / cells[2]}
		to := in.Transform.Mul4(mgl32.Translate3D(v.min[0], v.min[1], v.min[2])).Mul4(mgl32.Scale3D(step[0], step[1], step[2]))
		from := to.Inv()
		small, large := float32(math.MaxFloat32), float32(0)
		for a := range 3 {
			l := to.Col(a).Vec3().Len()
			small, large = min(small, l), max(large, l)
		}
		density := cmp.Or(in.Density, 1) * v.density
		albedo := in.Albedo
		if albedo == (mgl32.Vec3{}) {
			albedo = mgl32.Vec3{.8, .8, .8}
		}
		index := v.bricks[0] * v.bricks[1] * v.bricks[2]
		e := &u.Items[k]
		for a := range 3 {
			e.FromPacket[a], e.ToPacket[a] = from.Row(a), to.Row(a)
		}
		e.Bricks = [4]uint32{v.bricks[0], v.bricks[1], v.bricks[2], v.whole}
		e.Place = [4]uint32{v.at.first, v.at.first + index, uint32(gfx.MaxVolumes*64*4 + k*(plumeLitWords-64*4)), uint32(k * 64 * 4)}
		e.Lattice = cells.Vec4(small)
		e.Albedo = mgl32.Vec4{min(albedo[0], 1), min(albedo[1], 1), min(albedo[2], 1), min(max(in.Anisotropy, -.9), .9)}
		e.Emission = in.Emission.Mul(v.glow).Vec4(in.Glow)
		e.Range = mgl32.Vec4{density, in.Kelvin * v.heat, v.soot, large}
		item := plumeItem{center: mgl32.TransformCoordinate(cells.Mul(.5), to)}
		for c := range item.corners {
			q := mgl32.Vec3{cells[0] * float32(c&1), cells[1] * float32(c>>1&1), cells[2] * float32(c>>2)}
			item.corners[c] = mgl32.TransformCoordinate(q, to)
		}
		s.drawn = append(s.drawn, item)
	}
	if len(s.drawn) == 0 {
		return nil
	}
	u.Count = [4]uint32{uint32(len(s.drawn)), 0, plumeGrid}
	if sun := p.Sun.Color.Len(); sun > 0 && p.Sun.Direction.Len() > 0 {
		u.Sun = p.Sun.Direction.Normalize().Mul(-1).Vec4(1)
	}
	s.pickLamps(p)
	u.Encode(s.data[:])
	if s.lastRevision == s.revision && slices.Equal(s.last, s.data[:]) {
		return nil // the light grids still hold
	}
	if err := r.dev.WriteBuffer(s.uniform, 0, s.data[:]); err != nil {
		return err
	}
	s.last, s.lastRevision, s.unlit = append(s.last[:0], s.data[:]...), s.revision, true
	return nil
}

// pickLamps takes the local lights that are strongest at the volumes.
func (s *plumeState) pickLamps(p *gfx.FramePacket) {
	type pick struct {
		i     int
		score float32
	}
	var picks []pick
	for i := range p.Lights {
		l := &p.Lights[i]
		reach := effectiveRange(l)
		if isArea(l) || !(reach > 0) || !(l.Intensity > 0) {
			continue
		}
		var score float32
		for k := range s.drawn {
			lo, hi := s.drawn[k].bounds()
			var d2 float32
			for a := range 3 {
				d := max(lo[a]-l.Position[a], l.Position[a]-hi[a], 0)
				d2 += d * d
			}
			if d2 < reach*reach {
				score = max(score, max(l.Color[0], l.Color[1], l.Color[2])*l.Intensity/(1+d2))
			}
		}
		if score > 0 {
			picks = append(picks, pick{i, score})
		}
	}
	slices.SortStableFunc(picks, func(a, b pick) int { return cmp.Compare(b.score, a.score) })
	picks = picks[:min(len(picks), plumeLamps)]
	for k, at := range picks {
		l := &p.Lights[at.i]
		var g gpuLight
		encodeLight(&g, l, 0)
		e := &s.uniforms.Lamps[k]
		e.Position = g.PositionRange
		e.Direction, e.Color = mgl32.Vec4{0, 0, 0, -2}, l.Color.Mul(l.Intensity).Vec4(0)
		if g.DirectionType[3] > .5 {
			e.Direction, e.Color[3] = g.DirectionType.Vec3().Vec4(g.Cone[0]), g.Cone[1]
		}
	}
	s.uniforms.Count[1] = uint32(len(picks))
}

func (p *plumeItem) bounds() (lo, hi mgl32.Vec3) {
	lo, hi = p.corners[0], p.corners[0]
	for _, c := range p.corners[1:] {
		for a := range 3 {
			lo[a], hi[a] = min(lo[a], c[a]), max(hi[a], c[a])
		}
	}
	return lo, hi
}

type plumeLightPass struct{ r *Renderer }

func (plumeLightPass) Name() string     { return "volume-light" }
func (plumeLightPass) OwnTargets() bool { return true }

func (p plumeLightPass) Encode(ctx *gfx.PassContext) error {
	s := &p.r.plumes
	if !s.unlit {
		return nil
	}
	s.unlit = false // the other views find it done
	c, n := ctx.Cmds, uint32(len(s.drawn))
	for _, d := range []struct {
		pipe gfx.PipelineID
		x, y uint32
	}{{s.glow, n, 1}, {s.lit, (plumeGrid*plumeGrid*plumeGrid + 63) / 64, n}} {
		c.BeginCompute()
		c.SetPipeline(d.pipe)
		c.SetBindGroup(groupPlumeCompute, s.group)
		c.Dispatch(d.x, d.y, 1)
		c.EndPass()
	}
	return nil
}

// plumeTargets are what volumes need in each view.
type plumeTargets struct {
	mask        uint32 // of the volumes the view may see
	group       gfx.BindGroupID
	pool, slabs gfx.BufferID
	depth       gfx.TextureID
	draws       []plumeSlab
	shade       bool
}

// plumeSlab is a part of a group of overlapping volumes, between two
// distances along the view.
type plumeSlab struct {
	near, far float32
	mask      uint32
	rect      mgl32.Vec4 // in clip space
}

func (g *plumeTargets) free(r *Renderer) {
	r.Defer(g.group.Resource())
	r.Defer(g.slabs.Resource())
	*g = plumeTargets{}
}

// bind makes the view's bind group again when the pool or the depth changed.
func (g *plumeTargets) bind(r *Renderer, t *viewTargets) error {
	s := &r.plumes
	if g.group != 0 && g.pool == s.pool && g.depth == t.depth {
		return nil
	}
	b := plumePassBindings{Plumes: s.uniform, PlumePool: s.pool, PlumeLight: s.light, PlumeScene: t.depth}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "volumes.view", Layout: r.lay.plumePass, Entries: b.entries()})
	if err != nil {
		return err
	}
	r.Defer(g.group.Resource())
	g.group, g.pool, g.depth = group, s.pool, t.depth
	return nil
}

// shadePlumes finds the volumes of a view and turns its ambient occlusion on
// for their shadows.
func (r *Renderer) shadePlumes(v *gfx.View, t *viewTargets) {
	g := &t.plumes
	g.draws, g.mask, g.shade = g.draws[:0], 0, false
	s := &r.plumes
	if len(s.drawn) == 0 {
		return
	}
	vp := clippedProj(v).Mul4(v.View)
	for i := range s.drawn {
		item := &s.drawn[i]
		// A mirror's view starts at its glass.
		if v.Clip != (mgl32.Vec4{}) && v.Clip.Dot(item.center.Vec4(1)) < 0 {
			continue
		}
		d := plumeSlab{near: math.MaxFloat32, mask: 1 << i, rect: mgl32.Vec4{1, 1, -1, -1}}
		for _, c := range item.corners {
			away := -v.View.Mul4x1(c.Vec4(1))[2]
			d.near, d.far = min(d.near, away), max(d.far, away)
			if q := vp.Mul4x1(c.Vec4(1)); q[3] > 1e-3 {
				x, y := q[0]/q[3], q[1]/q[3]
				d.rect = mgl32.Vec4{min(d.rect[0], x), min(d.rect[1], y), max(d.rect[2], x), max(d.rect[3], y)}
			} else {
				d.rect = mgl32.Vec4{-1, -1, 1, 1} // around the camera
			}
		}
		d.near = max(d.near, 0)
		for a := range 2 {
			d.rect[a], d.rect[a+2] = max(d.rect[a], -1), min(d.rect[a+2], 1)
		}
		if d.far <= 0 || d.rect[0] >= d.rect[2] || d.rect[1] >= d.rect[3] {
			continue
		}
		g.mask |= d.mask
		g.draws = append(g.draws, d)
	}
	r.stats.Volumes.Drawn += len(g.draws)
	// Volumes that overlap in the picture and in depth are marched together.
	for merged := true; merged; {
		merged = false
		for i := 0; i < len(g.draws); i++ {
			for j := i + 1; j < len(g.draws); j++ {
				a, b := &g.draws[i], g.draws[j]
				if a.near > b.far || b.near > a.far || a.rect[0] > b.rect[2] || b.rect[0] > a.rect[2] || a.rect[1] > b.rect[3] || b.rect[1] > a.rect[3] {
					continue
				}
				a.near, a.far, a.mask = min(a.near, b.near), max(a.far, b.far), a.mask|b.mask
				a.rect = mgl32.Vec4{min(a.rect[0], b.rect[0]), min(a.rect[1], b.rect[1]), max(a.rect[2], b.rect[2]), max(a.rect[3], b.rect[3])}
				g.draws = slices.Delete(g.draws, j, j+1)
				merged = true
				j--
			}
		}
	}
	// A shadow can fall into the view from a volume outside it.
	g.shade, t.aoOn = true, true
	r.frame.Env[3] = 1
}

type plumeShadowPass struct{ r *Renderer }

func (plumeShadowPass) Name() string     { return "volume-shadows" }
func (plumeShadowPass) OwnTargets() bool { return true }

func (p plumeShadowPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.plumes.shade {
		return nil
	}
	pipe, ok, failed := r.optional(plumeShadowKey())
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	if err := t.plumes.bind(r, t); err != nil {
		return err
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "volume-shadows", Color: gfx.ColorAttachment{Target: t.ao, Load: gfx.LoadKeep}, Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.aoGroup)
	c.SetBindGroup(2, t.plumes.group)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	return nil
}

// Transparent draws of this group and below are slabs of volumes.
const plumeGroup = -1 << 30

// addPlumes puts the view's volumes among its transparent draws, in slabs
// that the surfaces inside them divide.
func (r *Renderer) addPlumes(ctx *gfx.PassContext, draws []transparentDraw) ([]transparentDraw, error) {
	g := &r.cur.plumes
	if len(g.draws) == 0 {
		return draws, nil
	}
	if _, ok, failed := r.optional(r.sceneKey(plumeKey(), false)); failed {
		return draws, errBuiltinFailed
	} else if !ok {
		return draws, nil
	}
	if err := g.bind(r, r.cur); err != nil {
		return draws, err
	}
	var data []byte
	surfaces := len(draws)
	turn := uint32(0)
	if r.temporal() {
		turn = uint32(r.stats.Frames % 32)
	}
	for i := range g.draws {
		d := g.draws[i]
		cuts := []float32{d.near}
		for _, s := range draws[:surfaces] {
			if away := -s.depth; away > d.near && away < d.far {
				cuts = append(cuts, away)
			}
		}
		slices.Sort(cuts)
		// Close surfaces share a cut, and so do some when there are many.
		least := (d.far - d.near) / 256
		kept := cuts[:1]
		for _, c := range cuts[1:] {
			if c-kept[len(kept)-1] > least {
				kept = append(kept, c)
			}
		}
		if len(kept) > plumeSlabs {
			for k := range plumeSlabs {
				kept[k] = kept[k*(len(kept)-1)/(plumeSlabs-1)]
			}
			kept = kept[:plumeSlabs]
		}
		for k, near := range kept {
			far := d.far
			if k+1 < len(kept) {
				far = kept[k+1]
			}
			slot := len(data) / 32
			for _, x := range [4]uint32{math.Float32bits(near), math.Float32bits(far), d.mask, turn} {
				data = binary.LittleEndian.AppendUint32(data, x)
			}
			for _, x := range d.rect {
				data = binary.LittleEndian.AppendUint32(data, math.Float32bits(x))
			}
			// A surface at the near side of the slab comes after it.
			draws = append(draws, transparentDraw{depth: -near, packet: -1, group: plumeGroup - slot})
		}
	}
	if g.slabs == 0 {
		var err error
		if g.slabs, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "volumes.slabs", Size: gfx.MaxVolumes * plumeSlabs * 32, Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance}); err != nil {
			return draws[:surfaces], err
		}
	}
	return draws, r.dev.WriteBuffer(g.slabs, 0, data)
}

func (r *Renderer) drawPlume(ctx *gfx.PassContext, slot int) error {
	pipe, ok, failed := r.optional(r.sceneKey(plumeKey(), false))
	if failed || !ok {
		return errBuiltinFailed
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "volumes"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, r.cur.litGroup)
	c.SetBindGroup(2, r.cur.plumes.group)
	c.SetVertexBuffer(0, r.cur.plumes.slabs, uint64(slot)*32)
	c.Draw(6, 1, 0, 0)
	c.EndPass()
	return nil
}
