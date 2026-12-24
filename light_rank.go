package render

import (
	"encoding/binary"
	"math/bits"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	rankCapacity = 2048
	rankHeader   = 48
	rankStride   = gpuLightSize + gpuClusterLightSize
	rankBytes    = rankHeader + rankCapacity*rankStride
)

type lightRanking struct {
	input, history           gfx.BufferID
	group                    gfx.BindGroupID
	data, resident           []byte
	last                     []gfx.Light
	view, proj               mgl32.Mat4
	selected, overflow       int
	active, unchanged, reset bool
}

func (g *lightRanking) free(r *Renderer) {
	r.Defer(g.group.Resource())
	r.Defer(g.history.Resource())
	r.Defer(g.input.Resource())
	g.group, g.history, g.input = 0, 0, 0
}

// Shadow atlas assignment and offscreen ray lighting need a host order.
// Dense unshadowed views can feed both fragment and cluster shaders directly.
func (lb *lightBuffers) rankLights(r *Renderer, t *viewTargets, p *gfx.FramePacket, near float32) bool {
	if lb.gpu == nil {
		return false
	}
	g := &lb.gpu.rank
	lights := p.Lights
	enable := lb.onGPU && !t.rtOn && len(lights) > MaxLights && len(lights) <= rankCapacity &&
		r.limits.MaxComputeWorkgroupStorageSize >= rankCapacity*8 && r.cullLimit() >= rankBytes &&
		r.checkWorkgroup("light ranking", 128, 1) == nil
	if enable && !r.opts.noShadows {
		for i := range lights {
			if lights[i].Shadows {
				enable = false
				break
			}
		}
	}
	if enable != g.active {
		g.active = enable
		lb.gpu.valid = false
		lb.gpu.residentLights = lb.gpu.residentLights[:0]
		lb.residentLights = lb.residentLights[:0]
		lb.dirty = true
		for i := range lb.bins {
			lb.bins[i].valid = false
		}
	}
	if !enable {
		return false
	}
	g.reset = !lb.gpu.valid
	g.unchanged = !g.reset && g.view == lb.view && g.proj == lb.proj && slices.Equal(g.last, lights)
	if !g.unchanged {
		cameraChanged := g.reset || g.view != lb.view || g.proj != lb.proj
		g.view, g.proj = lb.view, lb.proj
		g.prepare(lights, r.frame.CameraPos.Vec3(), near, r.cfg.LocalLights, lb.words, cameraChanged)
		if !g.reset {
			putF32(g.data[12:], float32(priorityCount(r.cfg)))
		}
		g.last = append(g.last[:0], lights...)
	}
	r.stats.Lights.Overflow += g.overflow
	return true
}

func (g *lightRanking) prepare(lights []gfx.Light, eye mgl32.Vec3, near float32, budget, words int, cameraChanged bool) {
	if g.data == nil {
		g.data = make([]byte, rankBytes)
	}
	g.data = g.data[:rankHeader+len(lights)*rankStride]
	rebin := cameraChanged || len(g.last) != len(lights)
	reachable := 0
	for i := range lights {
		l := &lights[i]
		b := g.data[rankHeader+i*rankStride:]
		same := i < len(g.last) && *l == g.last[i]
		if !cameraChanged && same {
			if binary.LittleEndian.Uint32(b[gpuLightSize+40:])>>31 == 0 {
				reachable++
			}
			continue
		}
		if !same && !rebin {
			old := g.last[i]
			// With an explicit range a colour edit affects ranking only.
			if l.Range > 0 {
				old.Color, old.Intensity = l.Color, l.Intensity
			}
			rebin = old != *l
		}
		power := max(l.Color[0], l.Color[1], l.Color[2]) * l.Intensity
		span := rankSpan(l, g.view, g.proj, near)
		if power <= 0 || span.empty() {
			clear(b[gpuLightSize:rankStride])
			putF32(b[gpuLightSize+40:], -1)
			continue
		}
		reachable++
		if !same || binary.LittleEndian.Uint32(b[gpuLightSize+40:])>>31 != 0 {
			var light gpuLight
			encodeLight(&light, l, -1)
			light.Encode(b)
		}
		v := lightVolume(l, g.view)
		volume := gpuClusterLight{PositionRange: v.pos.Vec4(v.reach), DirectionSin: v.dir.Vec4(v.sin), Cone: mgl32.Vec4{v.cos, 0, power, 0}}
		if v.spot {
			volume.Cone[1] = 1
		}
		b = b[gpuLightSize:]
		volume.Encode(b)
		putFloats(b[48:], []float32{float32(span.x0), float32(span.y0), float32(span.z0), 0, float32(span.x1), float32(span.y1), float32(span.z1), 0})
	}
	rebin = rebin || g.selected != min(reachable, budget)
	g.selected = min(reachable, budget)
	g.overflow = reachable - g.selected
	putFloats(g.data, []float32{float32(len(lights)), float32(g.selected), float32(bits.TrailingZeros(uint(words))), 1,
		eye[0], eye[1], eye[2], hysteresis, clusterTilesX, clusterTilesY, float32(clusterCount * words / 64), 0})
	if rebin {
		putF32(g.data[44:], 1)
	}
	if g.reset {
		putF32(g.data[12:], 0)
	}
}

func (g *lightRanking) init(r *Renderer, lb *lightBuffers) (err error) {
	s := &r.clusterCompute
	if s.rankPipe == 0 {
		desc := layoutLightRankCompute()
		layout, err := r.dev.CreateBindGroupLayout(&desc)
		if err != nil {
			return err
		}
		if err = r.computePipelines("light_rank_compute.wgsl", "cluster.rank", []gfx.BindGroupLayoutID{layout}, map[string]*gfx.PipelineID{"cs_rank": &s.rankPipe}); err != nil {
			r.Defer(layout.Resource())
			return err
		}
		s.rankLayout = layout
	}
	defer func() {
		if err != nil {
			g.free(r)
		}
	}()
	g.input, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "cluster.candidates", Size: rankBytes, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform})
	if err != nil {
		return err
	}
	g.history, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "cluster.retained", Size: 4 * (rankCapacity + 3), Usage: gfx.BufferStorage | gfx.BufferIndirect, Tag: gfx.MemUniform})
	if err != nil {
		return err
	}
	b := lightRankComputeBindings{Candidates: g.input, Retained: g.history, Lighting: lb.lights, Volumes: lb.gpu.lights}
	g.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "cluster.rank", Layout: s.rankLayout, Entries: b.entries()})
	return err
}

func (g *lightRanking) dispatch(r *Renderer, lb *lightBuffers) error {
	if g.group == 0 {
		if err := g.init(r, lb); err != nil {
			return err
		}
	}
	if err := writeResidentRecords(r.dev, g.input, &g.resident, g.data, 16); err != nil {
		return err
	}
	r.cmds.BeginCompute()
	r.cmds.SetPipeline(r.clusterCompute.rankPipe)
	r.cmds.SetBindGroup(0, g.group)
	r.cmds.Dispatch(1, 1, 1)
	r.cmds.EndPass()
	r.clusterCompute.stats.Ranked += len(g.last)
	return nil
}

// The GPU ranking path only runs with an axis-aligned perspective. The
// extrema of the projected box are at the two endpoints of each axis
// on its near and far planes. Avoid eight full matrix multiplies.
func rankSpan(l *gfx.Light, view, proj mgl32.Mat4, near float32) clusterSpan {
	r := lightReach(l)
	c := view.Mul4x1(l.Position.Vec4(1))
	d := -c[2]
	if d+r <= 0 {
		return noClusters()
	}
	s := clusterSpan{z0: sliceOf(d - r), z1: sliceOf(d + r), x1: clusterTilesX - 1, y1: clusterTilesY - 1}
	if d-r <= near {
		return s
	}
	extent := func(mid, scale, bias float32) (float32, float32) {
		a, b := (mid-r)*scale, (mid+r)*scale
		lo, hi := min(a, b), max(a, b)
		z, w := d-r, d+r
		return min((lo-bias*z)/z, (lo-bias*w)/w), max((hi-bias*z)/z, (hi-bias*w)/w)
	}
	lx, hx := extent(c[0], proj[0], proj[8])
	ly, hy := extent(c[1], proj[5], proj[9])
	if lx > 1 || hx < -1 || ly > 1 || hy < -1 {
		return noClusters()
	}
	tile := func(x float32, n int32) int32 { return min(n-1, int32(max(0, min(1, x*.5+.5))*float32(n))) }
	s.x0, s.x1 = tile(lx, clusterTilesX), tile(hx, clusterTilesX)
	s.y0, s.y1 = tile(-hy, clusterTilesY), tile(-ly, clusterTilesY)
	return s
}

func priorityCount(c Config) int {
	if c.PixelLights > 0 {
		return c.PixelLights
	}
	return c.LocalLights
}
