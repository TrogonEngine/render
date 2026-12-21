package render

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// ReferenceSettings configures a bounded offline capture. Previous is
// optional. Match rigid parts by MotionID, never by transient draw order.
type ReferenceSettings struct {
	ResetHistory     bool
	Samples, Bounces int
	Seed             uint32
	Previous         *gfx.FramePacket
	Raster           bool // add the linear real-time HDR image at native scene size
}
type ReferencePixel struct {
	Raster, Direct, Indirect, Emission, Normal, Albedo, Position, Irradiance mgl32.Vec3
	Motion                                                                   mgl32.Vec2
	Depth, Roughness, Sun                                                    float32
	Object, LightMask, Layers, Reflection                                    uint32
}

func (p ReferencePixel) Beauty() mgl32.Vec3 { return p.Direct.Add(p.Indirect).Add(p.Emission) }

type ReferenceFrame struct {
	// LightSlots maps the first 32 resident lights to packet indices.
	LightSlots    []int
	MeshBytes     []uint64
	ProbeUV       []mgl32.Vec2
	Width, Height int
	Pixels        []ReferencePixel
	Instances     []gfx.Instance
	LOD           []uint8
}

func (r *Renderer) referencePipeline(native bool) (gfx.PipelineID, error) {
	idx := 0
	if native {
		idx = 1
	}
	if id := r.reference[idx]; id != 0 {
		return id, nil
	}
	const name = "reference.wgsl"
	text, _ := builtinFile(name)
	src, err := expand(name, text, nil)
	if err != nil {
		return 0, err
	}
	code, err := preprocess(src.text, func(s string) bool { return native && s == "NATIVE_RAYS" })
	if err != nil {
		return 0, err
	}
	layouts := []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute}
	if native {
		layouts = append(layouts, r.rt.native.layout)
		code = "enable wgpu_ray_query;\n@group(2) @binding(0) var ray_scene: acceleration_structure;\n" + code
	}
	sh, err := r.dev.CreateShader(&gfx.ShaderDesc{Label: "reference", WGSL: code})
	if err != nil {
		return 0, src.locate(err)
	}
	defer r.Defer(sh.Resource())
	id, err := r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "reference", Entry: "cs_reference", Shader: sh, BindGroupLayouts: layouts})
	if err == nil {
		r.reference[idx] = id
	}
	return id, err
}

// TraceReference submits an offscreen scene, waits for uploaded geometry,
// then path traces in horizontal strips. It leaves the input packet intact.
func (r *Renderer) TraceReference(ctx context.Context, p *gfx.FramePacket, c ReferenceSettings) (*ReferenceFrame, error) {
	if err := r.optionAllowed("reference capture"); err != nil {
		return nil, err
	}
	reader, ok := r.dev.(gfx.BufferReader)
	if !ok || r.dev.Caps().Backend != gfx.BackendVulkan || r.cfg.DisableRayTracing {
		return nil, gfx.ErrUnsupported
	}
	if p == nil || len(p.Views) != 1 || p.Views[0].Target != gfx.TargetOffscreen || p.Views[0].Proj[15] != 0 || len(p.Instances) == 0 || c.Samples < 1 || c.Samples > 1024 || c.Bounces < 1 || c.Bounces > 12 {
		return nil, fmt.Errorf("render: reference needs a populated offscreen perspective view, 1–1024 samples and 1–12 bounces")
	}
	v := p.Views[0]
	if v.Width == 0 || v.Height == 0 || uint64(v.Width)*uint64(v.Height) > 1<<26 {
		return nil, fmt.Errorf("render: invalid reference dimensions")
	}
	packet := *p
	if c.ResetHistory {
		packet.Views = []gfx.View{v}
		packet.Views[0].Lens.Cut = true
	}
	packet.Environment.RayTracing = true
	// An incomplete scene must not resubmit forever in a headless batch.
	warmup := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		warmup, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	for {
		if err := warmup.Err(); err != nil {
			return nil, fmt.Errorf("render: preparing reference geometry: %w", err)
		}
		if err := r.PrewarmFrame(&packet); err != nil {
			return nil, err
		}
		if r.Stats().PendingBVHs == 0 && !r.lastIncomp {
			break
		}
		time.Sleep(time.Millisecond)
	}
	t := &r.views[0]
	s := &r.rt
	if !t.rtOn || len(s.tlas.order) == 0 {
		return nil, fmt.Errorf("render: scene has no active ray geometry: %w", gfx.ErrUnsupported)
	}
	pipe, err := r.referencePipeline(s.native.active)
	if err != nil {
		return nil, err
	}
	const stride = 112
	width, height := int(v.Width), int(v.Height)
	rows := min(height, 64, max(1, 262144/(width*c.Samples*c.Bounces)))
	size := 32 + width*rows*stride
	if uint64(size) > r.cullLimit() {
		return nil, gfx.ErrUnsupported
	}
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "reference", Size: uint64(size), Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc, Tag: gfx.MemRenderTarget})
	if err != nil {
		return nil, err
	}
	defer r.Defer(buf.Resource())
	probes, err := r.giBuffer()
	if err != nil {
		return nil, err
	}
	b := rtComputeBindings{RtPreviousHdr: t.hdr, RtPreviousDepth: r.shared.whiteLinear, RtPreviousRefl: t.rtRefl, RtLights: t.lb.lights, GiProbes: probes, RtCoverage: s.coverage.buffer, RtDepth: t.depth, BlasNodes: s.blasNodes, BlasTris: s.blasTris, TlasNodes: s.tlasNodes, RtInstances: s.instances, RtOut: buf, RtIrradiance: r.shared.envIrr, RtSampler: r.shared.clampSampler}
	if prev := t.taa.frames[1-t.taa.write].color; prev != 0 {
		b.RtPreviousDepth = prev
	}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "reference", Layout: r.lay.rtCompute, Entries: b.entries()})
	if err != nil {
		return nil, err
	}
	defer r.Defer(group.Resource())
	result := &ReferenceFrame{Width: width, Height: height, Pixels: make([]ReferencePixel, width*height), Instances: append([]gfx.Instance(nil), p.Instances...), LOD: append([]uint8(nil), r.instLOD...)}
	for _, picked := range []bool{true, false} {
		for _, index := range r.lightSel.order {
			if len(result.LightSlots) >= min(32, int(r.frame.RayLightCount)) {
				break
			}
			if (t.picked[index] == t.frames) == picked {
				result.LightSlots = append(result.LightSlots, int(index))
			}
		}
	}
	for _, in := range result.Instances {
		var amount uint64
		if m, ok := r.meshes.Get(meshHandle(in.Mesh)); ok {
			amount = r.dev.Bytes(m.vbuf.Resource()) + r.dev.Bytes(m.ibuf.Resource())
		}
		result.MeshBytes = append(result.MeshBytes, amount)
	}
	if r.frame.GiMin[3] > 0 {
		res := r.frame.GiRes
		for z := range res[2] {
			for y := range res[1] {
				for x := range res[0] {
					pos := r.frame.GiMin.Vec3()
					for axis, k := range []uint32{x, y, z} {
						if res[axis] > 1 {
							pos[axis] += (r.frame.GiMax[axis] - pos[axis]) * float32(k) / float32(res[axis]-1)
						}
					}
					clip := r.frame.ViewProj.Mul4x1(pos.Vec4(1))
					if clip[3] > 0 && mgl32.Abs(clip[0]) < clip[3] && mgl32.Abs(clip[1]) < clip[3] {
						result.ProbeUV = append(result.ProbeUV, mgl32.Vec2{.5 + .5*clip[0]/clip[3], .5 - .5*clip[1]/clip[3]})
					}
				}
			}
		}
	}
	raw := make([]byte, size)
	for y := 0; y < height; y += rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(height-y, rows)
		for j, x := range []uint32{v.Width, v.Height, uint32(c.Samples), uint32(c.Bounces), uint32(y), uint32(n), c.Seed} {
			binary.LittleEndian.PutUint32(raw[j*4:], x)
		}
		if err = r.dev.WriteBuffer(buf, 0, raw[:32]); err != nil {
			return nil, err
		}
		var cmds gfx.CommandList
		cmds.BeginCompute()
		cmds.SetPipeline(pipe)
		cmds.SetBindGroup(0, t.frameGroup)
		cmds.SetBindGroup(1, group)
		if s.native.active {
			cmds.SetBindGroup(2, s.native.group)
		}
		cmds.Dispatch((v.Width+7)/8, (uint32(n)+7)/8, 1)
		cmds.EndPass()
		seq, err := r.dev.Submit(&cmds)
		if err != nil {
			return nil, err
		}
		if err = r.dev.Wait(seq); err != nil {
			return nil, err
		}
		data := raw[32 : 32+width*n*stride]
		if err = reader.ReadBuffer(buf, 32, data); err != nil {
			return nil, err
		}
		for i := range n * width {
			word := func(j int) uint32 { return binary.LittleEndian.Uint32(data[i*stride+j*4:]) }
			scalar := func(j int) float32 { return math.Float32frombits(word(j)) }
			triple := func(j int) mgl32.Vec3 { return mgl32.Vec3{scalar(j), scalar(j + 1), scalar(j + 2)} }
			dst := &result.Pixels[y*width+i]
			*dst = ReferencePixel{Direct: triple(0), Indirect: triple(3), Emission: triple(6), Normal: triple(9), Albedo: triple(12), Position: triple(15), Depth: scalar(18), Roughness: scalar(20), Sun: scalar(21), LightMask: word(22), Layers: word(23), Irradiance: triple(24), Reflection: word(27)}
			if k := word(19); k > 0 {
				if int(k) > len(s.tlas.order) {
					return nil, fmt.Errorf("render: invalid reference hit %d", k)
				}
				dst.Object = uint32(s.instOrder[s.tlas.order[k-1]]) + 1
			}
		}
	}
	if c.Raster {
		if t.w != v.Width || t.h != v.Height {
			return nil, fmt.Errorf("render: raster reference requires 1:1 internal resolution")
		}
		raw := make([]byte, width*height*8)
		if err := r.dev.ReadTextureRegion(t.hdr, t.w, t.h, raw); err != nil {
			return nil, err
		}
		for i := range result.Pixels {
			for j := range 3 {
				result.Pixels[i].Raster[j] = halfValue(raw[8*i+2*j:])
			}
		}
	}
	result.motion(c.Previous, v)
	return result, nil
}
func (f *ReferenceFrame) motion(previous *gfx.FramePacket, view gfx.View) {
	if previous == nil || len(previous.Views) == 0 || view.Lens.Cut {
		return
	}
	v := previous.Views[0]
	vp := v.Proj.Mul4(v.View)
	old := make(map[uint64]mgl32.Mat4)
	for _, a := range previous.Instances {
		if a.MotionID != 0 {
			old[a.MotionID] = a.Transform
		}
	}
	transform := make([]mgl32.Mat4, len(f.Instances))
	for j, a := range f.Instances {
		if a.MotionID != 0 {
			if m, ok := old[a.MotionID]; ok {
				transform[j] = vp.Mul4(m).Mul4(a.Transform.Inv())
			}
		} else {
			transform[j] = vp
		}
	}
	for i := range f.Pixels {
		px := &f.Pixels[i]
		if px.Object == 0 {
			continue
		}
		clip := transform[px.Object-1].Mul4x1(px.Position.Vec4(1))
		if clip[3] <= 0 {
			continue
		}
		px.Motion = mgl32.Vec2{(clip[0]/clip[3]+1)*.5*float32(f.Width) - float32(i%f.Width) - .5, (1-clip[1]/clip[3])*.5*float32(f.Height) - float32(i/f.Width) - .5}
	}
}
