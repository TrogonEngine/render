package render

import (
	"cmp"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/photometry"
)

// Shadow tuning. Biases are applied on the receiver side (pbr.wgsl): the
// depth bias in shadow-map depth units, the normal offset in shadow-map
// texels along the surface normal.
const (
	sunDepthBias    = 0.0015
	spotDepthBias   = 0.00002
	normalOffset    = 1.5
	cascadeOverlap  = 0.10 // blend over the last tenth of each inner split in game views
	cascadeLambda   = 0.75 // practical split: log vs uniform
	shadowBackoff   = 60   // metres of casters behind a cascade, towards the sun
	defaultShadowTo = 40   // ShadowDistance 0
	hysteresis      = 1.2  // score bonus of a light shaded last frame
	spotNear        = 0.05
	contactLength   = 0.25 // metres a contact shadow ray marches towards the sun
)

// lightSelection is the scratch of light selection, reused every frame.
type lightSelection struct {
	order  []int32
	scores []float32
}

// effectiveRange returns a light's range: Range, or where its intensity
// falls to 1% of a unit light.
func effectiveRange(l *gfx.Light) float32 {
	if l.Range > 0 {
		return l.Range
	}
	m := max(l.Color[0], l.Color[1], l.Color[2])
	return float32(math.Sqrt(float64(max(l.Intensity*m, 0) * 100)))
}

// isArea reports whether a light is a rectangle, a disc or a tube.
func isArea(l *gfx.Light) bool {
	return l.Type == gfx.LightRect || l.Type == gfx.LightDisc || l.Type == gfx.LightTube
}

// minAreaSide is the smallest side of an area light, in metres: smaller
// ones shine as that.
const minAreaSide = 1e-3

// areaFrame returns an area light's front normal and its half sides: the
// rectangle's right and up axes times half its width and height, or the
// disc's two axes times its radius. A tube's right runs to its tip and its
// up is its radius: it is at least as long as it is thick.
func areaFrame(l *gfx.Light) (front, right, up mgl32.Vec3) {
	front = mgl32.Vec3{0, -1, 0}
	if l.Direction.Len() > 0 {
		front = l.Direction.Normalize()
	}
	up = l.Up
	if up.Len() == 0 {
		up = upFor(front)
	}
	up = up.Sub(front.Mul(up.Dot(front)))
	if up.Len() < 1e-6 {
		up = upFor(front).Sub(front.Mul(upFor(front).Dot(front)))
	}
	up = up.Normalize()
	right = up.Cross(front)
	w, h := max(l.Width, minAreaSide)/2, max(l.Height, minAreaSide)/2
	if l.Type == gfx.LightDisc {
		h = w
	} else if l.Type == gfx.LightTube {
		w = max(w, h)
	}
	return front, right.Mul(w), up.Mul(h)
}

// lightReach returns the radius around a light's position that its light
// reaches: its range, past the edge of an area light.
func lightReach(l *gfx.Light) float32 {
	r := effectiveRange(l)
	if isArea(l) {
		_, right, up := areaFrame(l)
		r += right.Add(up).Len()
	}
	return r
}

// selectLights orders the packet's lights for a viewer at eye, the
// brightest there first, with a bonus for those picked last frame (picked
// holds the frame each was last picked; frame is now), ties broken by
// index; lights with no light are left out. The caller takes the first
// lights that reach its view, up to the configured budget.
func (r *Renderer) selectLights(lights []gfx.Light, eye mgl32.Vec3, picked []uint64, frame uint64) []int32 {
	s := &r.lightSel
	s.order = s.order[:0]
	if cap(s.scores) < len(lights) {
		s.scores = make([]float32, len(lights))
	}
	s.scores = s.scores[:len(lights)]
	for i := range lights {
		l := &lights[i]
		m := max(l.Color[0], l.Color[1], l.Color[2]) * l.Intensity
		if m <= 0 {
			continue
		}
		d := l.Position.Sub(eye).Len()
		score := m / (1 + d*d)
		if picked != nil && frame > 0 && picked[i] == frame-1 {
			score *= hysteresis
		}
		s.scores[i] = score
		s.order = append(s.order, int32(i))
	}
	slices.SortFunc(s.order, func(a, b int32) int {
		if c := cmp.Compare(s.scores[b], s.scores[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	return s.order
}

// fillViewFrame fills the frame uniform of a view (r.frameData) and the
// view's shadow casters.
func (r *Renderer) fillViewFrame(p *gfx.FramePacket, v *gfx.View, t *viewTargets, view int) {
	f := &r.frame
	*f = gpuFrame{}
	proj := clippedProj(v)
	vp := proj.Mul4(v.View)
	t.frustum = cameraFrustum(vp, false)
	fogSources := r.fillCamera(p, v.View, proj, t.w, t.h, t.bw, t.bh)
	if r.cfg.OrderIndependentTransparency && r.canAccumulate(p) {
		f.OpticalBlend = 1
	}
	f.OutputSize = mgl32.Vec4{float32(t.nativeW), float32(t.nativeH), 1 / float32(t.nativeW), 1 / float32(t.nativeH)}
	blurHistory := t.history.fill(f, v, r.stats.Frames+1)
	t.cascades, t.slots = 0, 0
	r.virtual.faces, r.virtual.reserved, r.virtual.collected = 0, 0, false
	// The AO pass draws ambient occlusion and the sun's contact shadows.
	contact := f.Soft[1] > 0
	t.aoOn = r.builtins && (r.ambientOcclusion(p) || contact)
	if t.aoOn {
		f.Env[3] = 1
	}
	if r.ambientOcclusion(p) {
		f.Soft[2] = 1
		if p.Environment.AO.Horizon {
			f.Soft[2] = 2
		}
	}
	if !r.builtins {
		f.Encode(r.frameData[:])
		return
	}
	// Ray tracing replaces SSAO, contact shadows and sun shadow maps: its
	// resolve writes the AO map.
	t.rtOn = r.rt.on && t.role != roleScene
	if t.rtOn {
		f.Soft[1], f.Soft[3], f.Env[3] = 0, 1, 1
		if t.indirect.on {
			f.Soft[3] = 2
		}
		t.aoOn = true
	}
	r.shadeCapsules(t)
	r.shadePlumes(v, t)
	if t.surface && r.hud.scale > 0 {
		f.Hud = r.hud.rect(t.nativeW, t.nativeH)
		f.HudOpacity = r.hud.opacity
	}
	r.fillIrradiance(p, f)
	r.fillFog(p)
	r.fillLens(p, v, t)
	r.fillPostProcess()
	t.bloomOn = !p.Environment.NoBloom && !r.opts.noBloom && t.bloomN > 0
	if t.bloomOn {
		s := p.Environment.Bloom
		if s == 0 {
			s = gfx.DefaultBloom
		}
		f.Post = mgl32.Vec4{min(max(s, 0), 1), 1 / float32(t.bloomN), float32(t.bloomUsed[0][0]), float32(t.bloomUsed[0][1])}
	}
	t.moon.cascades = 0
	sun, moon := r.sunShadows(p) && !t.rtOn, r.moonShadows(p) && r.moon.layers > 0
	if sun {
		r.fitCascades(p, v, t)
		if shafts := fogRGB(p.Environment.Fog.SunShafts); f.AirColor[3] > 0 && shafts != (mgl32.Vec3{}) {
			end := f.CascadeSplits[t.cascades-1]
			if limit := p.Environment.Fog.SunShaftDistance; limit > 0 {
				end = min(end, limit)
			}
			f.SunShafts = shafts.Vec4(end)
		}
	}
	if moon {
		if !sun {
			r.fitSlices(v, p.Moon.ShadowDistance, t)
		}
		if err := r.fitMoon(p, t); err != nil {
			r.log.Warn("render: the second directional light has no shadows", "err", err)
		}
	}
	if t.volume.pipe != 0 {
		f.CloudSteps[1], f.CloudSteps[2] = float32((t.w+1)/2), float32((t.h+1)/2)
		if h := t.volume.filter; h != nil && h.pipe != 0 {
			h.fill(f, v, r.stats.Frames+1)
		}
	}
	f.Counts[3] = uint32(r.cascades())

	// Lights, with hysteresis per view.
	t.frames++
	near := projNear(v.Proj)
	lb := &t.lb
	lb.reset()
	lb.setView(v.View, v.Proj)
	lb.selectGPU(len(p.Lights))
	var order []int32
	n := 0
	if lb.rankLights(r, t, p, near) {
		n = lb.gpu.rank.selected
	} else {
		if len(t.picked) < len(p.Lights) {
			t.picked = append(t.picked, make([]uint64, len(p.Lights)-len(t.picked))...)
		}
		// The brightest lights that reach the view, up to the view budget.
		preferred := t.picked
		if r.cfg.PixelLights > 0 {
			if len(t.favored) < len(p.Lights) {
				t.favored = append(t.favored, make([]uint64, len(p.Lights)-len(t.favored))...)
			}
			preferred = t.favored
		}
		order = r.selectLights(p.Lights, f.CameraPos.Vec3(), preferred, t.frames)
		for _, i := range order {
			l := &p.Lights[i]
			span := lightSpan(l, v.View, v.Proj, near)
			if span.empty() {
				continue
			}
			if n == r.cfg.LocalLights {
				r.stats.Lights.Overflow++
				continue
			}
			n++
			t.picked[i] = t.frames
			if n <= r.cfg.PixelLights {
				t.favored[i] = t.frames
			}
			slot := float32(-1)
			if l.Shadows && !r.opts.noShadows {
				if r.cfg.VirtualShadows {
					slot = r.requestShadow(p, t, l)
				} else if need := slotsOf(l); t.slots+need <= r.shadowSlots() {
					slot = float32(t.slots)
					r.lightSlots(l, t)
					r.stats.Lights.Shadowed++
				} else {
					r.stats.Lights.ShadowOverflow++
				}
			}
			if slot >= 0 && !r.cfg.VirtualShadows && inFog(l) {
				for j := uint32(0); j < f.FogLampCount; j++ {
					if fogSources[j] == int(i) {
						f.FogSlots[j/4][j%4] = uint32(slot) + 1
						break
					}
				}
			}
			lb.add(l, slot, span)
		}
	}
	r.stats.Lights.Lights += n
	if !lb.onGPU {
		lb.fill()
	}
	f.Cluster, f.ClusterZ = clusterGrid()
	if r.cfg.VirtualShadows {
		r.mapShadowPages(t)
	}
	// Game presets smooth specular highlights, soft shadows and AO.
	// Packet rendering and probe captures keep the reference samples.
	if r.stats.Preset != "" {
		f.ClusterZ[2] = 1
		f.ClusterZ[3] = cascadeOverlap
	}
	f.Counts[0] = uint32(n)
	if t.rtOn {
		// Raster lights keep priority and all their cluster indices. Use spare
		// slots for lights outside the frustum in the same brightness order.
		// Reflections trace visibility directly, without allocating atlas pages.
		for _, i := range order {
			if n+lb.rayOnly >= r.cfg.LocalLights {
				break
			}
			if t.picked[i] == t.frames {
				continue
			}
			l := &p.Lights[i]
			slot := float32(-1)
			if l.Shadows && !r.opts.noShadows {
				slot = 0 // ray-only record, nonnegative enables shadow tracing
			}
			lb.appendRecord(l, slot)
			lb.rayOnly++
		}
		f.RayLightCount = uint32(n + lb.rayOnly)
		if r.cfg.RayReservoirs {
			f.ReservoirBank = 1 + uint32(t.taa.write)
			if r.temporal() {
				f.ReservoirSeed = uint32(r.stats.Frames)
			}
		}
	}
	r.fillProbes(p)
	if t.role == roleScene {
		r.portalJitter(f, view)
	} else if r.temporal() {
		if r.fidelity != nil {
			f.TemporalUpscale = 2
			if r.fidelity.linear {
				f.TemporalUpscale = 3
			}
		} else if !r.fsr() && (t.w < t.nativeW || t.h < t.nativeH) {
			f.TemporalUpscale = 1
		}
		t.taa.fill(f, v, r.stats.Frames+1, r.msaa())
		if t.rtOn {
			t.taa.next.raySize = f.Viewport
			if f.TemporalWeight > 0 && t.taa.last.raySize == f.Viewport {
				f.RayHistory = 1
			}
		}
		if len(r.motion.batches)+len(r.motion.blended)+len(r.motion.particles.runs) > 0 && f.TemporalWeight > 0 {
			f.MotionActive = 1
			f.PriorView = t.taa.last.view
			f.MotionPrevious = t.taa.last.proj.Mul4(t.taa.last.view)
			if blurHistory && f.Shutter[0] == 0 {
				// A stationary camera may still see moving objects.
				f.PreviousClip = mgl32.Ident4()
				openShutter(f, v.Lens)
			}
		}
	}

	t.fogVolumes.fillFrame(r, v)
	r.clouds.fillFrame(f, r.strikes.moon)
	f.FlashInfo, f.Flashes = r.strikes.flashes()
	f.Encode(r.frameData[:])
}

// fillCamera fills the camera, sun, environment and viewport of r.frame,
// for a w by h view drawn in targets of tw by th.
func (r *Renderer) fillCamera(p *gfx.FramePacket, view, proj mgl32.Mat4, w, h, tw, th uint32) [MaxVolumetricLights]int {
	f := &r.frame
	f.PixelLights = uint32(r.cfg.PixelLights)
	f.View, f.Proj = view, proj
	f.ViewProj = proj.Mul4(view)
	f.InvProj = proj.Inv()
	f.InvViewProj = f.ViewProj.Inv()
	f.CameraPos = view.Inv().Col(3)
	f.CameraPos[3] = 0
	dir := p.Sun.Direction
	if dir.Len() > 0 {
		dir = dir.Normalize()
	}
	f.SunDir = dir.Vec4(0)
	f.SunColor = p.Sun.Color.Vec4(p.Sun.Ambient)
	f.LightExtra[0] = r.shared.images.offset
	f.LightExtra[1] = uint32(unshared(p.Sun.Channels))
	fillMoon(f, p)
	fillDaylight(f, &p.Environment)
	r.air.fillFrame(f, p)
	fillFog(f, p.Environment.Fog)
	fillWeather(f, p.Environment.Wind, p.Environment.Clouds)
	fillClimate(f, p.Environment.Climate)
	f.SmokeBox, f.SmokeSide = r.shared.smoke.box, uint32(r.cfg.SmokeGrid)
	f.TrailArea, f.TrailInfo, f.TrailLook = r.trails.place()
	r.grass.fill(f)
	f.HairInfo = r.hair.place()
	g := &r.shared.ground
	f.GroundOffset = g.offset
	f.GroundPatch, f.Storms, f.Precipitation = g.patch, g.cells, g.precipitation
	if g.patch[3] > 0 && p.Environment.Climate.Submerged == 0 {
		f.WaterLight[2] = min(1, max(0, p.Environment.Climate.PuddleReflections))
	}
	ao := p.Environment.AO
	f.AoSettings = mgl32.Vec4{orDefaultAO(ao.Radius, .6), min(4, orDefaultAO(ao.Strength, 1)), orDefaultAO(ao.Bias, .03), 0}
	if ao.ClampToEdge {
		f.AoSettings[3] = 1
	}
	f.Env = mgl32.Vec4{orOne(p.Environment.Intensity), r.exposure(p), float32(r.envMips() - 1), 0}
	f.Viewport = mgl32.Vec4{float32(w), float32(h), 1 / float32(w), 1 / float32(h)}
	f.TargetSize = mgl32.Vec4{float32(tw), float32(th), 1 / float32(tw), 1 / float32(th)}
	angle := p.Sun.Angle
	if angle == 0 {
		angle = gfx.DefaultSunAngle
	}
	f.Soft[0] = 2 * float32(math.Tan(float64(max(angle, 0))/2))
	if !r.low() && !p.Environment.NoContactShadows && r.sunShadows(p) {
		f.Soft[1] = contactLength
	}
	size := float32(r.cfg.ShadowSize)
	f.Shadow = mgl32.Vec4{1 / size, sunDepthBias, normalOffset, spotDepthBias}
	limit := r.cfg.VolumetricLights
	if limit == 0 {
		limit = MaxVolumetricLights
	}
	if r.low() {
		limit = min(limit, 4)
	}
	var reach float32
	if r.fogVolumes.on {
		reach = r.fogVolumes.reach
	}
	return fillFogLamps(f, p.Lights, limit, reach)
}

// fillProbes writes the packet's room probes into r.frame. A probe not
// captured yet points at the sky with a box so large that the projection
// changes nothing.
func (r *Renderer) fillProbes(p *gfx.FramePacket) {
	f := &r.frame
	n := min(len(p.Probes), MaxProbes)
	for i := range n {
		pl := &p.Probes[i]
		g := &f.Probes[i]
		g.CenterIntensity = pl.Position.Vec4(orOne(pl.Intensity))
		g.BoxMinLayer = pl.BoxMin.Vec4(0)
		g.BoxMax = pl.BoxMax.Vec4(0)
		if pr, ok := r.probes.Get(probeHandle(pl.Probe)); ok && pr.captured {
			g.BoxMinLayer[3] = float32(pr.slot)
		} else {
			big := mgl32.Vec3{1e6, 1e6, 1e6}
			g.BoxMinLayer = pl.Position.Sub(big).Vec4(0)
			g.BoxMax = pl.Position.Add(big).Vec4(0)
			g.CenterIntensity[3] = 1
		}
	}
	f.Counts[2] = uint32(n)
}

// encodeLight writes a light as types.wgsl's Light. An area light's type
// is 2 for a rectangle, 4 for a disc, plus 1 when it is two-sided; its
// cone holds its right half side and the length of its up one, and its
// colour the radiance that makes it as bright, straight in front, as a
// point light of its intensity: pi * intensity / area, in the units where
// a light's colour is what a white surface facing it reflects. Its shadow
// slot is its front's, the back's the next (areaFaces). A tube light is a
// two-sided rectangle with a mark (tube_geometry.wgsl) and its area is that
// of its outline from the side.
func encodeLight(g *gpuLight, l *gfx.Light, slot float32) {
	slot += float32(l.Image) / 128
	g.PositionRange = l.Position.Vec4(effectiveRange(l))
	if isArea(l) {
		front, right, up := areaFrame(l)
		typ := float32(2)
		area := 4 * right.Len() * up.Len()
		if l.Type == gfx.LightDisc {
			typ, area = 4, math.Pi*right.Len()*right.Len()
		}
		if l.Type == gfx.LightTube {
			r := up.Len()
			typ, area = 3.25, 4*(right.Len()-r)*r+math.Pi*r*r
		} else if l.TwoSided {
			typ++
		}
		g.DirectionType = front.Vec4(typ)
		g.ColorShadow = l.Color.Mul(l.Intensity * math.Pi / area).Vec4(slot)
		g.Cone = right.Vec4(up.Len())
		g.DirectionType[3] += float32(unshared(l.Channels)) / 1024
		return
	}
	dir := lightAxis(l)
	typ := float32(0)
	if l.Type == gfx.LightSpot {
		typ = 1
	}
	g.DirectionType = dir.Vec4(typ + float32(unshared(l.Channels))/1024)
	g.ColorShadow = l.Color.Mul(l.Intensity).Vec4(slot)
	co, invSpan := photometry.SpotFalloff(l)
	packed := photometry.Pack(l)
	g.Cone = mgl32.Vec4{co, invSpan, float32(packed & 65535), float32(packed >> 16)}
	if l.Projector > 0 {
		g.Cone[3] = -float32(l.Projector)
	}
}

// perspectiveShadow returns a reverse-Z perspective shadow projection
// from a light along dir with a field of view of fov, with a finite far
// plane at the light's range: the matrix, the depth terms a and b
// (distance = b / (depth + a)) and the focal length.
func perspectiveShadow(l *gfx.Light, dir mgl32.Vec3, fov float32) (vp mgl32.Mat4, a, b, fl float32) {
	return alignedShadow(l, dir, upFor(dir), fov)
}

func alignedShadow(l *gfx.Light, dir, up mgl32.Vec3, fov float32) (vp mgl32.Mat4, a, b, fl float32) {
	view := mgl32.LookAtV(l.Position, l.Position.Add(dir), up)
	fl = float32(1 / math.Tan(float64(fov)/2))
	n, fa := float32(spotNear), max(lightReach(l), spotNear*2)
	a, b = n/(fa-n), n*fa/(fa-n)
	proj := mgl32.Mat4{
		fl, 0, 0, 0,
		0, fl, 0, 0,
		0, 0, a, -1,
		0, 0, b, 0,
	}
	return proj.Mul4(view), a, b, fl
}

func lightAxis(l *gfx.Light) mgl32.Vec3 {
	if l.Direction.Len() > 0 {
		return l.Direction.Normalize()
	}
	return mgl32.Vec3{0, -1, 0}
}

// Use the same uploaded cosine as the surface, particle and fog shaders.
// Below .125 (about 83 degrees) the single projection loses its filter guard.
func cubeSpot(l *gfx.Light) bool {
	cutoff, _ := photometry.SpotFalloff(l)
	return cutoff < .125
}

// slotsOf returns how many shadow slots a light's shadows take.
func slotsOf(l *gfx.Light) int {
	switch {
	case l.Type == gfx.LightSpot:
		if cubeSpot(l) {
			return 5
		}
		return 1
	case isArea(l) && l.Type != gfx.LightTube:
		return areaFaces(l)
	}
	return 6
}

// areaShadowFOV is the field of view of an area light's shadow, around its
// front (and its back, two-sided): a Lambertian emitter sends 93% of its
// light within 75 degrees of its normal. Past it, its light is unshadowed.
const areaShadowFOV = 150 * math.Pi / 180

// areaFaces returns how many shadow faces an area light takes: its front,
// and its back when it is two-sided.
func areaFaces(l *gfx.Light) int {
	if l.TwoSided {
		return 2
	}
	return 1
}

// areaRadius returns the radius of the disc as large as an area light: how
// far its shadows soften (pbr.wgsl's slot_shadow), like a light's Radius.
func areaRadius(l *gfx.Light) float32 {
	_, right, up := areaFrame(l)
	if l.Type == gfx.LightDisc {
		return right.Len()
	}
	return 2 * float32(math.Sqrt(float64(right.Len()*up.Len())/math.Pi))
}

// cubeDirs returns the faces of a point light's shadow, in the order the
// shader's local_shadow_face picks them.
func cubeDirs() [6]mgl32.Vec3 {
	return [6]mgl32.Vec3{{1, 0, 0}, {-1, 0, 0}, {0, 1, 0}, {0, -1, 0}, {0, 0, 1}, {0, 0, -1}}
}

// lightSlots fills the next shadow slots of the view with a light's
// shadow projections: one for a spot, five for a wide spot, six for a point,
// one or two for an area light (areaFaces).
func (r *Renderer) lightSlots(l *gfx.Light, t *viewTargets) {
	eachLightFace(l, func(vp mgl32.Mat4, params mgl32.Vec4) {
		t.shadowVP[r.cascades()+t.slots] = vp
		t.shadowReach[r.cascades()+t.slots] = l.Position.Vec4(lightReach(l))
		t.shadowSkip[r.cascades()+t.slots] = unshared(l.Channels)
		r.frame.Slots[t.slots] = vp
		r.frame.SlotParams[t.slots] = params
		t.slots++
	})
}

func eachLightFace(l *gfx.Light, emit func(mgl32.Mat4, mgl32.Vec4)) {
	radius := l.Radius
	if radius == 0 {
		radius = gfx.DefaultLightRadius
	}
	add := func(vp mgl32.Mat4, a, b, fl float32) {
		emit(vp, mgl32.Vec4{a, b, fl / 2, max(radius, 0)})
	}
	if l.Type == gfx.LightTube {
		radius = areaRadius(l)
	} else if isArea(l) {
		// A perspective from the centre, softened by the light's size.
		front, _, _ := areaFrame(l)
		radius = areaRadius(l)
		add(perspectiveShadow(l, front, areaShadowFOV))
		if l.TwoSided {
			add(perspectiveShadow(l, front.Mul(-1), areaShadowFOV))
		}
		return
	}
	const faceFOV = 96 * math.Pi / 180
	if l.Type == gfx.LightSpot {
		dir := lightAxis(l)
		if !cubeSpot(l) {
			_, outer := photometry.SpotCone(l)
			add(perspectiveShadow(l, dir, min(2*outer+mgl32.DegToRad(4), mgl32.DegToRad(170))))
			return
		}
		// Align +Z with the beam. The cone ends at 90 degrees, so
		// local_shadow_face never needs a -Z map, even at the rim.
		right := dir.Cross(upFor(dir)).Normalize()
		up := right.Cross(dir)
		// Keep the edges parallel to the other two local axes. Choosing
		// world up per face would cut off corners of a tilted cone.
		add(alignedShadow(l, right, up, faceFOV))
		add(alignedShadow(l, right.Mul(-1), up, faceFOV))
		add(alignedShadow(l, up, dir, faceFOV))
		add(alignedShadow(l, up.Mul(-1), dir, faceFOV))
		add(alignedShadow(l, dir, up, faceFOV))
		return
	}
	// A little over 90 degrees, so the filter near a face's edge still
	// reads that face.
	for _, d := range cubeDirs() {
		add(perspectiveShadow(l, d, faceFOV))
	}
}

// upFor returns an up vector not parallel to dir.
func upFor(dir mgl32.Vec3) mgl32.Vec3 {
	if dir[1] > .99 || dir[1] < -.99 {
		return mgl32.Vec3{0, 0, 1}
	}
	return mgl32.Vec3{0, 1, 0}
}

func (r *Renderer) sunShadows(p *gfx.FramePacket) bool {
	return r.builtins && !r.opts.noShadows && p.Sun.Shadows && p.Sun.Direction.Len() > 0
}

func (r *Renderer) ambientOcclusion(p *gfx.FramePacket) bool {
	return !r.low() && !r.opts.noAO && !p.Environment.NoAO
}

// fitSlices splits the view's shadow distance into cascades (practical
// split) and fits each slice in a sphere: its centre, and its radius in w.
func (r *Renderer) fitSlices(v *gfx.View, far float32, t *viewTargets) {
	f := &r.frame
	n := r.cascades()
	pr := v.Proj
	near := float32(0.1)
	if pr[11] == -1 && pr[10] == 0 && pr[14] > 0 { // PerspectiveReverseZ
		near = pr[14]
	}
	if far <= 0 {
		far = defaultShadowTo
	}
	far = max(far, near*2)
	tanX, tanY := 1/pr[0], 1/pr[5]
	offX, offY := pr[8]*tanX, pr[9]*tanY // of a projection off its axis
	invView := v.View.Inv()
	size := float32(r.cfg.ShadowSize)
	prev, start := near, near
	for c := range n {
		x := float32(c+1) / float32(n)
		uni := near + (far-near)*x
		log := near * float32(math.Pow(float64(far/near), float64(x)))
		split := cascadeLambda*log + (1-cascadeLambda)*uni
		// The slice's corners in world space, and its bounding sphere.
		var corners [8]mgl32.Vec3
		var center mgl32.Vec3
		for k := range 8 {
			d := start
			if k >= 4 {
				d = split
			}
			sx, sy := float32(k&1*2-1), float32(k>>1&1*2-1)
			w := invView.Mul4x1(mgl32.Vec4{sx*tanX*d + offX*d, sy*tanY*d + offY*d, -d, 1})
			corners[k] = w.Vec3()
			center = center.Add(corners[k])
		}
		center = center.Mul(1.0 / 8)
		radius := float32(0)
		for _, cr := range corners {
			radius = max(radius, cr.Sub(center).Len())
		}
		radius = float32(math.Ceil(float64(radius)*16)) / 16
		t.slices[c] = center.Vec4(radius)
		f.CascadeSplits[c] = split
		f.CascadeTexel[c] = 2 * radius / size
		f.CascadeDepth[c] = 2*radius + shadowBackoff
		// Include the preceding map's transition in the next map's
		// caster frustum. The first transition starts relative to zero,
		// just as in sun_cascade_visibility.
		start = split
		if r.stats.Preset != "" {
			if c == 0 {
				prev = 0
			}
			start -= (split - prev) * cascadeOverlap
		}
		prev = split
	}
}

// fitCascades fits the sun's projections to the view's slices, each snapped
// to whole texels, so that shadows do not shimmer as the camera moves.
func (r *Renderer) fitCascades(p *gfx.FramePacket, v *gfx.View, t *viewTargets) {
	r.fitSlices(v, p.Sun.ShadowDistance, t)
	f, n := &r.frame, r.cascades()
	dir := p.Sun.Direction.Normalize()
	for c, s := range t.slices[:n] {
		vp := sunMatrix(s.Vec3(), dir, s[3], float32(r.cfg.ShadowSize))
		t.shadowVP[c] = vp
		t.shadowReach[c] = mgl32.Vec4{}
		t.shadowSkip[c] = unshared(p.Sun.Channels)
		f.Cascades[c] = vp
	}
	t.cascades = n
	f.Counts[1] = uint32(n)
	f.SunDir[3] = 1
}

// sunMatrix returns an orthographic reverse-Z shadow projection of the
// sphere (center, radius) along dir, snapped to whole texels of a size by
// size map.
func sunMatrix(center, dir mgl32.Vec3, radius, size float32) mgl32.Mat4 {
	eye := center.Sub(dir.Mul(radius + shadowBackoff))
	view := mgl32.LookAtV(eye, center, upFor(dir))
	depth := 2*radius + shadowBackoff // near 0, far depth
	proj := mgl32.Mat4{
		1 / radius, 0, 0, 0,
		0, 1 / radius, 0, 0,
		0, 0, 1 / depth, 0,
		0, 0, 1, 1,
	}
	vp := proj.Mul4(view)
	// Snap: move the projection so the world origin lands on a texel.
	o := vp.Mul4x1(mgl32.Vec4{0, 0, 0, 1})
	half := size / 2
	dx := float32(math.Round(float64(o[0]*half)))/half - o[0]
	dy := float32(math.Round(float64(o[1]*half)))/half - o[1]
	vp[12] += dx
	vp[13] += dy
	return vp
}

func orDefaultAO(v, fallback float32) float32 {
	if v > 0 {
		return v
	}
	return fallback
}
