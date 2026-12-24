package render

import (
	"cmp"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Reserve a border for waves that shift the reflected UV beyond the
// main view. The ocean material receives exactly the same projection scale.
const mirrorScale = .87

// Each view samples its reflection before the next view overwrites it.
// Uniform writes, in contrast, are visible to the entire submission.
type oceanMirror struct {
	color, depth gfx.TextureID
	size         uint32
	views        []mirrorCamera
	upper        *oceanMirror
	heights      mgl32.Vec2
	bends        gfx.TextureID // in the groups of the views
	blended      []transparentDraw
}

type mirrorCamera struct {
	frame gfx.BufferID
	group gfx.BindGroupID
}

func (r *Renderer) newOceanMirror(size uint32) (*oceanMirror, error) {
	m := &oceanMirror{size: size}
	var err error
	m.color, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "ocean.reflection", Width: size, Height: size / 2, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
	if err != nil {
		return nil, err
	}
	r.textures[m.color] = hdrFormat
	m.depth, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "ocean.reflection.depth", Width: size, Height: size / 2, Format: gfx.DepthFormatDefault, Usage: gfx.TextureRenderTarget, Tag: gfx.MemRenderTarget})
	if err != nil {
		m.free(r)
		return nil, err
	}
	return m, nil
}

func (m *oceanMirror) free(r *Renderer) {
	if m.upper != nil {
		m.upper.free(r)
	}
	for _, v := range m.views {
		r.Defer(v.group.Resource())
		r.Defer(v.frame.Resource())
	}
	delete(r.textures, m.color)
	r.Defer(m.color.Resource())
	if m.depth != 0 {
		r.Defer(m.depth.Resource())
	}
}

func (m *oceanMirror) camera(r *Renderer, i int) (mirrorCamera, error) {
	if m.bends != r.grass.texture {
		for _, v := range m.views {
			r.Defer(v.group.Resource())
			r.Defer(v.frame.Resource())
		}
		m.views, m.bends = m.views[:0], r.grass.texture
	}
	for len(m.views) <= i {
		u, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "ocean.frame", Size: gpuFrameSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return mirrorCamera{}, err
		}
		b := frameBindings{Frame: u, BendField: r.grass.texture}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "ocean.frame", Layout: r.lay.frame, Entries: b.entries()})
		if err != nil {
			r.Defer(u.Resource())
			return mirrorCamera{}, err
		}
		m.views = append(m.views, mirrorCamera{u, g})
	}
	return m.views[i], nil
}

// Mirror the eye and replace the reverse-Z near plane with the waterline.
// At y=level clip.z equals clip.w. Submerged fragments fail the clip test,
// including the submerged portion of a triangle crossing the plane.
func reflectCamera(f *gpuFrame, level float32, size uint32) {
	// A plane passing exactly through the eye would make the oblique
	// projection singular when diving through the waterline.
	if mgl32.Abs(level-f.CameraPos[1]) < .001 {
		level = f.CameraPos[1] - .001
	}
	mirror := mgl32.Ident4()
	mirror[5], mirror[13] = -1, 2*level
	f.View = f.View.Mul4(mirror)
	f.CameraPos[1] = 2*level - f.CameraPos[1]
	f.CameraPos[3] = 1
	f.ViewProj = f.Proj.Mul4(f.View)
	for i := range 4 {
		f.ViewProj[4*i] *= mirrorScale
		f.ViewProj[4*i+1] *= mirrorScale
		f.ViewProj[4*i+2] = f.ViewProj[4*i+3]
	}
	f.ViewProj[6] -= .125
	f.ViewProj[14] += .125 * level
	f.InvViewProj = f.ViewProj.Inv()
	f.Proj = f.ViewProj.Mul4(f.View.Inv())
	f.InvProj = f.Proj.Inv()
	w, h := float32(size), float32(size/2)
	f.Viewport = mgl32.Vec4{w, h, 1 / w, 1 / h}
	f.TargetSize, f.OutputSize = f.Viewport, f.Viewport
	// Keep direct sunlight and its cascades. Camera-space contacts,
	// local light clusters and AO belong to the main view.
	f.Counts[0], f.Counts[2], f.OpticalBlend = 0, 0, 0
	f.Env[3], f.Soft[1], f.Soft[2], f.Soft[3] = 0, 0, 0, 0
}

// Use one capture for flat water and bracket a channel with two planes.
// The extra target and material binding are retained if the channel dries.
func (m *oceanMirror) levels(r *Renderer, mat *material, f OceanFrame) error {
	var h mgl32.Vec2
	for _, node := range f.Channel {
		y := node.Level - f.Center[1]
		h[0], h[1] = min(h[0], y), max(h[1], y)
	}
	if h == m.heights {
		return nil
	}
	if h[0] != h[1] && m.upper == nil {
		other, err := r.newOceanMirror(m.size)
		if err != nil {
			return err
		}
		maps := mat.maps
		maps.MetalRoughTex = other.color
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "ocean.channel", Layout: r.lay.material, Entries: maps.entries()})
		if err != nil {
			other.free(r)
			return err
		}
		r.Defer(mat.group.Resource())
		mat.group, mat.maps, m.upper = group, maps, other
	}
	// Emissive.xy of the custom ocean material holds relative plane heights.
	var data [8]byte
	putFloats(data[:], h[:])
	if err := r.dev.WriteBuffer(mat.uniform, 32, data[:]); err != nil {
		return err
	}
	m.heights = h
	return nil
}

// Use a single light cluster for every mirror in this view. Screen-space
// culling would discard lamps behind the main camera or beyond its border.
func (r *Renderer) waterLighting(p *gfx.FramePacket) error {
	t := r.cur
	if len(p.Lights) == 0 {
		return nil
	}
	if t.waterLights == nil {
		lb := new(lightBuffers)
		if err := lb.create(r.dev, "ocean", r.cfg.LocalLights); err != nil {
			lb.free(r)
			return err
		}
		t.waterLights = lb
	}
	lb := t.waterLights
	if t.waterGroup == 0 {
		group, err := r.litGroup("ocean", r.shared.whiteLinear, lb, r.shared.whiteLinear)
		if err != nil {
			return err
		}
		t.waterGroup = group
	}
	lb.reset()
	for _, i := range r.selectLights(p.Lights, r.frame.CameraPos.Vec3(), nil, 0) {
		if lb.len() == r.cfg.LocalLights {
			break
		}
		lb.add(&p.Lights[i], -1, clusterSpan{})
	}
	lb.fill()
	return lb.upload(r.dev)
}

func (r *Renderer) captureWater(ctx *gfx.PassContext) error {
	prepared := false
	for _, water := range r.batches {
		m, ok := r.material(water.material)
		if !ok || m.mirror == nil || water.count == 0 {
			continue
		}
		level := ctx.Packet.Instances[r.order[water.first]].Transform[13]
		if !prepared {
			if err := r.waterLighting(ctx.Packet); err != nil {
				return err
			}
			prepared = true
		}
		mirror := m.mirror
		if err := mirror.capture(r, ctx, level+mirror.heights[0]); err != nil {
			return err
		}
		if mirror.heights[0] != mirror.heights[1] {
			if err := mirror.upper.capture(r, ctx, level+mirror.heights[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *oceanMirror) capture(r *Renderer, ctx *gfx.PassContext, level float32) error {
	cam, err := m.camera(r, ctx.ViewIndex)
	if err != nil {
		return err
	}
	f := r.frame
	reflectCamera(&f, level, m.size)
	group := r.cur.litGroup
	if len(ctx.Packet.Lights) > 0 {
		group = r.cur.waterGroup
		f.Cluster = mgl32.Vec4{1, 1, 1, 0}
		f.Counts[0] = uint32(r.cur.waterLights.len())
	}
	var data [gpuFrameSize]byte
	f.Encode(data[:])
	if err := r.dev.WriteBuffer(cam.frame, 0, data[:]); err != nil {
		return err
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "ocean.reflection", Width: m.size, Height: m.size / 2, Color: gfx.ColorAttachment{Target: m.color}, HasDepth: true, Depth: gfx.DepthAttachment{Target: m.depth, Clear: gfx.DepthClearReverseZ}})
	c.SetBindGroup(0, cam.group)
	c.SetBindGroup(1, group)
	m.blended = m.blended[:0]
	for index, b := range r.batches {
		mat, mesh, ok := r.batchObjects(b)
		if !ok || mat.lit.Shader == oceanShader {
			continue
		}
		if mat.blend {
			for j := range b.count {
				i := r.order[b.first+j]
				if !ctx.Packet.Instances[i].ReflectInWater {
					continue
				}
				z := f.View.Mul4x1(r.spheres[i].Vec3().Vec4(1))[2]
				m.blended = append(m.blended, transparentDraw{depth: z, packet: int(i), group: index, first: b.first + j})
			}
			continue
		}
		// Retain contiguous draws within a batch, even if only a few of
		// its instances have been selected for reflection.
		bound := false
		for i, end := b.first, b.first+b.count; i < end; {
			if !ctx.Packet.Instances[r.order[i]].ReflectInWater {
				i++
				continue
			}
			if !bound {
				pipe, ready, failed := r.readyFor(r.materialShape(mesh, mat.capture, b), b.mirrored)
				if failed {
					c.EndPass()
					return errBuiltinFailed
				}
				if !ready {
					break
				}
				c.SetPipeline(pipe)
				c.SetBindGroup(2, mat.colorGroup(false))
				bound = true
			}
			run := b
			run.first = i
			for i < end && ctx.Packet.Instances[r.order[i]].ReflectInWater {
				i++
			}
			run.count = i - run.first
			r.drawBatch(run, mesh, drawDirect)
		}
	}
	slices.SortFunc(m.blended, func(a, b transparentDraw) int {
		return cmp.Or(cmp.Compare(a.depth, b.depth), cmp.Compare(a.packet, b.packet))
	})
	for _, d := range m.blended {
		b := r.batches[d.group]
		mat, mesh, _ := r.batchObjects(b)
		b.first, b.count = d.first, 1
		key := mat.capture
		key.Blend, key.Depth = gfx.BlendAlpha, gfx.ReverseZDepth(false)
		pipe, ready, failed := r.readyFor(r.materialShape(mesh, key, b), b.mirrored)
		if failed {
			c.EndPass()
			return errBuiltinFailed
		}
		if !ready {
			continue
		}
		c.SetPipeline(pipe)
		c.SetBindGroup(2, mat.colorGroup(false))
		r.drawBatch(b, mesh, drawDirect)
	}
	c.EndPass()
	return nil
}
