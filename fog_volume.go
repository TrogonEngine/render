package render

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/airlight"
)

// Fog volumes fill a grid of cells in front of the camera (shaders/
// fog_grid.wgsl). One pass draws them into it, one lights it and blends it
// with that of the last frame, one sums it up along the rays. What is opaque
// gets the sum over it before anything blended is drawn, which looks it up
// by itself. The pass that adds the frame's other fog reads it too.

const (
	fogVolumeShader = "god3.fog_volume"
	fogLightShader  = "god3.fog_volume_light"
	fogSumShader    = "god3.fog_volume_sum"
	fogDrawShader   = "god3.fog_volume_draw"

	passFogVolumes gfx.PassOrder = 248
	passFogDraw    gfx.PassOrder = 262 // over the height fog

	fogCellsX, fogCellsY, fogSlices = 160, 90, 64
	fogAtlasW, fogAtlasH            = 1280, 720
	fogVolumeStride                 = 32
	defaultFogDistance              = 300
	fogNear                         = 0.5
)

type fogState struct {
	wanted bool // the targets have an atlas from now on
	on     bool // in this frame
	reach  float32
	light  mgl32.Vec3 // of the sky

	anisotropy float32
}

type fogTargets struct {
	on      bool // in this frame
	atlas   gfx.TextureID
	media   gfx.TextureID
	lit     [2]gfx.TextureID
	volumes gfx.BufferID
	group   gfx.BindGroupID // with volumes
	cells   gfx.BufferID
	lights  [2]gfx.BindGroupID // reads the media and lit[i]
	sums    [2]gfx.BindGroupID // reads lit[i]
	draw    gfx.BindGroupID
	// Groups like litGroup and refractGroup with the atlas.
	blended [2]gfx.BindGroupID
	made    [2]gfx.BindGroupID // what blended was made for

	data, table []byte
	order       []fogRank
	count       int
	write       int
	last, next  fogCamera
}

type fogRank struct {
	index    int
	distance float32
}

type fogCamera struct {
	frame  uint64
	clip   mgl32.Mat4
	eye    mgl32.Vec3
	origin [3]float64
	reach  float32
}

// before returns the camera of the frame before this one, for points around
// the present origin.
func (l *fogCamera) before(v *gfx.View, frame uint64) (clip mgl32.Mat4, eye mgl32.Vec3, ok bool) {
	if l.frame == 0 || l.frame+1 != frame || v.Lens.Cut {
		return clip, eye, false
	}
	o := v.Lens.Origin
	shift := mgl32.Vec3{float32(o[0] - l.origin[0]), float32(o[1] - l.origin[1]), float32(o[2] - l.origin[2])}
	return l.clip.Mul4(mgl32.Translate3D(shift[0], shift[1], shift[2])), l.eye.Sub(shift), true
}

func fogVolumeKey() gfx.PipelineKey {
	k := fullscreenKey(fogVolumeShader, 0, hdrFormat)
	k.Blend = gfx.BlendAdditive
	return k
}

func fogDrawKey() gfx.PipelineKey {
	k := fullscreenKey(fogDrawShader, 0, hdrFormat)
	k.Blend = gfx.BlendPremultiplied
	return k
}

func fogVolumeLayout() []gfx.VertexBufferLayout {
	return []gfx.VertexBufferLayout{{Stride: fogVolumeStride, Instance: true, Attributes: []gfx.VertexAttribute{
		{Format: gfx.VertexFloat32x4}, {Format: gfx.VertexFloat32x4, Offset: 16, Location: 1}}}}
}

func (r *Renderer) fogVolumeKeys() [4]gfx.PipelineKey {
	return [4]gfx.PipelineKey{fogVolumeKey(), r.lightKey(fullscreenKey(fogLightShader, 0, hdrFormat)),
		fullscreenKey(fogSumShader, 0, hdrFormat), r.sceneKey(fogDrawKey(), false)}
}

// beginFogVolumes decides whether the frame has any. The first that does
// gives the views another texture, which their groups hold from then on.
func (r *Renderer) beginFogVolumes(p *gfx.FramePacket) error {
	r.stats.FogVolumes = gfx.FogVolumeStats{}
	s := &r.fogVolumes
	s.on = false
	c := &p.Environment.FogVolumes
	if !r.builtins || len(p.FogVolumes) == 0 {
		return nil
	}
	if !finite(c.Distance, c.Indoors, c.Anisotropy) || c.Distance < 0 {
		return fmt.Errorf("render: invalid FogVolumes settings %+v", *c)
	}
	s.on = slices.ContainsFunc(p.FogVolumes, func(v gfx.FogVolume) bool { return v.Density > 0 && v.Valid() })
	s.anisotropy = c.Anisotropy
	s.reach = min(max(cmp.Or(c.Distance, defaultFogDistance), 4*fogNear), 1e5)
	s.light = airlight.Ambient(skyOf(p)).Mul(orOne(p.Environment.Intensity) * (1 - min(max(c.Indoors, 0), 1)))
	if s.on && !s.wanted {
		s.wanted = true
		for i := range r.views {
			r.freeTargets(&r.views[i], false)
		}
		r.views = r.views[:0]
	}
	return nil
}

func (g *fogTargets) free(r *Renderer) {
	for _, id := range append(append(append([]gfx.BindGroupID{g.group, g.draw}, g.lights[:]...), g.sums[:]...), g.blended[:]...) {
		r.Defer(id.Resource())
	}
	for _, id := range []gfx.BufferID{g.volumes, g.cells} {
		r.Defer(id.Resource())
	}
	for _, id := range []gfx.TextureID{g.atlas, g.media, g.lit[0], g.lit[1]} {
		r.Defer(id.Resource())
	}
	*g = fogTargets{}
}

// createAtlas makes what the view's other groups hold.
func (g *fogTargets) createAtlas(r *Renderer, label string) (err error) {
	g.atlas, err = g.texture(r, label+".fog")
	return err
}

func (g *fogTargets) texture(r *Renderer, label string) (gfx.TextureID, error) {
	return r.dev.CreateTexture(&gfx.TextureDesc{Label: label, Width: fogAtlasW, Height: fogAtlasH, Format: hdrFormat,
		Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
}

func (g *fogTargets) create(r *Renderer, t *viewTargets, label string) (err error) {
	if g.media, err = g.texture(r, label+".fog_media"); err != nil {
		return err
	}
	for i := range g.lit {
		if g.lit[i], err = g.texture(r, label+".fog_light"); err != nil {
			return err
		}
	}
	if g.volumes, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".fog_volumes", Size: gpuFogVolumesSize,
		Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
		return err
	}
	if g.cells, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".fog_cells", Size: gfx.MaxFogVolumes * fogSlices * fogVolumeStride,
		Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance}); err != nil {
		return err
	}
	b := fogVolumePassBindings{Patches: g.volumes}
	if g.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".fog_volumes", Layout: r.lay.fogVolume, Entries: b.entries()}); err != nil {
		return err
	}
	post := func(from, last, atlas gfx.TextureID) (gfx.BindGroupID, error) {
		b := r.postBindings(t, r.shared.white)
		b.Hdr, b.Bloom, b.FogAtlas = from, last, atlas
		return r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".fog", Layout: r.lay.postPass, Entries: b.entries()})
	}
	for i := range g.lit {
		if g.lights[i], err = post(g.media, g.lit[i], r.shared.white); err != nil {
			return err
		}
		if g.sums[i], err = post(g.lit[i], r.shared.white, r.shared.white); err != nil {
			return err
		}
	}
	g.draw, err = post(r.shared.white, r.shared.white, g.atlas)
	return err
}

// blendedGroup returns the group 1 of what is blended with a built-in
// shader: like group, with the fog in front of it.
func (r *Renderer) blendedGroup(t *viewTargets, group gfx.BindGroupID) gfx.BindGroupID {
	g := &t.fogVolumes
	if !g.on {
		return group
	}
	k, refl := 0, t.rtRefl
	if group == t.refractGroup && group != 0 {
		k, refl = 1, t.refraction
	}
	if g.made[k] != group {
		id, err := r.litGroup("fog", g.atlas, &t.lb, refl)
		if err != nil {
			r.log.Error("render: fog over blended surfaces", "err", err)
			return group
		}
		r.Defer(g.blended[k].Resource())
		g.blended[k], g.made[k] = id, group
	}
	return g.blended[k]
}

// groupFor is blendedGroup for a material, whose shader may be its own.
func (r *Renderer) groupFor(t *viewTargets, m *material, group gfx.BindGroupID) gfx.BindGroupID {
	if m.lit.Shader != LitShader {
		return group
	}
	return r.blendedGroup(t, group)
}

// prepareFogVolumes makes a view's grid and ranks the volumes in it.
func (r *Renderer) prepareFogVolumes(p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	g := &t.fogVolumes
	g.on, g.next = false, fogCamera{}
	if !r.fogVolumes.on || v.Proj[15] != 0 { // it needs a perspective camera
		return nil
	}
	for _, k := range r.fogVolumeKeys() {
		_, ok, failed := r.optional(k)
		if failed {
			return errBuiltinFailed
		}
		if !ok {
			return nil
		}
	}
	if g.draw == 0 {
		if err := g.create(r, t, fmt.Sprintf("view%d", i)); err != nil {
			return fmt.Errorf("render: fog volumes: %w", err)
		}
	}
	if !g.rank(p, v, r.fogVolumes.reach) {
		return nil
	}
	r.stats.FogVolumes.Drawn += g.count
	r.stats.FogVolumes.Overflow += max(0, len(g.order)-gfx.MaxFogVolumes)
	g.on = true
	return firstError(r.dev.WriteBuffer(g.volumes, 0, g.table), r.dev.WriteBuffer(g.cells, 0, g.data))
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func fogLogScale(reach float32) float32 {
	return (fogSlices - 1) / float32(math.Log(float64(reach/fogNear)))
}

func fogSliceAt(d, reach float32) float32 {
	if d < fogNear {
		return d / fogNear
	}
	return min(fogSlices, 1+float32(math.Log(float64(d/fogNear)))*fogLogScale(reach))
}

// rank writes the volumes in the view, nearest first, and the cells they
// cover. It reports whether there are any.
func (g *fogTargets) rank(p *gfx.FramePacket, v *gfx.View, reach float32) bool {
	eye := v.View.Inv().Col(3).Vec3()
	clip := v.Proj.Mul4(v.View)
	frustum := cameraFrustum(clip, false)
	g.order = g.order[:0]
	for i := range p.FogVolumes {
		f := &p.FogVolumes[i]
		if !(f.Density > 0) || !f.Valid() {
			continue
		}
		radius := fogRadius(f)
		centre := f.Transform.Col(3).Vec3()
		d := max(0, centre.Sub(eye).Len()-radius)
		if d < reach && frustum.contains(centre.Vec4(radius)) {
			g.order = append(g.order, fogRank{i, d})
		}
	}
	slices.SortFunc(g.order, func(a, b fogRank) int {
		return cmp.Or(cmp.Compare(a.distance, b.distance), cmp.Compare(a.index, b.index))
	})
	g.table = slices.Grow(g.table[:0], gpuFogVolumesSize)[:gpuFogVolumesSize]
	g.data, g.count = g.data[:0], 0
	for n, o := range g.order[:min(len(g.order), gfx.MaxFogVolumes)] {
		f := &p.FogVolumes[o.index]
		rec := packFogVolume(f)
		rec.Encode(g.table[n*gpuFogVolumeSize:])
		x0, y0, x1, y1 := fogBounds(f, clip)
		first := int(fogSliceAt(o.distance, reach))
		last := int(fogSliceAt(o.distance+2*fogRadius(f), reach))
		for s := first; s <= min(last, fogSlices-1); s++ {
			at := len(g.data)
			g.data = append(g.data, make([]byte, fogVolumeStride)...)
			putFloats(g.data[at:], []float32{x0, y0, x1, y1, float32(n), float32(s), 0, 0})
		}
		g.count++
	}
	return g.count > 0
}

func fogRadius(f *gfx.FogVolume) float32 {
	var sum float32
	for i := range 3 {
		sum += f.Transform.Col(i).Vec3().LenSqr()
	}
	return .5 * float32(math.Sqrt(float64(sum)))
}

// fogBounds are the cells of the view a volume's box covers.
func fogBounds(f *gfx.FogVolume, clip mgl32.Mat4) (x0, y0, x1, y1 float32) {
	x0, y0 = 1, 1
	x1, y1 = -1, -1
	m := clip.Mul4(f.Transform)
	for i := range 8 {
		c := m.Mul4x1(mgl32.Vec4{float32(i&1) - .5, float32(i>>1&1) - .5, float32(i>>2&1) - .5, 1})
		if c[3] <= 1e-3 {
			return 0, 0, fogCellsX, fogCellsY
		}
		x, y := c[0]/c[3], c[1]/c[3]
		x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
	}
	cell := func(v float32, n float64, off float64) float32 {
		return float32(min(n, max(0, math.Floor((float64(v)*.5+.5)*n)+off)))
	}
	return cell(x0, fogCellsX, -1), cell(-y1, fogCellsY, -1), cell(x1, fogCellsX, 2), cell(-y0, fogCellsY, 2)
}

func packFogVolume(f *gfx.FogVolume) gpuFogVolume {
	size := mgl32.Vec4{f.Transform.Col(0).Vec3().Len(), f.Transform.Col(1).Vec3().Len(), f.Transform.Col(2).Vec3().Len(), float32(f.Shape)}
	var cells float32
	if f.Noise > 0 {
		cells = 1 / cmp.Or(f.NoiseSize, 4)
	}
	return gpuFogVolume{Inverse: f.Transform.Inv(), Fog: f.Color.Mul(f.Density).Vec4(f.Density), Size: size,
		Look: mgl32.Vec4{f.Edge, f.Falloff, min(max(f.Noise, 0), 1), cells}, Offset: f.Offset.Vec4(0)}
}

// fogShifts spread the samples of eight frames over a cell.
func fogShift(frame uint64) mgl32.Vec4 {
	radical := func(i uint64, b float32) float32 {
		f, out := float32(1), float32(0)
		for ; i > 0; i /= uint64(b) {
			f /= b
			out += f * float32(i%uint64(b))
		}
		return out
	}
	i := frame%8 + 1
	return mgl32.Vec4{radical(i, 3), radical(i, 5), radical(i, 2)}
}

// fillFrame describes the grid to the shaders, after the camera.
func (g *fogTargets) fillFrame(r *Renderer, v *gfx.View) {
	if !g.on {
		return
	}
	f, s := &r.frame, &r.fogVolumes
	frame := r.stats.Frames + 1
	eye := f.CameraPos.Vec3()
	g.next = fogCamera{frame, r.steadyViewProj(), eye, v.Lens.Origin, s.reach}
	f.FogGrid = mgl32.Vec4{fogNear, fogLogScale(s.reach), 1, 0}
	f.FogAmbient = s.light.Vec4(min(max(r.fogVolumes.anisotropy, -.9), .9))
	// The first frame of a sequence is sampled in the middle of its cells.
	f.FogShift = mgl32.Vec4{.5, .5, .5}
	if clip, eye, ok := g.last.before(v, frame); ok && g.last.reach == s.reach {
		f.FogPrior, f.FogPriorEye = clip, eye.Vec4(0)
		f.FogGrid[3], f.FogShift = .9, fogShift(frame)
	}
}

func (g *fogTargets) finish(frame uint64, complete bool) {
	if complete && g.on && g.next.frame == frame {
		g.last = g.next
		g.write = 1 - g.write
	} else {
		g.last = fogCamera{}
	}
}

// fogVolumePass fills, lights and sums the grid.
type fogVolumePass struct{ r *Renderer }

func (fogVolumePass) Name() string     { return "fog-volumes" }
func (fogVolumePass) OwnTargets() bool { return true }

func (p fogVolumePass) Encode(ctx *gfx.PassContext) error {
	r, g := p.r, &p.r.cur.fogVolumes
	if !g.on {
		return nil
	}
	keys := r.fogVolumeKeys()
	c := ctx.Cmds
	for i, target := range [...]gfx.TextureID{g.media, g.lit[g.write], g.atlas} {
		pipe, ok, _ := r.ready(keys[i])
		if !ok {
			return errBuiltinFailed
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "fog.volumes", Color: gfx.ColorAttachment{Target: target, Load: gfx.LoadClear}})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		switch i {
		case 0:
			c.SetBindGroup(1, g.group)
			c.SetVertexBuffer(0, g.cells, 0)
			c.Draw(6, uint32(len(g.data)/fogVolumeStride), 0, 0)
		case 1:
			c.SetBindGroup(1, g.lights[1-g.write])
			c.Draw(3, 1, 0, 0)
		case 2:
			c.SetBindGroup(1, g.sums[g.write])
			c.Draw(3, 1, 0, 0)
		}
		c.EndPass()
	}
	return nil
}

// fogDrawPass lays the sum over the opaque scene and the sky.
type fogDrawPass struct{ r *Renderer }

func (fogDrawPass) Name() string     { return "fog-draw" }
func (fogDrawPass) OwnTargets() bool { return true }

func (p fogDrawPass) Encode(ctx *gfx.PassContext) error {
	r, g := p.r, &p.r.cur.fogVolumes
	if !g.on {
		return nil
	}
	pipe, ok, _ := r.ready(r.sceneKey(fogDrawKey(), false))
	if !ok {
		return errBuiltinFailed
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "fog.draw"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, g.draw)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}
