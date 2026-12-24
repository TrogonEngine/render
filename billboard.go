package render

import (
	"cmp"
	"errors"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// quadShader draws billboards without a shader of their own; the program of
// a particle shader is named particlePrefix and its name.
const (
	quadShader     = "god3.billboard"
	particlePrefix = "god3.particle/"
)

// quadLit is the feature bit of particles that take the scene's light.
const quadLit uint32 = 1

func quadKey() gfx.PipelineKey { return particleKey(quadShader, false, gfx.ParticleAlpha) }

func particleKey(program string, lit bool, blend gfx.ParticleBlend) gfx.PipelineKey {
	k := gfx.PipelineKey{Shader: program, Topology: gfx.TriangleList, Cull: gfx.CullNone, Blend: gfx.BlendAlpha, Depth: gfx.ReverseZDepth(false), ColorFormat: hdrFormat}
	if lit {
		k.Features = quadLit
	}
	switch blend {
	case gfx.ParticleAdditive:
		k.Blend = gfx.BlendAdditive
	case gfx.ParticlePremultiplied:
		k.Blend = gfx.BlendPremultiplied
	}
	return k
}

// particleKeys are a particle program's pipelines in the current setting:
// unlit and lit, by blend.
func (r *Renderer) particleKeys(program string) [6]gfx.PipelineKey {
	var keys [6]gfx.PipelineKey
	for i := range keys {
		keys[i] = r.sceneKey(particleKey(program, i&1 != 0, gfx.ParticleBlend(i/2)), false)
	}
	return keys
}

func quadLayout() []gfx.VertexBufferLayout {
	return []gfx.VertexBufferLayout{{Stride: instanceStride, Instance: true, Attributes: []gfx.VertexAttribute{
		{Format: gfx.VertexFloat32x3, Location: 0},
		{Format: gfx.VertexFloat32x2, Offset: 12, Location: 1},
		{Format: gfx.VertexFloat32x4, Offset: 20, Location: 2},
		{Format: gfx.VertexFloat32x3, Offset: 36, Location: 3},
		{Format: gfx.VertexFloat32x3, Offset: 48, Location: 4},
		{Format: gfx.VertexFloat32x4, Offset: 60, Location: 5},
		{Format: gfx.VertexFloat32x3, Offset: 76, Location: 6},
		{Format: gfx.VertexFloat32, Offset: 88, Location: 7},
		{Format: gfx.VertexUint32, Offset: 92, Location: 8},
		{Format: gfx.VertexUint32, Offset: 96, Location: 9},
	}}}
}

// particleProgram is the program of a particle shader: its surface function
// first, so that errors keep the author's line numbers.
func (r *Renderer) particleProgram(name, surface string) *gfx.ShaderProgram {
	return &gfx.ShaderProgram{
		Name: name, WGSL: surface + "\n#include \"particle_3d.wgsl\"\n", Features: []string{"LIT"},
		VertexEntry: "vs_main", FragmentEntry: "fs_main",
		BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.litPass, r.lay.particleLook, r.lay.particleScene},
		VertexLayouts:    [][]gfx.VertexBufferLayout{quadLayout()},
	}
}

var _ gfx.ParticleShaders = (*Renderer)(nil)

// AddParticleShader implements [gfx.ParticleShaders]. It builds the lit and
// unlit pipelines before it returns and the additive ones in the background.
func (r *Renderer) AddParticleShader(name, wgsl string) error {
	if name == "" {
		return errors.New("render: particle shader has no name")
	}
	if r.inFrame {
		return errors.New("render: AddParticleShader inside a frame")
	}
	program := r.particleProgram(particlePrefix+name, wgsl)
	var err error
	if r.cache.has(program.Name) {
		err = r.ReloadShader(program.Name, program.WGSL)
	} else {
		err = r.cache.register(program)
	}
	if err != nil {
		return err
	}
	keys := r.particleKeys(program.Name)
	if err := r.cache.Prewarm(keys[0], keys[1]); err != nil {
		return err
	}
	r.cache.Request(keys[2:]...)
	if r.anyMSAA() && !r.msaa() {
		for _, k := range keys {
			r.cache.Request(multisampled(k, false))
		}
	}
	if r.particles == nil {
		r.particles = make(map[gfx.ParticleShader]string)
	}
	r.particles[gfx.ParticleShaderOf(name)] = program.Name
	return nil
}

// quadRun is a range of a view's sorted billboards that draw with one
// pipeline and one texture.
type quadRun struct {
	key         gfx.PipelineKey
	look        gfx.BindGroupID // the texture's group, particle_look.wgsl
	view        int
	first, size uint32
}

// lookOf returns a billboard's look; an index outside the packet's looks is
// the zero look.
func lookOf(p *gfx.FramePacket, q *gfx.Billboard) (look gfx.ParticleLook) {
	if q.Look > 0 && int(q.Look) <= len(p.Looks) {
		look = p.Looks[q.Look-1]
	}
	return look
}

// lookKey is the pipeline key of a look. A particle shader that was never
// added, or whose first text does not compile, draws as the built-in disc.
func (r *Renderer) lookKey(l *gfx.ParticleLook) gfx.PipelineKey {
	program := quadShader
	if p, ok := r.particles[l.Shader]; ok {
		program = p
	}
	return r.sceneKey(particleKey(program, l.Light > 0, l.Blend), false)
}

// PrewarmParticleLooks builds the billboard pipelines used by these looks
// at the current graphics settings. Call after registering particle shaders
// to avoid compiling the lit or additive variants on their first frame.
func (r *Renderer) PrewarmParticleLooks(looks ...gfx.ParticleLook) error {
	if r.closed {
		return gfx.ErrClosed
	}
	keys := make([]gfx.PipelineKey, 0, len(looks))
	for i := range looks {
		key := r.lookKey(&looks[i])
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return r.cache.Prewarm(keys...)
}

func unorm8(v float32) uint32 { return uint32(min(max(v, 0), 1)*255 + .5) }

type quadLayer struct {
	index int
	z     float32
	layer int32
}

type quadDepth struct {
	index     int
	layer     int32
	emitter   uint32
	center, z float32
}

func compareQuads(a, b quadDepth) int {
	// The camera looks down -Z. Sort emitters first, then their particles.
	return cmp.Or(cmp.Compare(a.layer, b.layer), cmp.Compare(a.center, b.center), cmp.Compare(a.emitter, b.emitter), cmp.Compare(a.z, b.z), cmp.Compare(a.index, b.index))
}

// Measure the particle_3d.wgsl vertex offsets in eye space. A spinning
// sprite has a fixed diagonal. A card can be angled and a streak's side
// vector can fall back to +X, so use the sum of their axis lengths.
func quadRadius(q *gfx.Billboard, view *mgl32.Mat4) float32 {
	if q.GaussianDepth > 0 {
		return 3 * max(q.HalfSize[0], q.HalfSize[1], q.GaussianDepth)
	}
	if q.Right.LenSqr() == 0 && q.Up.LenSqr() == 0 {
		return q.HalfSize.Len()
	}
	x := float32(math.Abs(float64(q.HalfSize[0])))
	y := float32(math.Abs(float64(q.HalfSize[1])))
	if q.Right.LenSqr() > 0 {
		x *= view.Mul4x1(q.Right.Vec4(0)).Vec3().Len()
	}
	return x + y*view.Mul4x1(q.Up.Vec4(0)).Vec3().Len()
}

// Previous output dimensions bound temporal jitter. A first frame or
// a resized target uses an unjittered projection.
func (r *Renderer) quadCamera(j int, v *gfx.View) instanceCamera {
	if !r.builtins || r.cfg.NoInstanceCulling {
		return instanceCamera{}
	}
	proj := clippedProj(v)
	if r.temporal() && j < len(r.views) {
		t := &r.views[j]
		if t.nativeW > 0 && t.nativeH > 0 {
			x, y := float32(t.nativeW), float32(t.nativeH)
			proj = mgl32.Scale3D(x/(x+1), y/(y+1), 1).Mul4(proj)
		}
	}
	return cameraFrustum(proj, false)
}

// Pack visible particles contiguously after the meshes. Runs use offsets
// relative to the start of this shared particle stream across all views.
func (r *Renderer) packQuads(p *gfx.FramePacket, uploads *instanceUploads, oldValid int) int {
	n := len(p.Billboards)
	r.quadRuns = r.quadRuns[:0]
	r.quadLayers = r.quadLayers[:0]
	layers := false
	for _, b := range r.batches {
		if mat, ok := r.material(b.material); ok && mat.blend && !b.shadowOnly {
			layers = true
			break
		}
	}
	r.quadOrder = slices.Grow(r.quadOrder[:0], n)
	r.looks.prepare(r, p)
	count := 0
	var record [instanceStride]byte
	for j := range p.Views {
		v := &p.Views[j]
		camera := r.quadCamera(j, v)
		z := v.View.Row(2)
		eye := v.View.Inv().Col(3).Vec3()
		r.quadOrder = r.quadOrder[:0]
		for i := range p.Billboards {
			q := &p.Billboards[i]
			if lookOf(p, q).Blend == gfx.ParticleUnseen {
				continue // heat.go draws it
			}
			at := v.View.Mul4x1(q.Position.Vec4(1))
			if camera.enabled && !camera.contains(at.Vec3().Vec4(quadRadius(q, &v.View))) {
				continue
			}
			layer := q.Layer
			if layer != 0 && q.Right.Cross(q.Up).Dot(eye.Sub(q.Position)) < 0 {
				layer = -layer
			}
			r.quadOrder = append(r.quadOrder, quadDepth{i, layer, q.Emitter, z.Dot(q.Center.Vec4(1)), at[2]})
		}
		slices.SortFunc(r.quadOrder, compareQuads)
		var last, slot uint32
		var look gfx.ParticleLook
		for k, d := range r.quadOrder {
			q := &p.Billboards[d.index]
			if layers {
				r.quadLayers = append(r.quadLayers, quadLayer{d.index, d.z, d.layer})
			}
			if k == 0 || q.Look != last {
				last, look = q.Look, lookOf(p, q)
				slot = r.looks.slot(q.Look)
				group := r.looks.texture(r, &look)
				if look.Soft > 0 && slot > 0 {
					r.looks.soft[j] = true
				}
				if key := r.lookKey(&look); k == 0 || key != r.quadRuns[len(r.quadRuns)-1].key || group != r.quadRuns[len(r.quadRuns)-1].look {
					r.quadRuns = append(r.quadRuns, quadRun{key: key, look: group, view: j, first: uint32(count)})
				}
			}
			r.quadRuns[len(r.quadRuns)-1].size++
			out := record[:]
			shading := uint32(0)
			if look.Light > 0 {
				shading = unorm8(look.Light) | unorm8(look.Scatter)<<8 | unorm8(look.Round)<<16 | probeFor(p, q.Position)<<24
			}
			switch look.Blend {
			case gfx.ParticleAdditive:
				shading |= 1 << 31
			case gfx.ParticlePremultiplied:
				shading |= 1 << 30
			}
			putBillboard(out, q, look.Params, slot, shading)
			if q.GaussianDepth > 0 && q.GaussianSH.Count != 0 {
				// Each eye sees a different lobe. Keep the original packet
				// immutable, including the tint shared with motion passes.
				direction := q.Position.Sub(eye)
				if v.Proj[15] != 0 {
					direction = z.Vec3().Mul(-1)
				}
				rgb := gaussianColor(q, p.GaussianSH, direction)
				putFloats(out[20:], rgb[:])
			}
			offset := (len(r.order) + count) * instanceStride
			dst := (*[instanceStride]byte)(r.instData[offset:])
			if offset >= oldValid || *dst != record {
				*dst = record
				uploads.add(offset, offset+instanceStride)
			}
			count++
		}
	}
	return (len(r.order) + count) * instanceStride
}

type quadPass struct{ r *Renderer }

func (quadPass) OwnTargets() bool { return true }
func (quadPass) Name() string     { return "billboards" }
func (p quadPass) Encode(ctx *gfx.PassContext) error {
	n := len(ctx.Packet.Billboards)
	if n == 0 || len(p.r.transparent) > 0 || p.r.cur.mixed.consumedQuads || !slices.ContainsFunc(p.r.quadRuns, func(q quadRun) bool { return q.view == ctx.ViewIndex }) {
		return nil
	}
	t := p.r.cur
	c := ctx.Cmds
	c.BeginPass(p.r.viewPass(ctx))
	defer c.EndPass()
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, p.r.blendedGroup(t, t.litGroup))
	c.SetBindGroup(3, p.r.looks.sceneGroup(t))
	base := len(p.r.order)
	for _, run := range p.r.quadRuns {
		if run.view != ctx.ViewIndex {
			continue
		}
		if err := p.r.drawQuads(ctx, &run, base+int(run.first), run.size); err != nil {
			return err
		}
	}
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
	return nil
}

// drawQuads draws count billboards of a run from the instance first. The
// caller binds groups 0, 1 and 3.
func (r *Renderer) drawQuads(ctx *gfx.PassContext, run *quadRun, first int, count uint32) error {
	pipe, ok, failed := r.ready(run.key)
	if failed && run.key.Shader == quadShader {
		return errBuiltinFailed
	}
	if !ok {
		r.stats.SkippedDraws++
		return nil
	}
	c := ctx.Cmds
	c.SetPipeline(pipe)
	c.SetBindGroup(2, run.look)
	c.SetVertexBuffer(0, r.instBuf, uint64(first)*instanceStride)
	c.Draw(6, count, 0, 0)
	return nil
}

func putBillboard(out []byte, q *gfx.Billboard, params mgl32.Vec4, slot, shading uint32) {
	if q.GaussianDepth > 0 {
		shading |= 1 << 28
		params[0] = q.GaussianDepth
	}
	putFloats(out, q.Position[:])
	putFloats(out[12:], q.HalfSize[:])
	putFloats(out[20:], q.Color[:])
	putFloats(out[36:], q.Right[:])
	putFloats(out[48:], q.Up[:])
	putFloats(out[60:], params[:])
	putF32(out[76:], q.Age)
	putF32(out[80:], q.Seconds)
	putF32(out[84:], q.Seed)
	putF32(out[88:], q.Spin)
	putU32(out[92:], shading)
	putU32(out[96:], slot)
}
