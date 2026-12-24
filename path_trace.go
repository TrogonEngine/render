package render

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Lighting traced per pixel (gfx.LightTracing). A raster pass stores the
// material each pixel shows at full texture detail. A compute pass then
// traces its light: only what reaches the surface straight from the sun and
// the lamps, or whole paths. Filter passes accumulate and smooth it, and a
// fullscreen pass adds it to the opaque picture, whose shaders leave that
// part of the light out. docs/path-tracing.md describes the parts.

const (
	pathResolveShader = "trogon.path_resolve"

	// The buffer's layout is in shaders/path_data.wgsl.
	pathHeaderWords   = 96
	pathLTCWords      = ltcSize * ltcSize * 3
	pathMaxLights     = 4096
	pathLightWords    = 4
	pathPixelsAt      = (pathHeaderWords + pathLTCWords + pathMaxLights*pathLightWords) * 4
	pathPixelBytes    = 30 * 4
	pathNetBytes      = 9 * 4 // of the network's own buffer
	pathDefaultFrames = 48
	pathMaxFrames     = 4096

	pathFlagFull       = 1
	pathFlagReuse      = 2
	pathFlagDispersion = 4
	pathFlagCaustics   = 8
	pathFlagMoved      = 16

	passPath        gfx.PassOrder = 192
	passPathResolve gfx.PassOrder = 205
	passPathGlass   gfx.PassOrder = 295

	pathResolveGlass uint32 = 1 // feature bit of the resolve shader
)

// pathPipelines are shared by every view.
type pathPipelines struct {
	trace        [2][2]gfx.PipelineID // portable, native: direct light, then paths
	filter       [6]gfx.PipelineID    // cs_accumulate, then the smoothing passes
	neural       [6]gfx.PipelineID    // cs_network, then its smoothing passes
	weights      gfx.BufferID         // of the network
	capture      bool                 // stop after accumulating
	passes       []gfx.PipelineID
	failed       bool
	warned       bool
	dummy, spare gfx.BufferID // stand in for the network's buffers
	lights       pathLights
	// The transparent batches with and without the glass that paths draw.
	shown, kept []batch
}

// pathTargets is a view's working memory and history.
type pathTargets struct {
	buf             gfx.BufferID
	surface         gfx.TextureID
	trace           [2]rayTraceGroup
	filter, resolve gfx.BindGroupID
	net             gfx.BufferID // what the network chose
	neural          bool
	mode            gfx.TracedLight // of this frame, off if it cannot trace
	alone           bool            // no raster material needs the ray pass
	stable          int             // frames until a still view has converged
	flip            uint32
	last, next      pathCamera
	header          [pathHeaderWords * 4]byte
	table           []byte
	light           gfx.BufferID
}

type pathCamera struct {
	pixelGICamera
	basis [9]float32 // right, up and forward to the picture's edges
	mode  gfx.LightTracing
}

// pathLights holds every light of the packet in its order, so that a
// reservoir can name one across frames, and a table to draw them by power.
type pathLights struct {
	buf         gfx.BufferID
	cap         int
	count       int
	frame       uint64
	records     []byte // as the buffer holds them
	spare       []byte
	table       []byte
	last        []gfx.Light
	sun         gfx.DirectionalLight // of the last frame
	changed     float32              // share of the light that changed since then, 0 to 1
	power, prob []float64
	small, big  []int
}

// LightTracingActive reports how the last frame traced view i's lighting.
// It is off without ray tracing, with multisampling, on a device whose
// limits are too low for the view's size, and until the pipelines are built.
func (r *Renderer) LightTracingActive(i int) gfx.TracedLight {
	if i < 0 || i >= len(r.views) || !r.views[i].rtOn {
		return gfx.TracedLightOff
	}
	return r.views[i].path.mode
}

func pathBytes(w, h uint32) uint64 { return pathPixelsAt + uint64(w)*uint64(h)*pathPixelBytes }

func (r *Renderer) checkPath(t *viewTargets, v *gfx.View) error {
	l := &r.limits
	most := min(l.MaxBufferSize, l.MaxStorageBufferBindingSize)
	switch n := pathBytes(t.bw, t.bh); {
	case r.msaa():
		return fmt.Errorf("%w: traced lighting needs a scene without multisampling", gfx.ErrUnsupported)
	case v.Proj[15] != 0:
		return fmt.Errorf("%w: traced lighting needs a perspective view", gfx.ErrUnsupported)
	case !r.dev.Caps().Backend.DesktopCompute():
		return fmt.Errorf("%w: traced lighting needs a desktop GPU backend", gfx.ErrUnsupported)
	case n > most:
		return fmt.Errorf("%w: %dx%d needs %d bytes, storage capacity %d", gfx.ErrUnsupported, t.bw, t.bh, n, most)
	case max(t.bw, t.bh)/8 >= uint32(min(l.MaxComputeWorkgroupsPerDimension, math.MaxUint32)):
		return fmt.Errorf("%w: %dx%d exceeds MaxComputeWorkgroupsPerDimension", gfx.ErrUnsupported, t.bw, t.bh)
	}
	return nil
}

func (r *Renderer) buildPath(neural bool) error {
	p := &r.path
	idx, native := 0, r.rt.native.active
	groups := []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute}
	if native {
		idx = 1
		groups = append(groups, r.rt.native.layout)
	}
	if p.trace[idx][1] == 0 {
		if err := r.checkWorkgroup("traced lighting", 8, 8); err != nil {
			return err
		}
		sh, err := r.rayProgram("path_trace.wgsl", native, true)
		if err != nil {
			return err
		}
		defer r.Defer(sh.Resource())
		for i, entry := range [...]string{"cs_direct", "cs_path"} {
			if p.trace[idx][i] != 0 {
				continue
			}
			if p.trace[idx][i], err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "path." + entry, Shader: sh,
				Entry: entry, BindGroupLayouts: groups}); err != nil {
				return err
			}
		}
	}
	if err := r.buildPathFilter(&p.filter, "path_filter.wgsl", "cs_accumulate", "cs_smooth1", "cs_smooth2", "cs_smooth4", "cs_smooth8", "cs_smooth16"); err != nil || !neural {
		return err
	}
	return r.buildPathFilter(&p.neural, "path_neural.wgsl", "cs_network", "cs_blend1", "cs_blend2", "cs_blend4", "cs_blend8", "cs_blend16")
}

func (r *Renderer) buildPathFilter(dst *[6]gfx.PipelineID, file string, entries ...string) error {
	if dst[len(dst)-1] != 0 {
		return nil
	}
	sh, err := r.rayProgram(file, false, false)
	if err != nil {
		return err
	}
	defer r.Defer(sh.Resource())
	for i, entry := range entries {
		if dst[i] != 0 {
			continue
		}
		if dst[i], err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "path." + entry, Shader: sh,
			Entry: entry, BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.path}}); err != nil {
			return err
		}
	}
	return nil
}

func (p *pathPipelines) free(r *Renderer) {
	for _, id := range slices.Concat(p.trace[0][:], p.trace[1][:], p.filter[:], p.neural[:]) {
		r.Defer(id.Resource())
	}
	r.Defer(p.dummy.Resource())
	r.Defer(p.spare.Resource())
	r.Defer(p.weights.Resource())
	r.Defer(p.lights.buf.Resource())
	*p = pathPipelines{}
}

// pathMaterial reports whether m's program has the variants that split
// traced light from the rest.
func (r *Renderer) pathMaterial(m *material) bool {
	return !m.blend && m.lit.Features&LitUnlit == 0 && (m.builtinPBR() || r.decals.surface.graphs[m.lit.Shader] != "")
}

func pathVariant(mode gfx.TracedLight) uint32 {
	if mode == gfx.TracedFull {
		return litEmissionOnly
	}
	return litNoDirect
}

// pathReady requests the material variants the view needs and reports
// whether all of them are built. Until then the raster lighting stays.
func (r *Renderer) pathReady(mode gfx.TracedLight) (ready, alone bool) {
	ready, alone = r.shapesReady(litSurfaceBuffer, pathVariant(mode))
	for _, glass := range [...]uint32{0, pathResolveGlass} {
		if _, ok, _ := r.optional(pathResolveKey(glass)); !ok {
			ready = false
		}
	}
	return ready, alone
}

// surfaceReady requests the variant that writes the surface buffer.
func (r *Renderer) surfaceReady() bool {
	ready, _ := r.shapesReady(litSurfaceBuffer)
	return ready
}

// shapesReady requests variants of every material in the frame. all tells
// whether each opaque one has them.
func (r *Renderer) shapesReady(variants ...uint32) (ready, all bool) {
	ready, all = true, true
	var last gfx.PipelineKey
	for _, b := range r.batches {
		m, msh, ok := r.batchObjects(b)
		if !ok || m.blend {
			continue
		}
		if !r.pathMaterial(m) {
			all = false
			continue
		}
		key := r.materialShape(msh, m.lit, b)
		if b.mirrored {
			key = mirrorKey(key)
		}
		if key == last {
			continue
		}
		last = key
		for _, bit := range variants {
			k := key
			k.Features |= bit
			if _, ok, _ := r.optional(k); !ok {
				ready = false
			}
		}
	}
	return ready, all
}

// preparePath makes or drops the view's working memory before its frame
// uniform is filled. A failure leaves the raster lighting.
func (r *Renderer) preparePath(p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	g := &t.path
	want := p.Environment.LightTracing
	g.mode, g.alone, g.stable = gfx.TracedLightOff, false, 0
	if want.Mode == gfx.TracedLightOff || want.Mode > gfx.TracedFull || !r.rt.on || r.path.failed {
		if g.buf != 0 {
			g.free(r)
		}
		return nil
	}
	if err := r.checkPath(t, v); err != nil {
		if !r.path.warned {
			r.path.warned = true
			r.log.Warn("render: traced lighting is off for this view", "err", err)
		}
		if g.buf != 0 {
			g.free(r)
		}
		return nil
	}
	ready, alone := r.pathReady(want.Mode)
	if !ready {
		return nil
	}
	if err := r.buildPath(want.Neural); err != nil {
		r.path.failed = true
		r.log.Error("render: traced lighting is off", "err", err)
		return nil
	}
	if err := r.path.lights.prepare(r, p); err != nil {
		return err
	}
	if g.buf != 0 && g.neural != want.Neural {
		g.free(r)
	}
	if g.buf == 0 {
		g.neural = want.Neural
		if err := r.pathTargets(t, fmt.Sprintf("view%d", i)); err != nil {
			g.free(r)
			return err
		}
	}
	g.mode, g.alone = want.Mode, alone && want.Mode == gfx.TracedFull
	g.stable = 1 + pathHistory(want)
	return nil
}

func pathHistory(c gfx.LightTracing) int {
	if c.History == 0 {
		return pathDefaultFrames
	}
	return min(int(c.History), pathMaxFrames)
}

func (r *Renderer) pathTargets(t *viewTargets, label string) error {
	g := &t.path
	var err error
	if g.surface, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".path_surface", Width: t.bw, Height: t.bh,
		Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if g.buf, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".path", Size: pathBytes(t.bw, t.bh),
		Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if err = r.dev.WriteBuffer(g.buf, pathHeaderWords*4, packedLTC()); err != nil {
		return err
	}
	for _, b := range []*gfx.BufferID{&r.path.dummy, &r.path.spare} {
		if *b != 0 {
			continue
		}
		if *b, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "path.unused", Size: 16, Usage: gfx.BufferStorage, Tag: gfx.MemOther}); err != nil {
			return err
		}
	}
	weights, net := r.path.dummy, r.path.spare
	if g.neural {
		if weights, err = r.pathWeights(); err != nil {
			return err
		}
		if g.net, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".path_net", Size: uint64(t.bw) * uint64(t.bh) * pathNetBytes,
			Usage: gfx.BufferStorage, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
		net = g.net
	}
	fb := pathComputeBindings{PathData: g.buf, PathWeights: weights, PathNet: net}
	if g.filter, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".path_filter", Layout: r.lay.path,
		Entries: fb.entries()}); err != nil {
		return err
	}
	rb := pathResolvePassBindings{PathResult: g.buf, PathSurfaceMap: g.surface}
	g.resolve, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".path_resolve", Layout: r.lay.pathResolve,
		Entries: rb.entries()})
	return err
}

// packedLTC is the area light table without its padding.
func packedLTC() []byte {
	src := ltcData()
	return src[:pathLTCWords*4]
}

func (g *pathTargets) free(r *Renderer) {
	for _, id := range []gfx.BindGroupID{g.trace[0].id, g.trace[1].id, g.filter, g.resolve} {
		r.Defer(id.Resource())
	}
	r.Defer(g.buf.Resource())
	r.Defer(g.net.Resource())
	r.Defer(g.surface.Resource())
	*g = pathTargets{}
}

// prepare encodes the packet's lights once per frame.
func (l *pathLights) prepare(r *Renderer, p *gfx.FramePacket) error {
	frame := r.stats.Frames + 1
	if l.frame == frame && l.buf != 0 {
		return nil
	}
	l.frame = frame
	n := min(len(p.Lights), pathMaxLights)
	r.stats.Lights.Overflow += len(p.Lights) - n
	records := r.encodePathLights(l.spare[:0], p.Lights[:n])
	l.power = l.power[:0]
	total := 0.0
	for i := range n {
		c := p.Lights[i].Color.Mul(p.Lights[i].Intensity)
		power := max(0, float64(.2126*c[0]+.7152*c[1]+.0722*c[2]))
		if !finite(float32(power)) {
			power = 0
		}
		l.power = append(l.power, power)
		total += power
	}
	// A quarter of the draws ignore power: a weak lamp can still be the one
	// next to the surface.
	for i := range l.power {
		even := 1 / float64(n)
		if total > 0 {
			even = .25*even + .75*l.power[i]/total
		}
		l.power[i] = even
	}
	l.table = slices.Grow(l.table[:0], n*pathLightWords*4)[:n*pathLightWords*4]
	l.alias(n)
	for i := range n {
		same := i < len(l.last) && sameLight(&l.last[i], &p.Lights[i])
		if same {
			at := l.table[i*pathLightWords*4+4:]
			binary.LittleEndian.PutUint32(at, binary.LittleEndian.Uint32(at)|1<<31)
		}
	}
	l.changed = lightChange(l.last, p.Lights[:n], &l.sun, &p.Sun)
	l.last, l.sun = append(l.last[:0], p.Lights[:n]...), p.Sun
	l.count = n
	if l.buf == 0 || l.cap < max(n, 1) {
		size := max(n, 1)
		size = min(pathMaxLights, size+size/2)
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "path.lights", Size: uint64(size * gpuLightSize),
			Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		r.Defer(l.buf.Resource())
		l.buf, l.cap, l.records = buf, size, nil
	}
	l.spare = records
	if bytes.Equal(l.records, records) {
		return nil
	}
	if err := r.dev.WriteBuffer(l.buf, 0, records); err != nil {
		l.records = nil
		return err
	}
	l.records, l.spare = records, l.records
	return nil
}

// encodePathLights writes the lights' records, at least one. Traced shadows
// need the size of the source where the raster records name a shadow map.
func (r *Renderer) encodePathLights(dst []byte, lights []gfx.Light) []byte {
	size := max(len(lights), 1) * gpuLightSize
	dst = slices.Grow(dst, size)[:size]
	clear(dst)
	for i := range lights {
		l := &lights[i]
		radius := float32(-1) // no shadow
		if l.Shadows && !r.opts.noShadows {
			radius = max(0, l.Radius)
			if l.Radius == 0 && !isArea(l) {
				radius = gfx.DefaultLightRadius
			}
		}
		var g gpuLight
		encodeLight(&g, l, radius)
		g.Encode(dst[i*gpuLightSize:])
	}
	return dst
}

// sceneLights is a buffer of all lights for a reference capture.
func (r *Renderer) sceneLights(lights []gfx.Light) (gfx.BufferID, error) {
	data := r.encodePathLights(nil, lights)
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "reference.lights", Size: uint64(len(data)),
		Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return 0, err
	}
	if err := r.dev.WriteBuffer(buf, 0, data); err != nil {
		r.Defer(buf.Resource())
		return 0, err
	}
	return buf, nil
}

// sameLight reports whether samples of a light in the last frame still
// describe it: it may move and change colour a little, but not become
// another light, as when one before it left the packet.
func sameLight(a, b *gfx.Light) bool {
	step := .1 * max(.5, b.Range)
	return a.Type == b.Type && a.Shadows == b.Shadows && a.Position.Sub(b.Position).LenSqr() < step*step && a.Range == b.Range
}

// lightChange is how much of the lamps' or the sun's light is not what it
// was. History older than a lamp switch is of little use then.
func lightChange(last, now []gfx.Light, oldSun, sun *gfx.DirectionalLight) float32 {
	share := func(gap, sum float32) float32 {
		if !(sum > 0) || !finite(gap) || !finite(sum) {
			return 0
		}
		return min(1, gap/sum)
	}
	compare := func(a, b mgl32.Vec3) (gap, most float32) {
		for i := range 3 {
			gap += float32(math.Abs(float64(a[i] - b[i])))
			most += max(a[i], b[i])
		}
		return gap, most
	}
	var gap, sum float32
	for i := range max(len(last), len(now)) {
		var a, b mgl32.Vec3
		if i < len(last) {
			a = last[i].Color.Mul(last[i].Intensity)
		}
		if i < len(now) {
			b = now[i].Color.Mul(now[i].Intensity)
		}
		g, m := compare(a, b)
		gap, sum = gap+g, sum+m
	}
	return max(share(gap, sum), share(compare(oldSun.Color, sun.Color)))
}

// alias fills the table that draws light i with probability power[i] from
// two random numbers (Vose 1991, A linear algorithm for generating random
// numbers with a given distribution).
func (l *pathLights) alias(n int) {
	l.prob = append(l.prob[:0], l.power[:n]...)
	l.small, l.big = l.small[:0], l.big[:0]
	for i := range l.prob {
		l.prob[i] *= float64(n)
		if l.prob[i] < 1 {
			l.small = append(l.small, i)
		} else {
			l.big = append(l.big, i)
		}
	}
	put := func(i int, keep float64, other int) {
		at := l.table[i*pathLightWords*4:]
		putF32(at, float32(keep))
		putU32(at[4:], uint32(other))
		putF32(at[8:], float32(l.power[i]))
		putU32(at[12:], 0)
	}
	for len(l.small) > 0 && len(l.big) > 0 {
		s, b := l.small[len(l.small)-1], l.big[len(l.big)-1]
		l.small = l.small[:len(l.small)-1]
		put(s, l.prob[s], b)
		l.prob[b] -= 1 - l.prob[s]
		if l.prob[b] < 1 {
			l.big = l.big[:len(l.big)-1]
			l.small = append(l.small, b)
		}
	}
	for _, i := range append(l.small, l.big...) {
		put(i, 2, i)
	}
}

// pathBasis are the rays through the picture's right and top edges and its
// centre with a view distance of 1, as the raster camera draws them.
func pathBasis(f *gpuFrame) (b [9]float32) {
	right, up, back := f.View.Row(0).Vec3(), f.View.Row(1).Vec3(), f.View.Row(2).Vec3()
	x, y := 1/f.Proj[0], 1/f.Proj[5]
	middle := right.Mul(f.Proj[8] * x).Add(up.Mul(f.Proj[9] * y)).Sub(back)
	for i := range 3 {
		b[i], b[3+i], b[6+i] = right[i]*x, up[i]*y, middle[i]
	}
	return b
}

// steadyViewProj is the frame's camera without the jitter of temporal
// anti-aliasing, and jittered adds this frame's to an older one. History
// found this way stays on its pixel while the camera is still. Following the
// jitter would resample it in every frame, which blurs what mirrors and glass
// show.
func (r *Renderer) steadyViewProj() mgl32.Mat4 {
	j := r.frame.TemporalJitter
	return mgl32.Translate3D(-j[0], -j[1], 0).Mul4(r.frame.ViewProj)
}

func (r *Renderer) jittered(viewProj mgl32.Mat4) mgl32.Mat4 {
	j := r.frame.TemporalJitter
	return mgl32.Translate3D(j[0], j[1], 0).Mul4(viewProj)
}

// upload writes the header for this frame, whose uniform is filled.
func (g *pathTargets) upload(r *Renderer, t *viewTargets, p *gfx.FramePacket, v *gfx.View) error {
	if g.mode == gfx.TracedLightOff {
		return nil
	}
	env := &p.Environment
	frame := r.stats.Frames + 1
	c := env.LightTracing
	g.next = pathCamera{pixelGICamera: pixelGICamera{frame: frame, viewProj: r.steadyViewProj(), view: r.frame.View, origin: v.Lens.Origin, w: t.w, h: t.h},
		basis: pathBasis(&r.frame), mode: c}
	g.flip = 1 - g.flip
	last := &g.last
	b := &g.header
	clear(b[:])
	bounces := uint32(min(c.Bounces, 8))
	if bounces == 0 {
		bounces = 3
	}
	flags := uint32(0)
	if g.mode == gfx.TracedFull {
		flags |= pathFlagFull
	}
	if !c.NoReuse {
		flags |= pathFlagReuse
	}
	if env.GlassDispersion {
		flags |= pathFlagDispersion
	}
	kept := last.frame != 0 && last.frame+1 == frame && !v.Lens.Cut &&
		last.mode.Mode == c.Mode && last.mode.NoReuse == c.NoReuse
	eye := r.frame.CameraPos.Vec3()
	put := func(at int, v ...float32) { putFloats(b[at*4:], v) }
	put(48, eye[:]...)
	put(51, g.next.basis[:]...)
	if kept {
		o := v.Lens.Origin
		offset := mgl32.Vec3{float32(o[0] - last.origin[0]), float32(o[1] - last.origin[1]), float32(o[2] - last.origin[2])}
		shift := mgl32.Translate3D(offset[0], offset[1], offset[2])
		clip, view := r.jittered(last.viewProj).Mul4(shift), last.view.Mul4(shift)
		for i := range 4 {
			row := clip.Row(i)
			put(16+4*i, row[:]...)
		}
		row := view.Row(2)
		put(32, row[:]...)
		// The eye is where the view matrix takes the origin's opposite.
		old := view.Inv().Col(3).Vec3()
		put(60, old[:]...)
		put(63, last.basis[:]...)
		if view != r.frame.View {
			flags |= pathFlagMoved
		}
	}
	// Straight light through a caster arrives as caustics instead.
	if cs := &t.caustics; cs.on && len(cs.casters) > 0 {
		flags |= pathFlagCaustics
		putU32(b[36*4:], uint32(len(cs.casters)))
		if cs.sun {
			putU32(b[37*4:], 1)
		}
		putU32(b[38*4:], uint32(len(cs.lamps)))
		for i, k := range cs.lamps {
			putU32(b[(40+i)*4:], k)
		}
		for i, k := range cs.casters {
			putU32(b[(72+i)*4:], k)
		}
	}
	result := uint32(0) // PATH_A
	if c.NoFilter {
		result = 4 // PATH_B
	}
	for i, x := range []uint32{t.w, t.h, last.w, last.h, uint32(frame), 0, g.flip, t.bw * t.bh, flags, bounces, t.bw,
		uint32(r.path.lights.count), math.Float32bits(float32(pathHistory(c))), result} {
		putU32(b[i*4:], x)
	}
	if kept {
		putU32(b[5*4:], 1)
	}
	put(15, max(orOne(env.Exposure), 1e-4))
	// Two frames' worth of history survive a complete change.
	put(14, 2/max(r.path.lights.changed, 1e-6))
	if err := r.dev.WriteBuffer(g.buf, 0, b[:]); err != nil {
		return err
	}
	if table := r.path.lights.table; !bytes.Equal(table, g.table) {
		if err := r.dev.WriteBuffer(g.buf, (pathHeaderWords+pathLTCWords)*4, table); err != nil {
			g.table = nil
			return err
		}
		g.table = append(g.table[:0], table...)
	}
	return nil
}

// finish keeps this frame as history if it reached the device complete.
func (g *pathTargets) finish(frame uint64, complete bool) {
	if g.mode != gfx.TracedLightOff && complete && g.next.frame == frame {
		g.last = g.next
	} else {
		g.last = pathCamera{}
	}
}

// pathPass draws the surface buffer, then traces and filters the light.
type pathPass struct{ r *Renderer }

func (pathPass) Name() string     { return "path" }
func (pathPass) OwnTargets() bool { return true }

func (p pathPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	g := &t.path
	if g.mode == gfx.TracedLightOff {
		return nil
	}
	if err := r.drawSurfaceBuffer(ctx, t, g.surface); err != nil {
		return err
	}
	group, err := r.traceGroup(t, &g.trace, g.surface, g.buf)
	if err != nil {
		return fmt.Errorf("render: traced lighting: %w", err)
	}
	c := ctx.Cmds
	x, y := (t.w+7)/8, (t.h+7)/8
	stages := r.path.trace[0][:]
	if r.rt.native.active {
		stages = r.path.trace[1][:]
	}
	if g.mode != gfx.TracedFull {
		stages = stages[:1]
	}
	for _, pipe := range stages {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, group)
		if r.rt.native.active {
			c.SetBindGroup(2, r.rt.native.group)
		}
		c.Dispatch(x, y, 1)
		c.EndPass()
	}
	passes := r.path.filter[:]
	if g.next.mode.NoFilter || r.path.capture {
		passes = passes[:1]
	} else if g.neural {
		passes = append(append(r.path.passes[:0], r.path.filter[0]), r.path.neural[:]...)
		r.path.passes = passes
	}
	for _, pipe := range passes {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, g.filter)
		c.Dispatch(x, y, 1)
		c.EndPass()
	}
	return nil
}

// traceGroup is a group of the ray-tracing layout. It binds the surface
// buffer where the reflections bind the last frame's picture, and the
// packet's own light list.
func (r *Renderer) traceGroup(t *viewTargets, slots *[2]rayTraceGroup, surface gfx.TextureID, out gfx.BufferID) (gfx.BindGroupID, error) {
	s, slot := &r.rt, &slots[0]
	lights := r.path.lights.buf
	if slot.id != 0 && slot.sceneGen == s.gen && slot.giGen == r.gi.gen && slot.lights == lights && slot.depth == surface {
		return slot.id, nil
	}
	probes, err := r.giBuffer()
	if err != nil {
		return 0, err
	}
	b := rtComputeBindings{CloudShadeMap: r.cloudShade(), RtPreviousHdr: surface, RtPreviousDepth: r.shared.whiteLinear, RtPreviousRefl: r.shared.whiteLinear,
		RtLights: lights, GiProbes: probes, RtCoverage: s.coverage.buffer, RtDepth: t.depth, BlasNodes: s.blasNodes, BlasTris: s.blasTris,
		TlasNodes: s.tlasNodes, RtInstances: s.instances, RtOut: out, RtIrradiance: r.shared.envSpec, RtSampler: r.shared.clampSampler}
	id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "light.trace", Layout: r.lay.rtCompute, Entries: b.entries()})
	if err != nil {
		return 0, err
	}
	r.Defer(slot.id.Resource())
	*slot = rayTraceGroup{id: id, sceneGen: s.gen, giGen: r.gi.gen, lights: lights, depth: surface}
	return id, nil
}

// drawSurfaceBuffer draws the materials of the opaque scene into target,
// over the depth of the prepass. Pixels of other materials stay empty.
func (r *Renderer) drawSurfaceBuffer(ctx *gfx.PassContext, t *viewTargets, target gfx.TextureID) error {
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "path.surface", Color: gfx.ColorAttachment{Target: target}, HasDepth: true,
		Depth: gfx.DepthAttachment{Target: t.depth, Load: gfx.LoadKeep}, Width: t.w, Height: t.h})
	defer c.EndPass()
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.litGroup)
	return r.drawOpaque(ctx, litSurfaceBuffer, true)
}

// pathResolvePass adds the traced light to the opaque picture, below
// decals, sky and fog. Its second instance puts the glass over them.
type pathResolvePass struct {
	r     *Renderer
	glass uint32
}

func (p pathResolvePass) Name() string {
	if p.glass != 0 {
		return "path-glass"
	}
	return "path-resolve"
}
func (pathResolvePass) OwnTargets() bool { return true }

func (p pathResolvePass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if t.path.mode == gfx.TracedLightOff || p.glass != 0 && (t.path.mode != gfx.TracedFull || !slices.ContainsFunc(r.blended, r.pathGlass)) {
		return nil
	}
	pipe, ok, failed := r.ready(pathResolveKey(p.glass))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "path.resolve"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.path.resolve)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	return nil
}

func pathResolveKey(features uint32) gfx.PipelineKey {
	k := fullscreenKey(pathResolveShader, features, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

// hidePathGlass takes glass out of the transparent batches while paths draw
// it, and reports whether there was any. showPathGlass brings it back.
func (r *Renderer) hidePathGlass() bool {
	if !slices.ContainsFunc(r.blended, r.pathGlass) {
		return false
	}
	r.path.shown = r.blended
	r.path.kept = r.path.kept[:0]
	for _, b := range r.blended {
		if !r.pathGlass(b) {
			r.path.kept = append(r.path.kept, b)
		}
	}
	r.blended = r.path.kept
	return true
}

func (r *Renderer) pathGlass(b batch) bool {
	m, ok := r.material(b.material)
	return ok && m.glass != nil
}

func (r *Renderer) showPathGlass() { r.blended, r.path.shown = r.path.shown, nil }
