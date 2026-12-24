package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// probe is a room probe (decision 0017, option A): a cube captured from a
// point in a room, prefiltered like the sky into its own cube of the
// environment arrays, and box-projected when shading (§6 indoor lighting).
type probe struct {
	slot        uint32 // cube index in the environment arrays, 1..MaxProbes
	pending     bool   // to be captured at the next frame that places it
	captured    bool
	lastCapture uint64  // successful submission number
	sky         gfx.Sky // procedural lighting used by this capture
	label       string
}

func probeHandle(id gfx.ProbeID) core.Handle[probe] { return core.Handle[probe](id) }

// CreateProbe implements [gfx.Renderer].
func (r *Renderer) CreateProbe(label string) (gfx.ProbeID, error) {
	used := make([]bool, MaxProbes+1)
	for _, p := range r.probes.All() {
		used[p.slot] = true
	}
	for s := uint32(1); s <= MaxProbes; s++ {
		if !used[s] {
			return gfx.ProbeID(r.probes.Insert(probe{slot: s, pending: true, label: label})), nil
		}
	}
	return 0, fmt.Errorf("render: probe %q: all %d probe slots are in use", label, MaxProbes)
}

// CaptureProbe implements [gfx.Renderer].
func (r *Renderer) CaptureProbe(id gfx.ProbeID) error {
	p, ok := r.probes.Get(probeHandle(id))
	if !ok {
		return fmt.Errorf("%w: probe %x", gfx.ErrInvalidHandle, uint64(id))
	}
	p.pending = true
	return nil
}

// DestroyProbe implements [gfx.Renderer]. Its cube is reused by the next
// probe made.
func (r *Renderer) DestroyProbe(id gfx.ProbeID) error {
	r.invalidateResident()
	if !r.probes.Remove(probeHandle(id)) {
		return fmt.Errorf("%w: probe %x", gfx.ErrInvalidHandle, uint64(id))
	}
	return nil
}

// pendingProbes counts probes waiting for a capture, and the sky if it
// has not been captured since it changed.
func (r *Renderer) pendingProbes() int {
	n := 0
	for _, p := range r.probes.All() {
		if p.pending {
			n++
		}
	}
	if r.builtins && r.drawn && !r.shared.envReady {
		n++
	}
	return n
}

// skyOf returns the packet's sky: Environment.Sky, or a uniform sky of the
// sun's colour times its ambient when that is zero.
func skyOf(p *gfx.FramePacket) gfx.Sky {
	if s := p.Environment.Sky; s != (gfx.Sky{}) {
		return s
	}
	c := p.Sun.Color.Mul(p.Sun.Ambient)
	return gfx.Sky{Zenith: c, Horizon: c, Ground: c}
}

// environmentCaptures tracks only commands in the current submission.
// Direct IBL uploads have already reached the device independently.
type environmentCaptures struct {
	sky  bool
	room gfx.ProbeID
}

func (c environmentCaptures) finish(r *Renderer, err error) {
	if c.sky {
		if err == nil {
			r.shared.envFrame = r.stats.Frames
			r.stats.ProbeCaptures++
		} else {
			r.shared.envReady = false
		}
	}
	if c.room != 0 {
		if err == nil {
			if pr, ok := r.probes.Get(probeHandle(c.room)); ok {
				pr.lastCapture = r.stats.Frames
				pr.sky = r.shared.envSky
			}
			r.stats.ProbeCaptures++
		} else if pr, ok := r.probes.Get(probeHandle(c.room)); ok {
			pr.pending, pr.captured = true, false
		}
	}
}

// prepareEnvironment records the captures this frame needs before its
// views: the sky when it changed, and one placed probe that is pending. A
// probe capture draws the scene six times and filters the cube, so the
// pending probes are spread over frames, one a frame, in placement order
// (§15.18: a level that places eight probes must not stall one frame with
// 48 scene draws); the renderer is not settled until all are captured. A
// capture whose pipelines are still being built waits for a later frame.
func (r *Renderer) prepareEnvironment(p *gfx.FramePacket, captures *environmentCaptures) error {
	s := &r.shared
	asset := p.Environment.IBL
	var sky gfx.Sky
	if asset == nil {
		sky = skyOf(p)
	}
	period := uint64(p.Environment.SkyRefreshFrames)
	animated := asset == nil && period > 1 && (p.Environment.Daylight.SunRadius > 0 || r.air.on || r.clouds.on || r.aurora.on)
	due := !animated || r.stats.Frames+1-s.envFrame >= period
	if !s.envReady || asset != s.envIBL || (r.skyChanged(sky) || asset == nil && (!r.clouds.stamp.near(&r.clouds.captured) || !r.optics.stamp.near(&r.optics.captured) || !r.aurora.stamp.near(&r.aurora.captured))) && due {
		switchingIBL := asset != nil || s.envIBL != nil
		if asset != nil {
			if err := r.uploadIBL(asset); err != nil {
				return err
			}
		} else {
			ok, err := r.captureSky(sky)
			if err != nil {
				return err
			}
			if !ok {
				r.incomplete = true
				return nil
			}
			if s.envIBL != nil {
				s.envReady = false
				if err := r.dev.WriteTexture(s.brdf, 0, 0, s.defaultBRDF); err != nil {
					return fmt.Errorf("render: restore procedural BRDF: %w", err)
				}
				s.brdfVersion++
			}
			captures.sky = true
		}
		for _, pr := range r.probes.All() {
			if pr.captured && (switchingIBL || !animated) {
				pr.pending = true
				// Until each probe is recaptured use the new sky, not
				// a reflection from a different HDR environment.
				if switchingIBL {
					pr.captured = false
				}
			}
		}
		s.envReady, s.envSky, s.envIBL, r.air.captured = true, sky, asset, r.air.stamp
		r.clouds.captured = r.clouds.stamp
		r.clouds.stamp.drawn = r.clouds.on
		r.optics.captured = r.optics.stamp
		r.optics.stamp.drawn = r.optics.on
		r.aurora.captured = r.aurora.stamp
		r.aurora.stamp.drawn = r.aurora.on
	}
	// Explicit requests have priority. Otherwise refresh the most overdue
	// room so that a fast probe cannot starve later placements.
	selected, stale, live := -1, -1, -1
	var overdue uint64
	for i := range min(len(p.Probes), MaxProbes) {
		pl := &p.Probes[i]
		pr, ok := r.probes.Get(probeHandle(pl.Probe))
		if !ok {
			continue
		}
		if pr.pending {
			if selected < 0 {
				selected = i
			}
			continue
		}
		// Mark every stale manual probe, including those beyond this
		// frame's capture budget. Existing requests get first choice.
		if pr.captured && pr.sky != s.envSky && (!animated || pl.RefreshFrames == 0) {
			pr.pending = true
			if stale < 0 {
				stale = i
			}
			continue
		}
		elapsed := r.stats.Frames + 1 - pr.lastCapture
		interval := uint64(pl.RefreshFrames)
		if interval != 0 && elapsed >= interval && (live < 0 || elapsed-interval > overdue) {
			live, overdue = i, elapsed-interval
		}
	}
	if selected < 0 {
		selected = stale
	}
	// A scheduled room can slip one frame to avoid filtering two cubes
	// together. Never delay initial captures or explicit requests.
	if selected < 0 && (!animated || !captures.sky || overdue > 0) {
		selected = live
	}
	if selected >= 0 {
		pl := &p.Probes[selected]
		pr, _ := r.probes.Get(probeHandle(pl.Probe))
		ok, err := r.captureProbe(p, pl, pr.slot)
		if err != nil {
			return err
		}
		if !ok {
			r.incomplete = true
			return nil
		}
		pr.pending, pr.captured = false, true
		captures.room = pl.Probe
	}
	return nil
}

// uploadIBL replaces only cube zero. The remaining layers belong to
// reflection probes. A map is immutable, so the hot path compares its
// pointer and never scans the texels. Validate before the first write.
func (r *Renderer) uploadIBL(asset *ibl.Map) error {
	if asset.Size != r.cfg.ProbeSize {
		return fmt.Errorf("render: IBL size %d does not match probe size %d", asset.Size, r.cfg.ProbeSize)
	}
	if err := asset.Validate(); err != nil {
		return fmt.Errorf("render: invalid IBL: %w", err)
	}
	s := &r.shared
	// Any failed write may leave part of the previous map overwritten.
	// Requiring a full upload or capture on retry also restores the LUT
	// when the caller switches back to the procedural sky.
	s.envReady, s.envIBL = false, asset
	for mip := range asset.Specular {
		for face, data := range asset.Specular[mip] {
			if err := r.dev.WriteTexture(s.envSpec, uint32(mip), uint32(face), data); err != nil {
				return fmt.Errorf("render: IBL specular mip %d face %d: %w", mip, face, err)
			}
		}
	}
	for face, data := range asset.Irradiance {
		if err := r.dev.WriteTexture(s.envIrr, 0, uint32(face), data); err != nil {
			return fmt.Errorf("render: IBL irradiance face %d: %w", face, err)
		}
	}
	if err := r.dev.WriteTexture(s.brdf, 0, 0, asset.BRDF); err != nil {
		return fmt.Errorf("render: IBL BRDF: %w", err)
	}
	s.brdfVersion++
	return nil
}

// ready returns the pipeline for key if it can be used in this frame:
// built, or built now if it was never requested. A pipeline still being
// built in the background makes the frame incomplete; one that failed
// returns ok false and failed true.
func (r *Renderer) ready(key gfx.PipelineKey) (id gfx.PipelineID, ok, failed bool) {
	key, _ = r.readyLight(key)
	id, st := r.cache.state(key)
	switch st {
	case pipeReady:
		return id, true, false
	case pipePending:
		r.incomplete = true
		return 0, false, false
	case pipeFailed:
		return 0, false, true
	}
	if waitsForMorph(key) || key.Features&(r.morphs.custom[key.Shader]<<1) != 0 {
		r.cache.Request(key)
		r.incomplete = true
		return 0, false, false
	}
	id, err := r.cache.Get(key)
	if err != nil {
		return 0, false, true
	}
	return id, true, false
}

// readyFor is ready for a batch: a mirrored batch (a transform with a
// negative determinant reverses its triangles' winding) draws with the
// opposite face culled. Its pipeline is requested in the background the
// first time one is drawn, and the batch waits for it like any pending
// pipeline.
func (r *Renderer) readyFor(key gfx.PipelineKey, mirrored bool) (id gfx.PipelineID, ok, failed bool) {
	if mirrored {
		key = mirrorKey(key)
	}
	if key.ShadingRate {
		return r.rated(key)
	}
	if !mirrored {
		return r.ready(key)
	}
	key, _ = r.readyLight(key)
	if _, st := r.cache.state(key); st == pipeMissing {
		r.cache.Request(key)
		r.incomplete = true
		return 0, false, false
	}
	return r.ready(key)
}

// mirrorKey returns key with the other face culled.
func mirrorKey(key gfx.PipelineKey) gfx.PipelineKey {
	switch key.Cull {
	case gfx.CullBack:
		key.Cull = gfx.CullFront
	case gfx.CullFront:
		key.Cull = gfx.CullBack
	}
	return key
}

// envPipelines returns the three environment pipelines, or ok false.
func (r *Renderer) envPipelines() (sky, spec, irr gfx.PipelineID, ok bool, err error) {
	var ok1, ok2, ok3, f1, f2, f3 bool
	if r.air.on {
		sky, ok1, f1 = r.optional(r.envSkyKey())
	} else {
		sky, ok1, f1 = r.ready(r.envSkyKey())
	}
	spec, ok2, f2 = r.ready(fullscreenKey(envSpecShader, 0, hdrFormat))
	irr, ok3, f3 = r.ready(fullscreenKey(envIrrShader, 0, hdrFormat))
	if f1 || f2 || f3 {
		return 0, 0, 0, false, errBuiltinFailed
	}
	return sky, spec, irr, ok1 && ok2 && ok3, nil
}

// captureSky draws the sky into the capture cube and filters it into cube
// 0 of the environment arrays.
func (r *Renderer) captureSky(sky gfx.Sky) (bool, error) {
	skyP, spec, irr, ok, err := r.envPipelines()
	if !ok || err != nil {
		return false, err
	}
	if err := r.writeEnvUniforms(sky); err != nil {
		return false, err
	}
	s := &r.shared
	c := &r.cmds
	for face := range uint32(6) {
		c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: s.capCube, Layer: face}})
		c.SetPipeline(skyP)
		c.SetBindGroup(0, s.envSkyG)
		if r.air.on {
			c.SetBindGroup(1, r.air.envG)
		}
		c.Draw(3, 1, 0, face)
		r.captureAurora(face)
		r.captureHalo(face)
		r.captureClouds(face)
		r.captureRainbow(face)
		c.EndPass()
	}
	r.filterCapture(0, spec, irr)
	return true, nil
}

// filterCapture prefilters the capture cube into cube slot of the
// specular array (one roughness per mip) and convolves it into the
// irradiance array.
func (r *Renderer) filterCapture(slot uint32, spec, irr gfx.PipelineID) {
	s := &r.shared
	c := &r.cmds
	for mip := range r.envMips() {
		for face := range uint32(6) {
			c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: s.envSpec, Layer: slot*6 + face, Mip: mip}})
			c.SetPipeline(spec)
			c.SetBindGroup(0, s.envSpecG)
			c.Draw(3, 1, 0, face+6*mip)
			c.EndPass()
		}
	}
	for face := range uint32(6) {
		c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: s.envIrr, Layer: slot*6 + face}})
		c.SetPipeline(irr)
		c.SetBindGroup(0, s.envIrrG)
		c.Draw(3, 1, 0, face)
		c.EndPass()
	}
}

// cubeFace returns the view of cube face f from eye, and the projection
// all faces share: 90° and mirrored in X, so that the image lands in the
// face as WebGPU samples cubes. Mirroring flips the winding, so capture
// pipelines cull front faces.
func cubeFace(eye mgl32.Vec3, f int) mgl32.Mat4 {
	fwd := [6]mgl32.Vec3{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}}
	up := [6]mgl32.Vec3{{0, 1, 0}, {0, 1, 0}, {0, 0, -1}, {0, 0, 1}, {0, 1, 0}, {0, 1, 0}}
	return mgl32.LookAtV(eye, eye.Add(fwd[f]), up[f])
}

func cubeProj() mgl32.Mat4 {
	return mgl32.Scale3D(-1, 1, 1).Mul4(gfx.PerspectiveReverseZ(mgl32.DegToRad(90), 1, spotNear))
}

// captureProbe draws the scene into the capture cube from the probe's
// position, lit by the sun (with one shadow cascade over the probe's box)
// and the lights near it, without spot shadows or ambient occlusion, and
// with the sky as its own indirect light. Then it filters the cube into
// the probe's slot.
func (r *Renderer) captureProbe(p *gfx.FramePacket, pl *gfx.ProbePlacement, slot uint32) (bool, error) {
	_, spec, irr, ok, err := r.envPipelines()
	if !ok || err != nil {
		return false, err
	}
	skyPipe, ok, failed := r.ready(skyKey())
	if failed {
		return false, errBuiltinFailed
	}
	if !ok {
		return false, nil
	}
	// Every pipeline the capture draws with must be ready first.
	shadows := r.sunShadows(p)
	for _, b := range r.batches {
		m, msh, okm := r.batchObjects(b)
		if !okm {
			continue
		}
		if !m.blend {
			key := r.lightKey(r.materialShape(msh, m.capture, b))
			if b.mirrored {
				key = mirrorKey(key)
			}
			if _, pending := r.readyLight(key); pending {
				return false, nil
			}
			if _, ok, failed := r.readyFor(r.materialShape(msh, m.capture, b), b.mirrored); !ok && !failed {
				return false, nil
			}
		}
		if shadows && !m.noCast {
			if _, ok, failed := r.ready(r.meshKey(msh, m.casterKey(b.fading || r.cfg.VirtualSunShadows), b)); !ok && !failed {
				return false, nil
			}
		}
	}
	errPipe, ok, _ := r.ready(errorKey(true))
	if !ok {
		return false, nil
	}

	s := &r.shared
	c := &r.cmds
	var sunVP mgl32.Mat4
	var radius float32
	if shadows {
		center := pl.BoxMin.Add(pl.BoxMax).Mul(0.5)
		radius = pl.BoxMax.Sub(pl.BoxMin).Len()/2 + 1
		sunVP = sunMatrix(center, p.Sun.Direction.Normalize(), radius, float32(r.cfg.ShadowSize))
		var sp gpuShadowPass
		sp.ViewProj = sunVP
		sp.Encode(r.smallData[:gpuShadowPassSize])
		if err := r.dev.WriteBuffer(s.capShadowU, 0, r.smallData[:gpuShadowPassSize]); err != nil {
			return false, err
		}
		// The capture borrows the first sun cascade of the shared atlas.
		r.shadowCache.layers[0].valid = false
		clear(r.shadowCache.layers[sunPageStart : sunPageStart+4])
		c.BeginPass(gfx.RenderPassDesc{HasDepth: true, Depth: gfx.DepthAttachment{Target: s.shadowMap, Layer: 0}})
		c.SetBindGroup(0, s.capFrameG[0])
		c.SetBindGroup(1, s.capShadowG)
		r.drawCasters(sunVP, mgl32.Vec4{}, unshared(p.Sun.Channels), false)
		c.EndPass()
	}
	// Every face shades the lights that reach the probe's box, brightest
	// first, all in one cluster.
	lb := &s.capLights
	lb.reset()
	n := 0
	for _, i := range r.selectLights(p.Lights, pl.Position, nil, 0) {
		l := &p.Lights[i]
		near := mgl32.Vec3{
			min(max(l.Position[0], pl.BoxMin[0]), pl.BoxMax[0]),
			min(max(l.Position[1], pl.BoxMin[1]), pl.BoxMax[1]),
			min(max(l.Position[2], pl.BoxMin[2]), pl.BoxMax[2]),
		}
		if n == r.cfg.LocalLights {
			break
		}
		if near.Sub(l.Position).Len() > effectiveRange(l) {
			continue
		}
		lb.add(l, -1, clusterSpan{})
		n++
	}
	lb.fill()
	if err := lb.upload(r.dev); err != nil {
		return false, err
	}
	proj := cubeProj()
	size := r.cfg.ProbeSize
	for face := range 6 {
		f := &r.frame
		*f = gpuFrame{}
		r.fillCamera(p, cubeFace(pl.Position, face), proj, size, size, size, size)
		frustum := cameraFrustum(f.ViewProj, false)
		if p.Moon.Shadows {
			f.MoonColor = mgl32.Vec4{} // a room without its shadows would fill with it
		}
		f.CameraPos[3] = 1 // capturing: shade with the sky, not probes
		f.Counts[3] = uint32(r.cascades())
		if shadows {
			f.Cascades[0] = sunVP
			f.CascadeSplits[0] = 1e9
			f.CascadeTexel[0] = 2 * radius / float32(r.cfg.ShadowSize)
			f.CascadeDepth[0] = 2*radius + shadowBackoff
			f.Counts[1] = 1
			f.SunDir[3] = 1
		}
		f.Cluster = mgl32.Vec4{1, 1, 1, 0}
		f.Counts[0] = uint32(n)
		f.Encode(r.frameData[:])
		if err := r.dev.WriteBuffer(s.capFrameU[face], 0, r.frameData[:]); err != nil {
			return false, err
		}

		c.BeginPass(gfx.RenderPassDesc{
			Color:    gfx.ColorAttachment{Target: s.capCube, Layer: uint32(face)},
			HasDepth: true,
			Depth:    gfx.DepthAttachment{Target: s.capDepth},
		})
		c.SetBindGroup(0, s.capFrameG[face])
		c.SetBindGroup(1, s.capLitG)
		// The sky first, then the scene over it: a face is 64x64, so the
		// overdraw costs nothing, and the library's software backend
		// (gogpu/wgpu v0.34.9) drops much of a depth-tested sky drawn
		// after the meshes in this pass, where Vulkan, lavapipe included,
		// draws it (the probe golden caught the two disagreeing).
		c.SetPipeline(skyPipe)
		c.Draw(3, 1, 0, 0)
		for _, b := range r.batches {
			m, msh, ok := r.batchObjects(b)
			if !ok || m.blend || m.rigid && !r.batchIntersects(b, &frustum) {
				continue
			}
			pipe, ok, failed := r.readyFor(r.lightKey(r.materialShape(msh, m.capture, b)), b.mirrored)
			if failed {
				pipe, ok = errPipe, true // its winding may be wrong; it marks a failure
				if msh.extra {
					pipe, ok, _ = r.ready(msh.layout(errorKey(true)))
				}
			}
			if !ok {
				continue
			}
			c.SetPipeline(pipe)
			c.SetBindGroup(2, m.colorGroup(failed))
			if m.extra != 0 && !failed {
				c.SetBindGroup(3, m.extra)
			}
			r.drawBatch(b, msh, drawDirect)
		}
		c.EndPass()
	}
	r.filterCapture(slot, spec, irr)
	return true, nil
}
