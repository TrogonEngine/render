package render

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi"
)

// GIConfig controls automatic probe updates in Render. Quality selects the
// grid density. Zero settings use 64 rays, 3 hits, 32 sweeps and 32 probes/frame.
type GIConfig struct {
	Enabled                    bool
	Quality                    string
	Rays, Bounces, ProbeBudget int
	Specular                   bool
	// Sweeps sets visits per probe for a settled scene, from 1 to 32.
	// Even counts complete pairs of complementary ray sets.
	Sweeps int
	// DisableSky excludes environment light from escaped probe paths.
	DisableSky bool
	// AutoProxies simplifies dense opaque rigid meshes for bounce light
	// when a frame does not already supply an authored proxy model.
	AutoProxies bool
	// BurstProbeBudget temporarily raises the probe budget for a sweep
	// after a major lighting change. Zero keeps the usual fixed budget.
	BurstProbeBudget int
}

func (c GIConfig) normalized() (GIConfig, error) {
	if c.Quality == "" {
		c.Quality = "medium"
	}
	switch c.Quality {
	case "low", "medium", "high":
	default:
		return c, fmt.Errorf("render: invalid GI quality %q", c.Quality)
	}
	if c.Rays == 0 {
		c.Rays = 64
	}
	if c.Bounces == 0 {
		c.Bounces = 3
	}
	if c.Sweeps == 0 {
		c.Sweeps = dynamicgi.DefaultSweeps
	}
	if c.Sweeps < 1 || c.Sweeps > dynamicgi.MaxSweeps {
		return c, fmt.Errorf("render: GI requires 1–%d sweeps", dynamicgi.MaxSweeps)
	}
	if c.ProbeBudget == 0 {
		c.ProbeBudget = 32
	}
	if c.Rays < 8 || c.Rays > 4096 || c.Bounces < 1 || c.Bounces > 8 || c.ProbeBudget < 1 || c.ProbeBudget > 4096 {
		return c, fmt.Errorf("render: GI requires 8–4096 rays, 1–8 bounces and a probe budget of 1–4096")
	}
	if c.BurstProbeBudget != 0 && (c.BurstProbeBudget < c.ProbeBudget || c.BurstProbeBudget > 4096) {
		return c, fmt.Errorf("render: GI burst budget must be at least the normal budget and at most 4096")
	}
	return c, nil
}

type automaticGI struct {
	lighting        giLighting
	proxies         giProxyCache
	work            GIWork
	src             dynamicgi.Sources
	scene           *dynamicgi.Scene
	remaining       int
	warned, active  bool
	seed            *gfx.IrradianceVolume
	poseRevision    uint64
	hostDeformation bool
	lights          []gfx.Light // the packet's, and the moon
	live            map[gfx.MeshID]*liveGeometry
}

func (g *automaticGI) init() {
	if g.src.Meshes != nil {
		return
	}
	g.src.SkipStale = true
	g.src.Deform = true
	g.src.Meshes = make(map[gfx.MeshID]*gfx.MeshData)
	g.src.Materials = make(map[gfx.MaterialID]*gfx.MaterialDesc)
	g.src.Textures = make(map[gfx.TextureID]*gfx.TextureData)
}

func (g *automaticGI) stop() error {
	if g.scene != nil {
		if err := g.scene.Close(); err != nil {
			return err
		}
		g.scene = nil
	}
	g.remaining, g.active = 0, false
	g.lighting, g.work = giLighting{}, GIWork{}
	clear(g.proxies.selected)
	return nil
}

// SetDynamicGI changes probe settings between frames. Set RetainGISources
// at startup if the game lets a player turn GI on after loading the scene.
func (r *Renderer) SetDynamicGI(config GIConfig) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: change dynamic GI between frames")
	}
	c, err := config.normalized()
	if err != nil {
		return err
	}
	old := r.cfg.DynamicGI
	old.ProbeBudget = c.ProbeBudget
	old.BurstProbeBudget = c.BurstProbeBudget
	if c != old {
		if c.Enabled && r.autoGI.src.Meshes == nil {
			if r.meshes.Len() != 0 || r.materials.Len() != 0 || len(r.textures) != 0 {
				return fmt.Errorf("render: enable RetainGISources before asset upload")
			}
			r.autoGI.init()
		}
		if err := r.autoGI.stop(); err != nil {
			return err
		}
		r.autoGI.warned = false
	}
	r.cfg.DynamicGI = c
	return nil
}

// DynamicGI reports the requested settings, including resolved defaults.
func (r *Renderer) DynamicGI() GIConfig { return r.cfg.DynamicGI }

// GIProgress reports pending probes and whether automatic GI is active.
func (r *Renderer) GIProgress() (int, bool) {
	if !r.autoGI.active || r.low() {
		return 0, false
	}
	return r.autoGI.remaining, true
}

func (g *automaticGI) mesh(id gfx.MeshID, m *gfx.MeshData) {
	if g.src.Meshes == nil {
		return
	}
	// Callers may recycle every upload slice immediately upon return.
	d := &gfx.MeshData{Label: m.Label, Format: m.Format, Vertices: slices.Clone(m.Vertices), Indices: slices.Clone(m.Indices), Skin: slices.Clone(m.Skin), Submeshes: slices.Clone(m.Submeshes), Morphs: slices.Clone(m.Morphs)}
	for i := range d.Morphs {
		t := &d.Morphs[i]
		t.Vertices = slices.Clone(t.Vertices)
		t.Position = slices.Clone(t.Position)
		t.Normal = slices.Clone(t.Normal)
		t.Tangent = slices.Clone(t.Tangent)
	}
	g.src.Meshes[id] = d
	g.proxies.retain(id, m, d)
}

func (g *automaticGI) material(id gfx.MaterialID, d *gfx.MaterialDesc) {
	if g.src.Materials == nil {
		return
	}
	m := &gfx.MaterialDesc{Alpha: d.Alpha, Params: d.Params, Textures: d.Textures, NoCastShadows: d.NoCastShadows, Wind: d.Wind}
	if d.Shader == oceanShader {
		// The ocean shader stores wind parameters in BaseColor. Use its
		// deep-water body color when tracing indirect light.
		m.Params.BaseColor = mgl32.Vec4{.0015, .023, .062, 1}
	}
	// Custom formats may have no CPU sampler. Use the material factors.
	for _, tex := range []*gfx.TextureID{&m.Textures.BaseColor, &m.Textures.Emissive, &m.Textures.MetallicRoughness} {
		if g.src.Textures[*tex] == nil {
			*tex = 0
		}
	}
	g.src.Materials[id] = m
}

func (g *automaticGI) texture(id gfx.TextureID, f gfx.TextureFormat, w, h uint32, levels [][]byte) {
	if g.src.Textures == nil {
		return
	}
	// Prefer a small resident mip to bound indirect-light storage.
	for len(levels) > 1 && max(w, h) > 256 {
		levels = levels[1:]
		w, h = max(1, w/2), max(1, h/2)
	}
	t, err := GITextureData(&gfx.TextureData{Width: w, Height: h, Format: f, Mips: levels})
	if err != nil {
		return
	}
	if !f.IsCompressed() {
		t.Mips[0] = slices.Clone(t.Mips[0])
	}
	g.src.Textures[id] = t
}

// Follow authored rooms exactly. Scenes without a volume use a snapped
// camera neighborhood so sub-cell camera motion does not reset the sweep.
func giGrid(p *gfx.FramePacket, quality string) gfx.IrradianceVolume {
	var v gfx.IrradianceVolume
	if room := p.Environment.Irradiance; room != nil {
		v.Min, v.Max = room.Min, room.Max
	} else {
		var center mgl32.Vec3
		if len(p.Views) > 0 {
			view := p.Views[0].View
			if view.Det() != 0 {
				center = view.Inv().Col(3).Vec3()
			}
			for i, x := range center {
				center[i] = float32(math.Round(float64(x)/8)) * 8
			}
		}
		size := mgl32.Vec3{12, 6, 12}
		v.Min, v.Max = center.Sub(size), center.Add(size)
	}
	cells := 10
	switch quality {
	case "low":
		cells = 6
	case "high":
		cells = 16
	}
	extent := v.Max.Sub(v.Min)
	longest := max(extent[0], extent[1], extent[2], 1e-6)
	for i, span := range extent {
		v.Res[i] = 1 + max(0, int(math.Round(float64(span/longest)*float64(cells))))
		if span > 0 {
			v.Res[i] = max(2, v.Res[i])
		}
	}
	return v
}

func (r *Renderer) updateAutomaticGI(p *gfx.FramePacket) error {
	c, g := r.cfg.DynamicGI, &r.autoGI
	v := giGrid(p, c.Quality)
	if g.scene != nil {
		old := g.scene.Volume()
		if old.Min != v.Min || old.Max != v.Max || old.Res != v.Res {
			if err := g.stop(); err != nil {
				return err
			}
		}
	}
	if g.scene == nil {
		s, err := dynamicgi.NewScene(v, c.Rays, c.Bounces)
		if err != nil {
			return err
		}
		g.scene = s
		g.src.Specular = c.Specular
		g.src.Sky = !c.DisableSky
		g.src.Sweeps = c.Sweeps
	}
	g.seed = p.Environment.Irradiance
	defer func() { g.seed = nil }()
	a, src := &r.animation, g.src
	if moonLit(p) {
		// To the probes the moon is a lamp far outside the scene.
		given, away := p.Lights, float32(1000)
		at := v.Min.Add(v.Max).Mul(.5).Sub(p.Moon.Direction.Normalize().Mul(away))
		g.lights = append(append(g.lights[:0], given...), gfx.Light{Position: at, Color: p.Moon.Color, Intensity: away * away, Range: 1e6, Shadows: true})
		p.Lights = g.lights
		defer func() { p.Lights = given }()
	}
	budget := g.lighting.schedule(c, p, len(g.scene.Volume().SH))
	g.work = GIWork{ProbeBudget: budget}
	if len(p.GIProxies) != 0 {
		q, err := indirectPacket(p)
		if err != nil {
			return err
		}
		// The raster animation and live vertex streams are independent of
		// these rigid meshes. Never bind their palettes or rebuild their BVH.
		src.Positions, src.Skin, src.Deform = nil, nil, false
		g.work.Authored = len(q.Instances)
		left, err := r.UpdateSceneGI(&q, g.scene, src, budget)
		if err != nil {
			return err
		}
		p.Environment.Irradiance = q.Environment.Irradiance
		g.remaining, g.active, g.warned = left, true, false
		return nil
	}
	if a.gpu && !a.giFailed && !g.hostDeformation {
		skin, err := a.giSkin(r, p, g)
		if err != nil {
			if errors.Is(err, gfx.ErrDeviceLost) {
				return err
			}
			a.giFailed = true
		} else {
			src.Skin = skin
		}
	}
	original := p.Joints
	update := func() (int, error) {
		if a.gpu && (a.giFailed || g.hostDeformation) {
			p.Joints = a.giJoints(p, g)
		}
		instances := p.Instances
		if g.hostDeformation {
			src.Deform = false
			src.Positions = nil
			src.Skin = nil
			g.hostPositions(p)
		}
		if c.AutoProxies {
			src.Meshes = g.proxies.selectMeshes(r, p, &g.work)
		}
		left, err := r.UpdateSceneGI(p, g.scene, src, budget)
		p.Instances = instances
		p.Joints = original
		return left, err
	}
	before := a.before
	left, err := update()
	if !g.hostDeformation && errors.Is(err, gfx.ErrUnsupported) {
		// The builder or descriptor buffer exceeded this device's limits.
		// A discarded GI command list cannot provide the raster palette.
		g.hostDeformation, a.before = true, before
		a.stats.Dispatches, a.stats.GITriangles, a.stats.GIPoseDispatches = 0, 0, 0
		src.Skin = nil
		left, err = update()
	}
	if err != nil {
		return err
	}
	g.remaining, g.active, g.warned = left, true, false
	return nil
}

// Use authored light until the first visit to each cell. Keep it out of
// the solver's baseline so lights baked into the room aren't counted twice.
func seedProbe(v, seed *gfx.IrradianceVolume, i int) [4][3]float32 {
	if seed == nil {
		return v.SH[i]
	}
	src, stride := 0, 1
	for axis, n := range v.Res {
		r := seed.Res[axis]
		if r < 1 || r > gfx.MaxIrradianceProbes/stride {
			return v.SH[i]
		}
		k := r / 2
		if n > 1 {
			k = ((i%n)*(r-1) + (n-1)/2) / (n - 1)
		}
		src += k * stride
		stride *= r
		i /= n
	}
	if stride != len(seed.SH) {
		return [4][3]float32{}
	}
	return seed.SH[src]
}

// SetGIAbsorption sets per-world-unit RGB absorption for a glass material.
// Enable specular paths to include transmission. Zero clears the coefficient.
func (r *Renderer) SetGIAbsorption(id gfx.MaterialID, coefficient mgl32.Vec3) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: change absorption between frames")
	}
	src := &r.autoGI.src
	m := src.Materials[id]
	if m == nil {
		return fmt.Errorf("render: expected a retained glass material, got %d", id)
	}
	if m.Alpha != gfx.AlphaBlend || m.Params.GlassIOR < 1 || m.Params.GlassIOR > 3 {
		return fmt.Errorf("render: material %d is not transmissive glass", id)
	}
	for _, x := range coefficient {
		if !(x >= 0 && x <= math.MaxFloat32) {
			return fmt.Errorf("render: invalid glass absorption")
		}
	}
	r.invalidateResident()
	if coefficient == (mgl32.Vec3{}) {
		delete(src.Absorption, id)
		return nil
	}
	if src.Absorption == nil {
		src.Absorption = make(map[gfx.MaterialID]mgl32.Vec3)
	}
	src.Absorption[id] = coefficient
	return nil
}

// positions binds the same storage that raster and native ray jobs consume.
func (g *automaticGI) positions(id gfx.MeshID, buffer gfx.BufferID, live *liveGeometry, ignoreTint bool) {
	if g.src.Meshes == nil {
		return
	}
	if g.src.Positions == nil {
		g.src.Positions = make(map[gfx.MeshID]dynamicgi.PositionStream)
		g.live = make(map[gfx.MeshID]*liveGeometry)
	}
	g.src.Positions[id] = dynamicgi.PositionStream{Buffer: buffer, Stride: meshVertexStride, Revision: live.revision, IgnoreTint: ignoreTint}
	g.live[id] = live
}

// A host tree needs a new mesh identity only for a referenced stream whose
// geometry changed. The original packet is restored before rasterization.
func (g *automaticGI) hostPositions(p *gfx.FramePacket) {
	if len(g.live) == 0 {
		return
	}
	copied := false
	for i, in := range p.Instances {
		id := in.Mesh
		live := g.live[id]
		if live == nil {
			continue
		}
		if g.src.Positions[id].IgnoreTint {
			if !copied {
				p.Instances = slices.Clone(p.Instances)
				copied = true
			}
			p.Instances[i].Color = mgl32.Vec4{1, 1, 1, 1}
		}
		if live.giRevision == live.revision {
			continue
		}
		data := live.host()
		m := *g.src.Meshes[id]
		m.Vertices = make([]float32, len(data)/4)
		for j := range m.Vertices {
			m.Vertices[j] = readStreamFloat(data[j*4:])
		}
		g.src.Meshes[id] = &m
		live.giRevision = live.revision
	}
}

func indirectPacket(p *gfx.FramePacket) (gfx.FramePacket, error) {
	q := *p
	q.Instances, q.GIProxies = p.GIProxies, nil
	q.Joints, q.Palettes, q.Morphs, q.Plays = nil, nil, nil, nil
	for i := range q.Instances {
		proxy := &q.Instances[i]
		if proxy.Palette != 0 || proxy.Morphs.Count != 0 || proxy.Play != 0 {
			return gfx.FramePacket{}, fmt.Errorf("render: GI proxy %d must be rigid", i)
		}
	}
	return q, nil
}
