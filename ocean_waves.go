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

const (
	seaShader      = "trogon.ocean.sea"
	seaAtlasWidth  = 258 * seaCascades * 2 // as SEA_ATLAS
	seaAtlasHeight = 388
	seaChain       = seaSize * seaSize * 4 / 3 &^ 63 // as SEA_CHAIN
	seaCells       = seaCascades * seaCapacity
)

// waterShader reports whether a program draws an ocean.
func waterShader(name string) bool { return name == oceanShader || name == seaShader }

// oceanSea raises an ocean's waves on the GPU. Its passes run in Append, in
// a submission of their own before the frame's.
type oceanSea struct {
	*Sea
	params, modes, work, foam, chain gfx.BufferID
	atlas                            gfx.TextureID
	sampler                          gfx.SamplerID
	shader                           gfx.ShaderID
	fields, draw, move               gfx.BindGroupLayoutID
	fieldGroup, drawGroup, moveGroup gfx.BindGroupID
	surfaceGroup                     gfx.BindGroupID

	rows, columns, froth, calm, maps, levels, mesh, copy gfx.PipelineID

	uniform gpuSea
	tick    int64 // of the last step of the foam
	foamy   bool  // the foam holds that step
	cmd     gfx.CommandList
	bytes   [gpuSeaSize]byte
}

// seaUnsupported says why this device cannot raise a sea, if it cannot.
func (r *Renderer) seaUnsupported(m *mesh, vertices uint64) error {
	l := &r.limits
	switch {
	case !r.dev.Caps().Backend.DesktopCompute():
		return fmt.Errorf("render: a wind sea needs desktop compute: %w", gfx.ErrUnsupported)
	case !m.storage || vertices*meshVertexStride > r.cullLimit() || seaCells*32 > r.cullLimit(),
		l.MaxTextureDimension2D < seaAtlasWidth, l.MaxStorageBuffersPerShaderStage < 4, l.MaxBindGroups < 4,
		(vertices+63)/64 > l.MaxComputeWorkgroupsPerDimension, l.MaxComputeWorkgroupsPerDimension < 1024:
		return fmt.Errorf("render: a wind sea is beyond this device's limits: %w", gfx.ErrUnsupported)
	}
	return errors.Join(r.checkWorkgroup("sea", 64, 1), r.checkWorkgroup("sea", 8, 8))
}

// registerSea adds the program that draws every wind sea: ocean.wgsl with
// its TROGON_SEA parts.
func (r *Renderer) registerSea() error {
	if r.lay.seaSurface != 0 {
		return nil
	}
	source, _ := builtinFile("ocean.wgsl")
	desc := layoutSeaSurface()
	layout, err := r.dev.CreateBindGroupLayout(&desc)
	if err != nil {
		return err
	}
	p := r.MaterialProgram(seaShader, source, "TROGON_SEA")
	p.BindGroupLayouts = append(p.BindGroupLayouts, layout)
	if err := r.RegisterShader(p); err != nil {
		return errors.Join(err, r.dev.Release(layout.Resource()))
	}
	r.lay.seaSurface = layout
	return nil
}

func (r *Renderer) newOceanSea(sea *Sea, m *mesh, side int, radius float32) (_ *oceanSea, err error) {
	if err := r.seaUnsupported(m, uint64(side)*uint64(side)); err != nil {
		return nil, err
	}
	if err := r.registerSea(); err != nil {
		return nil, err
	}
	s := &oceanSea{Sea: sea}
	defer func() {
		if err != nil {
			s.free(r)
		}
	}()
	for _, l := range []struct {
		to   *gfx.BindGroupLayoutID
		desc gfx.BindGroupLayoutDesc
	}{{&s.fields, layoutSeaCompute()}, {&s.draw, layoutSeaAtlasPass()}, {&s.move, layoutSeaMeshCompute()}} {
		if *l.to, err = r.dev.CreateBindGroupLayout(&l.desc); err != nil {
			return nil, err
		}
	}
	if err = r.computePipelines("sea_fft.wgsl", "ocean.sea", []gfx.BindGroupLayoutID{s.fields}, map[string]*gfx.PipelineID{
		"cs_sea_rows": &s.rows, "cs_sea_columns": &s.columns, "cs_sea_foam": &s.froth, "cs_sea_calm": &s.calm,
		"cs_sea_maps": &s.maps, "cs_sea_levels": &s.levels}); err != nil {
		return nil, err
	}
	if err = r.computePipelines("sea_mesh.wgsl", "ocean.sea", []gfx.BindGroupLayoutID{s.move}, map[string]*gfx.PipelineID{"cs_sea_mesh": &s.mesh}); err != nil {
		return nil, err
	}
	text, _ := builtinFile("sea_atlas.wgsl")
	src, err := expand("sea_atlas.wgsl", text, nil)
	if err != nil {
		return nil, err
	}
	if s.shader, err = createBuiltinShader(r.dev, &gfx.ShaderDesc{Label: "ocean.sea.atlas", WGSL: src.text}); err != nil {
		return nil, src.locate(err)
	}
	if s.copy, err = r.dev.CreatePipeline(&gfx.PipelineDesc{Label: "ocean.sea.atlas", Shader: s.shader, VertexEntry: "vs_main", FragmentEntry: "fs_main",
		BindGroupLayouts: []gfx.BindGroupLayoutID{s.draw}, Topology: gfx.TriangleList, Cull: gfx.CullNone, ColorFormat: hdrFormat, Blend: gfx.BlendOpaque}); err != nil {
		return nil, err
	}
	for _, b := range []struct {
		to    *gfx.BufferID
		name  string
		size  uint64
		usage gfx.BufferUsage
	}{
		{&s.params, "params", gpuSeaSize, gfx.BufferUniform | gfx.BufferCopyDst},
		{&s.modes, "modes", seaCells * 16, gfx.BufferStorage | gfx.BufferCopyDst},
		{&s.work, "fields", seaCells * 32, gfx.BufferStorage},
		{&s.foam, "foam", seaCells * 4, gfx.BufferStorage},
		{&s.chain, "maps", 2 * seaCascades * seaChain * 8, gfx.BufferStorage},
	} {
		if *b.to, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "ocean.sea." + b.name, Size: b.size, Usage: b.usage, Tag: gfx.MemMesh}); err != nil {
			return nil, err
		}
	}
	modes := make([]byte, seaCells*16)
	for i := range s.cascades {
		for j, m := range s.cascades[i].modes {
			b := modes[(i*seaCapacity+j)*16:]
			binary.LittleEndian.PutUint32(b, math.Float32bits(m.re))
			binary.LittleEndian.PutUint32(b[4:], math.Float32bits(m.im))
			binary.LittleEndian.PutUint32(b[8:], math.Float32bits(m.turns))
		}
	}
	if err = r.dev.WriteBuffer(s.modes, 0, modes); err != nil {
		return nil, err
	}
	if s.atlas, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "ocean.sea.maps", Width: seaAtlasWidth, Height: seaAtlasHeight,
		Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
		return nil, err
	}
	if s.sampler, err = r.dev.CreateSampler(&gfx.SamplerDesc{Label: "ocean.sea", Filter: gfx.FilterLinear, MipFilter: gfx.FilterNearest, Address: gfx.AddressClamp}); err != nil {
		return nil, err
	}
	for _, g := range []struct {
		to      *gfx.BindGroupID
		layout  gfx.BindGroupLayoutID
		entries []gfx.BindGroupEntry
	}{
		{&s.fieldGroup, s.fields, (&seaComputeBindings{SeaParams: s.params, SeaModes: s.modes, SeaWork: s.work, SeaFoam: s.foam, SeaChain: s.chain}).entries()},
		{&s.drawGroup, s.draw, (&seaAtlasPassBindings{SeaSource: s.chain}).entries()},
		{&s.moveGroup, s.move, (&seaMeshComputeBindings{Sea: s.params, SeaMaps: s.atlas, SeaSampler: s.sampler, SeaMesh: m.vbuf}).entries()},
		{&s.surfaceGroup, r.lay.seaSurface, (&seaSurfaceBindings{Sea: s.params, SeaMaps: s.atlas, SeaSampler: s.sampler}).entries()},
	} {
		if *g.to, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "ocean.sea", Layout: g.layout, Entries: g.entries}); err != nil {
			return nil, err
		}
	}
	s.describe(side, radius)
	return s, nil
}

// describe fills in what stays the same from frame to frame.
func (s *oceanSea) describe(side int, radius float32) {
	u := &s.uniform
	for i := range s.cascades {
		c := &s.cascades[i]
		u.Cascade[i] = mgl32.Vec4{float32(c.cos / c.length), float32(c.sin / c.length)}
		for l := range c.lost {
			u.Lost[2*i+l/4][l%4] = float32(c.lost[l])
		}
	}
	s.whitecaps()
	u.Clock[3] = s.cfg.Chop
	u.Shape = mgl32.Vec4{float32(1 / (1.4 * max(.5, s.height))), radius, 1, float32(side)}
}

// Foam remembers how hard each cascade squeezed the water, up to this many
// times its RMS, and forgets it over SeaConfig.FoamSeconds.
const seaSqueezed = 3.2

// whitecaps sets where the sum of what the cascades remember is foam, so
// that it covers the share of the sea that Monahan and O'Muircheartaigh
// measured for the wind (1980).
func (s *oceanSea) whitecaps() {
	u := &s.uniform
	cover := min(.4, 3.84e-6*math.Pow(float64(s.cfg.Wind), 3.41)*float64(s.cfg.Foam))
	var mean, variance float64
	var weight, spread [seaCascades]float64
	// The finest cascade only roughens the water, and the long waves
	// gather foam more than the short.
	for i, w := range [seaCascades - 1]float64{1.35, 1.25, .75, .5} {
		c := &s.cascades[i]
		// Fitted to simulated Gaussian waves of 0.7 to 13 turns.
		turns := math.Log(max(.5, c.pace*float64(s.cfg.FoamSeconds)))
		weight[i] = w * c.squeeze
		spread[i] = weight[i] * (.66 - .055*turns)
		mean += weight[i] * (.57 + .33*turns)
		variance += spread[i] * spread[i]
	}
	if cover < 1e-6 || variance < 1e-6 {
		u.Foam[seaCascades-1][0] = 1e9
		return
	}
	unit := math.Sqrt(variance)
	for i := range seaCascades - 1 {
		u.Foam[i] = mgl32.Vec4{0, float32(1 / (seaSqueezed * max(1e-6, s.cascades[i].squeeze))),
			float32(weight[i] * seaSqueezed / unit), float32(spread[i] * spread[i] / variance)}
	}
	u.Foam[seaCascades-1][0] = float32(mean/unit + quantile(cover))
}

// quantile is the value that a normal variable exceeds with probability p
// below one half (Abramowitz and Stegun 26.2.23).
func quantile(p float64) float64 {
	t := math.Sqrt(-2 * math.Log(p))
	return t - (2.515517+t*(.802853+t*.010328))/(1+t*(1.432788+t*(.189269+t*.001308)))
}

// raise computes the sea for a frame and moves the ocean's vertices, which
// the caller has just written at rest.
func (s *oceanSea) raise(r *Renderer, f OceanFrame, vertices uint32) error {
	u := &s.uniform
	x, z := float64(f.Center[0])+f.Origin[0], float64(f.Center[2])+f.Origin[1]
	for i := range s.cascades {
		c := &s.cascades[i]
		a, b := (c.cos*x+c.sin*z)/c.length, (c.cos*z-c.sin*x)/c.length
		u.Cascade[i][2], u.Cascade[i][3] = float32(a-math.Floor(a)), float32(b-math.Floor(b))
	}
	u.Shape[2] = seaCalm(f.Calm)
	life := float64(s.cfg.FoamSeconds) * seaTicks
	tick := int64(math.Floor(f.Seconds * seaTicks))
	u.Clock[2] = float32(1 / life)
	if s.cfg.Foam > 0 {
		window := int64(math.Ceil(life)) + 1
		from := s.tick + 1
		if !s.foamy || tick < s.tick || tick-s.tick > window {
			from = tick - window
			s.cmd.Reset()
			s.dispatch(s.calm, 1024, seaCells/65536)
			if err := s.submit(r); err != nil {
				return err
			}
		}
		for t := from; t <= tick; t++ {
			s.foamy = false // until every step is in
			if err := s.write(r, float64(t)/seaTicks); err != nil {
				return err
			}
			s.cmd.Reset()
			s.transform()
			s.dispatch(s.froth, 1024, seaCells/65536)
			if err := s.submit(r); err != nil {
				return err
			}
		}
		s.tick, s.foamy = tick, true
	}
	u.Clock[1] = float32((f.Seconds*seaTicks - float64(tick)) / life)
	if err := s.write(r, f.Seconds); err != nil {
		return err
	}
	s.cmd.Reset()
	s.transform()
	s.dispatch(s.maps, 1024, seaCells/65536)
	for side := uint32(seaSize / 2); side >= seaSize>>(seaLevels-1); side /= 2 {
		s.cmd.BeginCompute()
		s.cmd.SetPipeline(s.levels)
		s.cmd.SetBindGroup(groupSeaCompute, s.fieldGroup)
		s.cmd.Dispatch(side/8, side/8, 2*seaCascades)
		s.cmd.EndPass()
	}
	s.cmd.BeginPass(gfx.RenderPassDesc{Label: "ocean.sea.maps", Color: gfx.ColorAttachment{Target: s.atlas}, Width: seaAtlasWidth, Height: seaAtlasHeight})
	s.cmd.SetPipeline(s.copy)
	s.cmd.SetBindGroup(groupSeaAtlasPass, s.drawGroup)
	s.cmd.Draw(3, 1, 0, 0)
	s.cmd.EndPass()
	s.cmd.BeginCompute()
	s.cmd.SetPipeline(s.mesh)
	s.cmd.SetBindGroup(groupSeaMeshCompute, s.moveGroup)
	s.cmd.Dispatch((vertices+63)/64, 1, 1)
	s.cmd.EndPass()
	return s.submit(r)
}

// seaCalm is what a lull leaves of the short waves.
func seaCalm(calm float32) float32 { return 1 - .85*calm }

func (s *oceanSea) write(r *Renderer, seconds float64) error {
	s.uniform.Clock[0] = float32(seaPhase(seconds))
	s.uniform.Encode(s.bytes[:])
	return r.dev.WriteBuffer(s.params, 0, s.bytes[:])
}

func (s *oceanSea) dispatch(p gfx.PipelineID, x, y uint32) {
	s.cmd.BeginCompute()
	s.cmd.SetPipeline(p)
	s.cmd.SetBindGroup(groupSeaCompute, s.fieldGroup)
	s.cmd.Dispatch(x, y, 1)
	s.cmd.EndPass()
}

func (s *oceanSea) transform() {
	s.dispatch(s.rows, seaSize, seaCascades)
	s.dispatch(s.columns, seaSize, seaCascades)
}

func (s *oceanSea) submit(r *Renderer) error {
	idx, err := r.dev.Submit(&s.cmd)
	if err == nil {
		r.last = idx
	}
	return err
}

func (s *oceanSea) free(r *Renderer) {
	if s == nil {
		return
	}
	for _, g := range []gfx.BindGroupID{s.fieldGroup, s.drawGroup, s.moveGroup, s.surfaceGroup} {
		r.Defer(g.Resource())
	}
	for _, p := range []gfx.PipelineID{s.rows, s.columns, s.froth, s.calm, s.maps, s.levels, s.mesh, s.copy} {
		r.Defer(p.Resource())
	}
	for _, b := range []gfx.BufferID{s.params, s.modes, s.work, s.foam, s.chain} {
		r.Defer(b.Resource())
	}
	r.Defer(s.atlas.Resource())
	r.Defer(s.sampler.Resource())
	r.Defer(s.shader.Resource())
	for _, l := range []gfx.BindGroupLayoutID{s.fields, s.draw, s.move} {
		r.Defer(l.Resource())
	}
}

// Sea returns the waves that OceanConfig.Sea describes, or nil.
func (o *Ocean) Sea() *Sea {
	if o.sea == nil {
		return nil
	}
	return o.sea.Sea
}

// shift is how far the waves move the water at rest at x, z, in metres from
// the centre, where it is so deep. Troughs flatten above the bed.
func (s *oceanSea) shift(o *Ocean, x, z, depth float32) mgl32.Vec3 {
	amount := s.shoal(depth)
	amount[1] *= seaCalm(o.calm)
	d := s.at(o.seconds).sample(s.Sea, float64(x)+o.place[0], float64(z)+o.place[1], amount)
	d[1] = flattened(d[1], depth)
	return d
}

func flattened(y, depth float32) float32 {
	if y >= 0 {
		return y
	}
	limit := max(.035, depth*.77)
	return y / float32(math.Sqrt(float64(1+y*y/(limit*limit))))
}

// rest reads the depth and the level of the water at rest at x, z, in metres
// from the centre.
func (o *Ocean) rest(x, z float32) (depth, level float32, ok bool) {
	n := len(o.axis)
	if !(x >= o.axis[0] && x <= o.axis[n-1] && z >= o.axis[0] && z <= o.axis[n-1]) {
		return 0, 0, false
	}
	cell := func(p float32) (int, float32) {
		i, _ := slices.BinarySearch(o.axis, p)
		i = min(max(i, 1), n-1) - 1
		return i, (p - o.axis[i]) / (o.axis[i+1] - o.axis[i])
	}
	i, u := cell(x)
	j, v := cell(z)
	for _, c := range [4]struct {
		k int
		w float32
	}{{j*n + i, (1 - u) * (1 - v)}, {j*n + i + 1, u * (1 - v)}, {(j+1)*n + i, (1 - u) * v}, {(j+1)*n + i + 1, u * v}} {
		b := o.data[c.k*meshVertexStride:]
		depth += c.w * readStreamFloat(b[24:])
		level += c.w * readStreamFloat(b[28:])
	}
	return depth + level, level, true
}

// seaHeight is HeightAt for a wind sea, relative to the centre.
func (o *Ocean) seaHeight(x, z float32) (float32, bool) {
	if _, _, ok := o.rest(x, z); !ok {
		return 0, false
	}
	depth, level := float32(0), float32(0)
	from, y := o.sea.at(o.seconds).find(o.sea.Sea, float64(x)+o.place[0], float64(z)+o.place[1], func(px, pz float64) [2]float32 {
		if d, l, ok := o.rest(float32(px-o.place[0]), float32(pz-o.place[1])); ok {
			depth, level = d, l
		}
		amount := o.sea.shoal(depth)
		amount[1] *= seaCalm(o.calm)
		return amount
	})
	if d, l, ok := o.rest(float32(from[0]-o.place[0]), float32(from[1]-o.place[1])); ok {
		depth, level = d, l
	}
	return level + flattened(y, depth), true
}

// host moves the CPU's copy of the vertices, for traced rays and probes.
func (s *oceanSea) host(o *Ocean) {
	if o.r.autoGI.src.Meshes == nil && o.r.rt.streams[o.mesh] == nil {
		return
	}
	n := len(o.axis)
	seaRows(n, func(j int) {
		for i, x := range o.axis {
			b := o.scratch[(j*n+i)*meshVertexStride:]
			level := readStreamFloat(b[28:])
			d := s.shift(o, x, o.axis[j], readStreamFloat(b[24:])+level)
			putFloats(b, []float32{x + d[0], level + d[1], o.axis[j] + d[2]})
		}
	})
}

// Immerse is OceanFrame.Immerse with the waves of the last Append: a camera
// between crests goes under when one passes.
func (o *Ocean) Immerse(p *gfx.FramePacket, f OceanFrame, eye mgl32.Vec3) {
	level := f.Surface(eye[0], eye[2])
	if y, ok := o.HeightAt(eye[0], eye[2]); ok {
		level = y
	}
	f.immerse(p, eye, level)
}
