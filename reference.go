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
// optional. Match parts by MotionID, never by transient draw order.
type ReferenceSettings struct {
	ResetHistory bool
	// Spectral samples 16 visible bands. Use complete multiples of 16 paths per pixel.
	Spectral bool
	// ThinLens samples the view aperture in world space for the beauty passes.
	ThinLens bool
	// Scene gives light the raster passes' units and materials their GGX
	// highlights, so that Beauty is what the real-time picture converges
	// to. Otherwise lamps shine as radiometric sources (a factor of 1/pi)
	// on matte surfaces, and only metal reflects.
	Scene bool
	// Centred sends every ray through its pixel's centre, as a raster pass
	// without anti-aliasing does, instead of spreading them over the pixel.
	Centred          bool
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
	code, err := preprocess(src.text, func(s string) bool { return native && s == "NATIVE_RAYS" || s == lightSwitch })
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
	if !ok || !r.dev.Caps().Backend.DesktopCompute() || r.cfg.DisableRayTracing ||
		r.limits.MaxStorageBuffersPerShaderStage < 8 {
		return nil, gfx.ErrUnsupported
	}
	if p == nil || len(p.Views) != 1 || p.Views[0].Target != gfx.TargetOffscreen || p.Views[0].Proj[15] != 0 || len(p.Instances) == 0 || c.Samples < 1 || c.Samples > 1024 || c.Bounces < 1 || c.Bounces > 12 {
		return nil, fmt.Errorf("render: reference needs a populated offscreen perspective view, 1–1024 samples and 1–12 bounces")
	}
	if c.Spectral && c.Samples%16 != 0 {
		return nil, fmt.Errorf("render: spectral capture needs a multiple of 16 samples")
	}
	v := p.Views[0]
	if v.Width == 0 || v.Height == 0 || uint64(v.Width)*uint64(v.Height) > 1<<26 {
		return nil, fmt.Errorf("render: invalid reference dimensions")
	}
	if err := r.checkWorkgroup("reference", 8, 8); err != nil {
		return nil, err
	}
	const stride = 31 * 4
	width, height := int(v.Width), int(v.Height)
	groups := r.limits.MaxComputeWorkgroupsPerDimension
	rowBytes := uint64(width) * stride
	if (uint64(v.Width)+7)/8 > groups || r.cullLimit() < 32+rowBytes {
		return nil, gfx.ErrUnsupported
	}
	packet := *p
	if c.ResetHistory {
		packet.Views = []gfx.View{v}
		packet.Views[0].Lens.Cut = true
	}
	packet.Environment.RayTracing = true
	r.rt.honest = c.Scene
	defer func() { r.rt.honest = false }()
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
	// Limit each strip to eight rows of 8x8 groups and the available storage.
	work := uint64(width) * uint64(c.Samples*c.Bounces)
	most := uint64(262144)
	if s.native.active {
		// Hardware rays are fast enough for strips that fill the GPU.
		most = 8 << 20
	}
	rows := int(min(uint64(height), 8*min(groups, 8), (r.cullLimit()-32)/rowBytes, max(1, most/work)))
	size := 32 + width*rows*stride
	// The area light table follows the pixels of a full strip.
	table := 0
	if c.Scene {
		table = pathLTCWords * 4
	}
	pipe, err := r.referencePipeline(s.native.active)
	if err != nil {
		return nil, err
	}
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "reference", Size: uint64(size + table), Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc, Tag: gfx.MemRenderTarget})
	if err != nil {
		return nil, err
	}
	defer r.Defer(buf.Resource())
	probes, err := r.giBuffer()
	if err != nil {
		return nil, err
	}
	b := rtComputeBindings{CloudShadeMap: r.cloudShade(), RtPreviousHdr: t.hdr, RtPreviousDepth: r.shared.whiteLinear, RtPreviousRefl: t.rtRefl, RtLights: t.lb.lights, GiProbes: probes, RtCoverage: s.coverage.buffer, RtDepth: t.depth, BlasNodes: s.blasNodes, BlasTris: s.blasTris, TlasNodes: s.tlasNodes, RtInstances: s.instances, RtOut: buf, RtIrradiance: r.shared.envIrr, RtSampler: r.shared.clampSampler}
	if prev := t.taa.frames[1-t.taa.write].color; prev != 0 {
		b.RtPreviousDepth = prev
	}
	if c.Scene {
		// The real-time paths' own light records know the sources' sizes.
		lights, err := r.sceneLights(p.Lights)
		if err != nil {
			return nil, err
		}
		defer r.Defer(lights.Resource())
		b.RtLights, b.RtIrradiance = lights, r.shared.envSpec
		if err := r.dev.WriteBuffer(buf, uint64(size), packedLTC()); err != nil {
			return nil, err
		}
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
	motion := r.previousSurfaces(c.Previous, result.Instances, v)
	raw := make([]byte, size)
	var flags uint32
	if c.Spectral {
		flags |= 1
	}
	if c.ThinLens {
		if !(r.frame.Focus[1] > 0) {
			return nil, fmt.Errorf("render: thin lens requires enabled depth of field, aperture and focus")
		}
		flags |= 2
	}
	if c.Centred {
		flags |= 8
	}
	if c.Scene {
		flags |= 4 | uint32(size/4)<<4
	}
	binary.LittleEndian.PutUint32(raw[28:], flags)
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
				if motion != nil {
					dst.Motion = motion[dst.Object-1].vector(dst.Position, word(28), scalar(29), scalar(30), width, height, y*width+i)
				}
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

	return result, nil
}

// A reference hit identifies a point on a triangle. Interpolate the same
// corners after evaluating the previous pose, before perspective division.
type previousSurface struct {
	transform mgl32.Mat4
	corners   []uint32
	vertices  []mgl32.Vec4
}

func (r *Renderer) previousSurfaces(prev *gfx.FramePacket, current []gfx.Instance, v gfx.View) []previousSurface {
	if prev == nil || len(prev.Views) == 0 || v.Lens.Cut {
		return nil
	}
	vp := prev.Views[0].Proj.Mul4(prev.Views[0].View)
	ids := make(map[uint64]int)
	for i, in := range prev.Instances {
		if in.MotionID == 0 {
			continue
		}
		if _, exists := ids[in.MotionID]; exists {
			ids[in.MotionID] = -1
		} else {
			ids[in.MotionID] = i
		}
	}
	out := make([]previousSurface, len(current))
	// Use isolated packing counters so an offline read never changes live statistics.
	packer := Renderer{limits: r.limits}
	for i, in := range current {
		if in.MotionID == 0 {
			out[i].transform = vp
			continue
		}
		index, found := ids[in.MotionID]
		if !found || index < 0 {
			continue
		}
		old := prev.Instances[index]
		if old.Mesh != in.Mesh || old.Submesh != in.Submesh {
			continue
		}
		rt := r.rt.meshes[in.Mesh]
		if rt == nil || rt.deform == nil {
			out[i].transform = vp.Mul4(old.Transform).Mul4(in.Transform.Inv())
			continue
		}
		m, ok := r.meshes.Get(meshHandle(in.Mesh))
		if !ok || int(in.Submesh) >= len(rt.parts) {
			continue
		}
		var pose rayPoseInput
		if len(rt.deform.skin) > 0 {
			if old.Palette == 0 || uint64(old.Palette) > uint64(len(prev.Palettes)) {
				continue
			}
			pal := prev.Palettes[old.Palette-1]
			if pal.Count < m.joints || uint64(pal.First)+uint64(pal.Count) > uint64(len(prev.Joints)) {
				continue
			}
			pose.joints = prev.Joints[pal.First:][:m.joints]
		}
		if m.morphs != nil && m.morphs.baked != nil {
			pose.active = playActive(prev, old.Play, m.morphs.baked.clips)
		} else if m.morphs != nil && old.Morphs.Count != 0 {
			w := old.Morphs
			if uint64(w.First)+uint64(w.Count) > uint64(len(prev.Morphs)) {
				continue
			}
			var weights morphs
			packer.packWeightSet(&weights, prev.Morphs[w.First:][:w.Count], m.morphs.targets)
			pose.active = weights.data
		}
		var posed rtPoses
		if !posed.deformVertices(rt.deform, pose) {
			continue
		}
		out[i] = previousSurface{vp.Mul4(old.Transform), rt.parts[in.Submesh].corners, posed.vertices}
	}
	return out
}

func (s previousSurface) vector(pos mgl32.Vec3, triangle uint32, u, v float32, width, height, index int) mgl32.Vec2 {
	if len(s.vertices) > 0 {
		if uint64(triangle)*3+2 >= uint64(len(s.corners)) {
			return mgl32.Vec2{}
		}
		t := s.corners[triangle*3:]
		pos = s.vertices[t[0]].Vec3().Mul(1 - u - v).Add(s.vertices[t[1]].Vec3().Mul(u)).Add(s.vertices[t[2]].Vec3().Mul(v))
	}
	clip := s.transform.Mul4x1(pos.Vec4(1))
	if clip[3] <= 0 || !finite(clip[:]...) {
		return mgl32.Vec2{}
	}
	return mgl32.Vec2{(clip[0]/clip[3]+1)*.5*float32(width) - float32(index%width) - .5, (1-clip[1]/clip[3])*.5*float32(height) - float32(index/width) - .5}
}
