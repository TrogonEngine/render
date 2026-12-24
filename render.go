// Package render is the engine renderer (§6): an ordered pass list, a
// pipeline cache, deferred deletion of GPU objects, reverse-Z depth and
// offscreen views read back as pixels, and the built-in passes of M2:
// cascaded and spot shadow maps, a depth prepass, screen-space ambient
// occlusion, metallic-roughness PBR into a linear HDR target, image-based
// lighting from a procedural sky and box-projected room probes, the sky,
// and ACES tone mapping.
//
// It renders on any [gfx.Device]. The device comes from a backend plugin
// (plugins/render/wgpu or plugins/render/null) through the [gfx.CapDevice]
// capability, so the backend is chosen in the composition root and this
// package never imports it. The renderer consumes a [gfx.FramePacket]; it
// never reads the world.
//
// The GPU structs and bind-group layouts in gpu_gen.go are generated from
// the WGSL in shaders/ by tools/gpugen (go generate); a test fails when
// they drift.
package render

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"
	"unsafe"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// DefaultFramesInFlight is how many frames the GPU may work on before the
// renderer waits. Stage A renders in the simulation's loop, so two is
// enough; pipelined rendering would raise it to three (§5.2).
const DefaultFramesInFlight = 2

// DefaultDeferredBytes is the default bound on the memory waiting in
// deferred deletion: a few frames of 4K render targets.
const DefaultDeferredBytes = 512 << 20

// Defaults of [Config].
const (
	DefaultShadowSize = 1024
	DefaultCascades   = 3
	DefaultProbeSize  = 64
	// MaxProbes is how many room probes can exist at once; a packet
	// places at most this many.
	MaxProbes = 8
	// DefaultLocalLights is the camera and reflection capture budget
	// when Config.LocalLights is zero.
	DefaultLocalLights = 256
	// MaxLights is the largest local light budget. Each cluster's u32
	// presence mask selects up to 32 words of 32 lights each.
	MaxLights = 1024
	// MaxShadowSlots matches the fixed projection array in the frame uniform.
	// It is also the default atlas depth for virtual shadows.
	MaxShadowSlots = len(gpuFrame{}.Slots)
	// MaxVolumetricLights bounds local scattering evaluations per fog step.
	MaxVolumetricLights = len(gpuFrame{}.FogLamps)
	// MaxVirtualShadowLayers fits four pages per layer in a 64-bit mask.
	MaxVirtualShadowLayers = 16
	maxCascades            = 4
)

// Config configures a Renderer.
type Config struct {
	// SmokeGrid enables a cubic desktop GPU fluid volume (8..64 voxels
	// per axis). Zero skips allocation and compute pipeline creation.
	SmokeGrid int
	// VolumeMemory bounds the GPU memory of gfx.Volume grids and of the
	// simulations of NewSmoke and NewLiquid, in bytes. Zero is 256 MB, of
	// which none is used before the first of them.
	VolumeMemory uint64
	// GroundGrid reserves one square catchment (2..512 samples per side).
	// Zero leaves the ground simulation off. Storms work independently.
	GroundGrid int
	// TrailGrid is the number of cells a side of the map of ground tracks
	// ([gfx.TrailField]): a power of two from 128 to 4096, and 0 is
	// [DefaultTrailGrid]. The first field makes the map, with 8 bytes a cell.
	TrailGrid int
	// GrassGrid is the number of cells a side of the map of bent plants
	// ([gfx.GrassField]): a power of two from 32 to 1024, and 0 is
	// [DefaultGrassGrid].
	GrassGrid int
	// HairGrid is how many cells a side a gfx.HairVolume has: 32, 64 or 128.
	// Zero means DefaultHairGrid.
	HairGrid int
	// RayReservoirs samples many-light reflections and filters the result.
	// Temporal AA enables reuse across frames. Adds 32 bytes per trace cell.
	RayReservoirs bool
	// Projectors are immutable image and IES distributions for raster lighting.
	Projectors []*Projector
	DynamicGI  GIConfig
	// LightImages are the colour pictures and flipbooks that lights send out
	// ([gfx.Light.Image]): up to 63, and 64 MiB with their blurred levels,
	// a third more than the frames at 4 bytes a texel.
	LightImages []*LightImage
	// RetainGISources keeps mesh, texture and material inputs for live GI switching.
	RetainGISources    bool
	Upscaler           Upscaler
	TemporalAtmosphere bool
	// AntiAliasing overrides the preset. The zero value preserves the
	// original sample count and never filters the resolved image. Use
	// AAAuto to enable FXAA on otherwise single-sampled views.
	AntiAliasing AntiAliasing
	// MaterialAnisotropy controls texture clarity at shallow angles. Values
	// from 2 to 16 request hardware filtering on supported devices.
	MaterialAnisotropy uint16
	// SampleCoverage uses the four MSAA samples for alpha cutouts and
	// crossfades in lit materials and participating custom shaders.
	// It has no effect on single-sampled passes.
	SampleCoverage bool
	// SampleAtmosphere separates foreground and background fog at MSAA
	// edges. Only active at native resolution with four scene samples.
	SampleAtmosphere bool
	// ResolutionScale scales scene passes only. Zero aliases native (1).
	// Half and three-quarter sizes round up to whole pixels.
	// A scale of 2 shades four subpixels per output pixel, including fog
	// and lens effects. HUD and readback stay at the requested size.
	ResolutionScale float32
	// AdaptiveFrameBudget enables asynchronous GPU timing and dynamic
	// resolution on supported devices. Zero leaves the scale fixed.
	AdaptiveFrameBudget time.Duration
	FramesInFlight      int // 0 means DefaultFramesInFlight
	// DeferredBytes bounds the memory waiting in deferred deletion: past
	// it, a frame waits for the GPU to free the oldest objects first. 0
	// means DefaultDeferredBytes.
	DeferredBytes uint64
	Display       Display
	ToneCurve     ToneCurve         // empty means ToneACES
	ColorFormat   gfx.TextureFormat // offscreen view outputs; 0 means RGBA8Unorm
	MaxVariants   int               // per shader; 0 means DefaultMaxVariants
	Logger        *slog.Logger      // nil means slog.Default()
	// NoBuiltinPasses leaves out the built-in passes: registered passes
	// then draw straight onto each view's output and depth, as in M1.
	NoBuiltinPasses bool
	// NoOpaquePass is the M1 name of NoBuiltinPasses.
	NoOpaquePass bool
	// ShadowSize is the side of each shadow map in texels; 0 means
	// DefaultShadowSize.
	ShadowSize uint32
	// Cascades is the number of sun shadow cascades, 1 to 4; 0 means
	// DefaultCascades.
	Cascades int
	// ProbeSize is the side of the environment and room-probe cube faces;
	// 0 means DefaultProbeSize.
	ProbeSize uint32
	// VRAMBudget is the VRAM budget in bytes, counting everything the
	// renderer allocated (RenderStats.Memory). Zero disables the user cap.
	// The device heap limit, when reported, still applies. Texture
	// uploads over it drop their top mip levels (§6 streaming budget).
	VRAMBudget uint64
	// Include resolves #include names that are not the renderer's own
	// WGSL files.
	Include IncludeFunc
	// NoOcclusionCulling turns off occlusion culling of meshlets against
	// the view's depth pyramid; frustum and normal-cone culling stay.
	NoOcclusionCulling bool
	// NoInstanceCulling disables early camera rejection of rigid meshes
	// and billboards. Batch, shadow and meshlet culling are independent.
	NoInstanceCulling bool
	// SeparateShadowCasters keeps offscreen rigid casters in their own
	// batches for single-camera views. It reduces vertex work in mixed
	// batches at the cost of extra shadow draws and less stable uploads.
	SeparateShadowCasters bool
	// VirtualShadows pages local light shadows on demand. Sun cascades
	// keep their usual resolution. The default uses fixed full-size maps.
	VirtualShadows bool
	// LocalShadowLayers reserves full-size depth layers in addition to the
	// sun cascades. Each holds four pages with VirtualShadows, or a single
	// face otherwise. Zero uses MaxShadowSlots. Values up to
	// MaxVirtualShadowLayers require virtual shadows when they exceed
	// MaxShadowSlots. Low uses at most four layers.
	LocalShadowLayers int
	// WindShadowFrames staggers local updates caused only by wind in
	// rooted foliage over up to four submissions. Zero or one updates
	// every frame. Translations, the sun and new light poses stay immediate.
	WindShadowFrames uint32
	// VirtualSunShadows caches four independently refreshed quadrants of
	// each directional cascade. Requires an even shadow map resolution.
	VirtualSunShadows bool
	// GPUShadowCulling compacts large caster batches on the GPU before each
	// shadow layer. GPUShadowInvalidation also includes small draws.
	GPUShadowCulling bool
	// GPUShadowInvalidation lets compute decide which maps and pages to
	// refresh for eligible single-view GPU shadow batches on Vulkan.
	GPUShadowInvalidation bool
	// GPUInstances keeps eligible batches on the GPU and
	// compacts visible instances into indirect camera draws on supported
	// devices. Unsupported scenes use the regular draw path.
	GPUInstances bool
	// AdaptiveInstances enables automatic selection of GPU camera culling.
	// GPUInstances forces GPU culling for all eligible batches.
	AdaptiveInstances bool
	// RedrawOnChange compares scene publications, patches sparse changes
	// and reuses settled output. Pair it with window.Config.RedrawOnChange
	// to request a swapchain image only when a frame is needed.
	RedrawOnChange bool
	// LocalLights limits point and spot lights per view and reflection
	// capture. Zero uses DefaultLocalLights. Values 1 to MaxLights select
	// the brightest lights in range. Shadow slots have a separate budget.
	LocalLights int
	// PixelLights caps local-light evaluations per surface, decal or
	// particle fragment. Zero evaluates the entire cluster.
	PixelLights int
	// VolumetricLights limits the number of beams in a fog step. Zero uses
	// MaxVolumetricLights. Low evaluates at most four. Shadow maps still
	// share LocalShadowLayers with surface lighting.
	VolumetricLights int
	// TransparentShadows uses stable alpha coverage in raster shadow maps.
	TransparentShadows bool
	// OrderIndependentTransparency accumulates optical depths of overlapping
	// built-in surfaces and particles in a fixed-size HDR target per view.
	OrderIndependentTransparency bool
	// GPUClusters bins lights in compute on supported desktop GPUs for
	// perspective views of packets with at least 64 local lights.
	GPUClusters bool
	// NoShadowCache forces a redraw of every shadow layer, including
	// scenes with unchanged geometry and poses with identical light projections.
	NoShadowCache bool
	// Preset selects the initial quality policy (Low, Default or High).
	// Leave it empty to use the environment's per-frame lighting policy.
	Preset string
	// DisableRayTracing skips building mesh acceleration structures and
	// ignores ray tracing requests, including those from quality presets.
	DisableRayTracing bool
	// HardwareRayQueries opts into native traversal when the device
	// supports it. Scene updates are queued ahead of the tracing pass.
	// Ray tracing must also be enabled on the packet or quality preset.
	HardwareRayQueries bool
	// PixelGI traces indirect diffuse light for every pixel while ray
	// tracing is on, instead of taking it from the sky or an irradiance
	// volume. It takes about 36 bytes of GPU memory per pixel of a view's
	// scene resolution. See docs/pixel-gi.md.
	PixelGI bool
	// GeometryStreaming and VirtualTextures opt scene assets into paged uploads.
	GeometryStreaming, VirtualTextures bool
	// AutoInstanceIndex builds a background spatial index for large,
	// mostly off-camera packets with stable instance ordering.
	AutoInstanceIndex bool
	// RigidShaders lists custom materials whose vertex stage preserves
	// mesh bounds and the standard model transform, including on reload.
	// These programs can use static batches and early camera culling.
	RigidShaders []string
	// TargetBucket is the size step, in pixels, that a view's render
	// targets are allocated in (see targets.go): 0 means
	// DefaultTargetBucket, 1 sizes them to the view exactly.
	TargetBucket uint32
	// NoBackgroundPrewarm leaves the built-in passes' pipelines to be
	// built when first drawn, inside that frame. By default New queues
	// them for the background builder (§15.18: the first mesh drawn must
	// not compile the depth and PBR pipelines in a frame); until they are
	// built, what needs them is left out and the frame is not settled.
	// PrewarmBuiltins builds them at once either way.
	NoBackgroundPrewarm bool
	// DisplacementTriangles is the most triangles that all displaced
	// surfaces of a frame are cut into ([gfx.SurfaceGraph.Displacement]);
	// over it, they are cut more coarsely. Zero is DefaultDisplacementTriangles
	// and a negative value draws them flat. A triangle takes about 40 bytes.
	DisplacementTriangles int
	// MaterialTextures puts plain materials in one table with room for this
	// many pictures, up to MaxMaterialTextures, on a device with
	// gfx.FeatureBindlessTextures. Copies of a mesh that differ only in the
	// material are then one draw. Zero, or another device, draws each
	// material by itself. See docs/material-table.md.
	MaterialTextures int
	// AsyncCompute moves liquids on the device's second queue, beside the
	// drawing of the frame, on a device with gfx.FeatureAsyncCompute. They
	// are drawn one frame late then. See docs/liquids.md for what it
	// gains, which is little on an RTX 3070 Ti.
	AsyncCompute bool
	// AdaptiveShading, above zero, runs the materials of the opaque scene
	// once for up to 4x4 pixels in the parts of a view where the last frame
	// had little contrast or moves, on a device with
	// gfx.FeatureVariableRateShading. The number is the error that may go
	// unseen, as a share of the brightness around it: try
	// DefaultAdaptiveShading. Edges and alpha masks stay sharp. See
	// docs/shading-rate.md.
	AdaptiveShading float32
}

type mesh struct {
	deformation *DeformationStream
	cloth       *Cloth
	ripples     *rippleField
	sea         *oceanSea
	storage     bool
	dynamic     bool // vertex buffer can change after upload
	cut         bool // a relief, whose triangles change (displace.go)
	extra       bool // the vertices have a second UV set and colors (extraLayout)
	joints      uint32
	morphs      *meshMorphs // nil without morph targets
	vbuf, ibuf  gfx.BufferID
	submeshes   []gfx.IndexRange // at least one
	// levels are the mesh's levels of detail, level 0 the full mesh;
	// empty without LODs or meshlets.
	levels []meshLevel
	center mgl32.Vec3 // bounding sphere, for level selection and shadow culling
	radius float32
	half   mgl32.Vec3 // local box half extents for shadow cache updates
	// drawHead is the first of this mesh's draw groups in the frame whose
	// drawGroups epoch is drawEpoch.
	drawEpoch uint64
	drawHead  int32
	drawCount uint8
}

func meshHandle(id gfx.MeshID) core.Handle[mesh] { return core.Handle[mesh](id) }

type batch struct {
	cameraSlot               uint32 // one-based visible instance draw, zero for direct draws
	casterSlot               uint32 // one-based indirect draw slot, zero for CPU culling
	shadowOnly               bool
	fading                   bool
	extraIndices, extraParts uint32 // adjacent opaque parts, depth and shadows only
	mesh                     gfx.MeshID
	material                 gfx.MaterialID
	submesh                  uint32
	lod                      uint8
	mirrored                 bool // the instances' transforms have a negative determinant
	morphed                  bool // the instances have active morph targets
	first, count             uint32
	job                      int32 // the first cull job of its instances, or -1
}

// Renderer implements [gfx.Renderer]. Its methods are called from one
// goroutine (the render thread), except Pipelines().Request.
type Renderer struct {
	variants                  map[string]deformationProgram
	adapter                   TemporalAdapter
	fidelity                  *fidelityProvider
	reference                 [2]gfx.PipelineID
	neural                    neuralPipelines
	effects                   effectPipeline
	feedback                  feedbackPipeline
	clusterCompute            clusterPipeline
	shadowCache               shadowCache
	virtual                   virtualShadow
	autoGI                    automaticGI
	virtualTexturesRegistered bool
	profile                   func(PassSample)
	captureProfile            *frameProfile
	adaptive                  *adaptiveQuality
	gpuCasters                gpuCasterStream
	motion                    motionStream
	cloths                    clothPipelines
	oceanRegistered           bool
	shadowOnly                []bool
	autoScale                 bool
	allSettings               bool // PrewarmSettings was called
	opts                      playerOptions
	post                      postSettings
	look                      lookState
	aa                        AntiAliasing
	jointData                 []byte
	jointScratch              []byte
	animation                 posePlayback
	scenes                    sceneState
	viewCache                 residentViewCache
	resident                  residentInstances
	morphs                    morphs
	extras                    vertexExtras
	lightExtras               lightExtras
	displaced                 displacements
	trails                    trailField
	grass                     grassField
	hair                      hairVolumes
	moon                      moonShadows
	cull                      cullState   // cluster culling
	quadLayers                []quadLayer // per-view depth and layer when meshes and particles overlap
	quadOrder                 []quadDepth
	quadRuns                  []quadRun                     // this frame's draws, view by view
	particles                 map[gfx.ParticleShader]string // particle shader to program
	looks                     particleLooks                 // textures, atlases, flipbooks and softness of the looks
	instLOD                   []uint8                       // each instance's level this frame
	mirror                    []bool                        // each instance's transform mirrors (negative determinant) this frame
	outlines                  outlineState
	spheres                   []mgl32.Vec4 // each instance's world bounding sphere this frame
	rt                        rtScene      // ray tracing
	pixelGI                   pixelGIPipelines
	path                      pathPipelines
	caustics                  causticPipelines
	dispersion                bool    // the packet's GlassDispersion
	gi                        giState // the irradiance volume
	decals                    decalState
	dev                       gfx.Device
	limits                    gfx.Limits
	cfg                       Config
	log                       *slog.Logger
	cache                     *pipelineCache
	builtins                  bool

	passes   passList
	deletion deletionQueue
	inFrame  bool
	closed   bool

	lay           layouts
	pendingMeshes map[*MeshUpload]struct{}
	meshes        core.Arena[mesh]
	materials     core.Arena[material]
	defMat        material
	textures      map[gfx.TextureID]gfx.TextureFormat // original formats, even after BC fallback
	probes        core.Arena[probe]
	views         []viewTargets
	lod           lodViews // level selection over every view, per frame
	hud           surfaceHUD
	shared        shared
	cur           *viewTargets // the view being encoded

	surf      gfx.SurfaceDevice // nil when the device cannot draw to a window
	frameSurf struct {
		acquired, ok bool
		tex          gfx.SurfaceTexture
	}

	instBuf                    gfx.BufferID
	instCap                    uint32 // instances
	instLowFrames, instLowPeak uint32
	instData                   []byte
	instValid                  int // bytes mirrored in the current GPU buffer
	index                      autoIndex
	order                      []int32
	draws                      drawGroups // groups r.order by draw state, rebuilt each frame
	batches                    []batch
	blended                    []batch
	transparent                []transparentDraw
	depthBatches               []batch
	table                      materialTable
	casters                    casterStream

	cmds      gfx.CommandList
	ctx       gfx.PassContext
	frame     gpuFrame
	frameData [gpuFrameSize]byte
	smallData [gpuEnvPassSize]byte
	lightSel  lightSelection
	inflight  []gfx.SubmissionIndex
	last      gfx.SubmissionIndex
	stats     gfx.RenderStats

	// Settling (§6 render.settled).
	revision   uint64 // newest packet revision drawn
	drawn      bool   // a frame has been submitted
	incomplete bool   // the frame being drawn left something out
	lastIncomp bool   // the last submitted frame did
	capsules   capsuleState
	air        airState
	fogVolumes fogState
	clouds     cloudState
	strikes    strikeState
	optics     opticsState
	aurora     auroraState
	plumes     plumeState
	liquids    liquidState
	rates      rateState
	rayLights  rayLightExtras
	live       liveTextures
	portals    portalState
}

var _ gfx.Renderer = (*Renderer)(nil)

// New creates a renderer on dev. The renderer does not own dev: Close
// frees what the renderer created, and the device plugin closes the device.
func New(dev gfx.Device, cfg Config) (*Renderer, error) {
	if cfg.MaterialAnisotropy > 16 {
		return nil, fmt.Errorf("render: MaterialAnisotropy must be at most 16")
	}
	giConfig, err := cfg.DynamicGI.normalized()
	if err != nil {
		return nil, err
	}
	cfg.DynamicGI = giConfig
	if cfg.VolumetricLights < 0 || cfg.VolumetricLights > MaxVolumetricLights {
		return nil, fmt.Errorf("render: invalid VolumetricLights %d", cfg.VolumetricLights)
	}
	if cfg.PixelLights < 0 || cfg.PixelLights > MaxLights {
		return nil, fmt.Errorf("render: invalid PixelLights %d", cfg.PixelLights)
	}
	if cfg.LocalLights < 0 || cfg.LocalLights > MaxLights {
		return nil, fmt.Errorf("render: LocalLights must be between 0 and %d, got %d", MaxLights, cfg.LocalLights)
	}
	if cfg.LocalLights == 0 {
		cfg.LocalLights = DefaultLocalLights
	}
	if cfg.DeferredBytes == 0 {
		cfg.DeferredBytes = DefaultDeferredBytes
	}
	if cfg.FramesInFlight <= 0 {
		cfg.FramesInFlight = DefaultFramesInFlight
	}
	if cfg.Display == (Display{}) {
		cfg.Display = Display{PaperWhite: 203, Peak: 1000, UI: 160}
	}
	if err := cfg.Display.validate(); err != nil {
		return nil, err
	}
	if cfg.ToneCurve == "" {
		cfg.ToneCurve = ToneACES
	}
	if err := cfg.ToneCurve.validate(); err != nil {
		return nil, err
	}
	if cfg.ColorFormat == gfx.FormatUndefined {
		cfg.ColorFormat = gfx.FormatRGBA8Unorm
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.ShadowSize == 0 {
		cfg.ShadowSize = DefaultShadowSize
	} else if cfg.ShadowSize < 2 {
		cfg.VirtualShadows = false // A single texel cannot be subdivided.
	}
	// A one-texel map forces the fixed path. Validate the selected backend
	// before allocating resources so fixed projections always fit gpuFrame.
	layerLimit := MaxShadowSlots
	if cfg.VirtualShadows {
		layerLimit = MaxVirtualShadowLayers
	}
	if cfg.LocalShadowLayers < 0 || cfg.LocalShadowLayers > layerLimit {
		return nil, fmt.Errorf("render: LocalShadowLayers must be between 0 and %d, got %d", layerLimit, cfg.LocalShadowLayers)
	}
	if cfg.LocalShadowLayers == 0 {
		cfg.LocalShadowLayers = MaxShadowSlots
	}
	if cfg.ShadowSize%2 != 0 {
		cfg.VirtualSunShadows = false
	}
	if cfg.Cascades <= 0 {
		cfg.Cascades = DefaultCascades
	}
	cfg.Cascades = min(cfg.Cascades, maxCascades)
	if cfg.ProbeSize == 0 {
		cfg.ProbeSize = DefaultProbeSize
	}
	if err := cfg.validateUpscaler(); err != nil {
		return nil, err
	}
	autoScale := cfg.ResolutionScale == 0
	switch cfg.ResolutionScale {
	case 0:
		cfg.ResolutionScale = 1
	case .5, .75, 1, 2:
	default:
		return nil, fmt.Errorf("render: resolution scale must be 0.5, 0.75, 1 or 2")
	}
	if cfg.ResolutionScale != 1 && (cfg.NoBuiltinPasses || cfg.NoOpaquePass) {
		return nil, fmt.Errorf("render: resolution scaling requires the built-in tone mapper")
	}
	if cfg.TargetBucket == 0 {
		cfg.TargetBucket = DefaultTargetBucket
	}
	caps := dev.Caps()
	aa, err := resolveAA(cfg.AntiAliasing, "", caps.Backend)
	if err != nil {
		return nil, err
	}
	if aa != AAOff && (cfg.NoBuiltinPasses || cfg.NoOpaquePass) {
		return nil, fmt.Errorf("render: anti-aliasing requires built-in passes")
	}
	r := &Renderer{aa: aa, autoScale: autoScale, dev: dev, limits: caps.Limits, cfg: cfg, log: cfg.Logger, textures: make(map[gfx.TextureID]gfx.TextureFormat)}
	if err := r.checkSharedLimits(); err != nil {
		return nil, err
	}
	if cfg.DynamicGI.Enabled || cfg.RetainGISources {
		r.autoGI.init()
	}
	r.cfg.RigidShaders = slices.Clone(cfg.RigidShaders)
	r.builtins = !cfg.NoBuiltinPasses && !cfg.NoOpaquePass
	r.surf, _ = dev.(gfx.SurfaceDevice)
	r.variants = deformationPrograms()
	r.cache = newPipelineCache(dev, r.log, cfg.MaxVariants, cfg.Include)
	r.cache.sampleCoverage = cfg.SampleCoverage
	if err := r.init(); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	if cfg.Preset != "" {
		if err := r.SetPreset(cfg.Preset); err != nil {
			return nil, errors.Join(err, r.Close())
		}
	}
	if cfg.AdaptiveFrameBudget != 0 {
		if err := r.startAdaptive(); err != nil {
			return nil, errors.Join(err, r.Close())
		}
	}
	if r.builtins && !cfg.NoBackgroundPrewarm {
		r.cache.Request(r.BuiltinKeys()...)
	}
	return r, nil
}

func (r *Renderer) init() error {
	if err := r.lay.create(r.dev); err != nil {
		return fmt.Errorf("render: layouts: %w", err)
	}
	disc, _ := builtinFile("particle_disc.wgsl")
	if err := r.cache.registerBuiltin(r.particleProgram(quadShader, disc)); err != nil {
		return err
	}
	if err := r.cache.registerBuiltin(r.particleMotionProgram(disc)); err != nil {
		return err
	}
	hot, ok := r.heatParticleProgram()
	if !ok {
		return errors.New("render: the particles' shader has changed under heat.go")
	}
	if err := r.cache.registerBuiltin(hot); err != nil {
		return err
	}
	for _, b := range builtinPrograms() {
		text, ok := builtinFile(b.file)
		if !ok {
			return fmt.Errorf("render: built-in shader %s is missing", b.file)
		}
		p := &gfx.ShaderProgram{Name: b.name, WGSL: text, Features: b.features,
			VertexEntry: b.vertex, FragmentEntry: b.fragment, BindGroupLayouts: b.groups(&r.lay)}
		if b.mesh {
			p.VertexLayouts = meshLayouts(b.name, programLayout(b.name), false)
		} else if b.name == decalShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{decalLayout()}
		} else if b.name == portalShader || b.name == portalDepthShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{portalVertexLayout()}
		} else if b.name == fogVolumeShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{fogVolumeLayout()}
		} else if b.name == boltShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{boltLayout()}
		} else if b.name == capsuleShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{capsuleVertexLayout()}
		} else if b.name == plumeShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{plumeVertexLayout()}
		} else if b.name == liquidNearShader || b.name == liquidThickShader {
			p.VertexLayouts = [][]gfx.VertexBufferLayout{liquidVertexLayout()}
		}
		if b.name == motionShader {
			if err := r.cache.registerBuiltin(streamMotionProgram(*p)); err != nil {
				return err
			}
		}
		if b.mesh && b.name != errorShader {
			if err := r.registerSkin(*p); err != nil {
				return err
			}
		}
		if err := r.cache.registerBuiltin(p); err != nil {
			return err
		}
	}
	if err := r.grass.create(r, 1); err != nil {
		return fmt.Errorf("render: %w", err)
	}
	if err := r.startTable(); err != nil {
		return err
	}
	if err := r.startRates(); err != nil {
		return err
	}
	if err := r.createShared(); err != nil {
		return fmt.Errorf("render: %w", err)
	}
	if r.builtins {
		if err := r.looks.create(r); err != nil {
			return fmt.Errorf("render: %w", err)
		}
		for _, e := range []struct {
			order gfx.PassOrder
			pass  gfx.Pass
		}{
			{gfx.PassShadow, shadowPass{r}},
			{passDepth, depthPrepass{r}},
			{passAO, ssaoPass{r}},
			{passRT, rtPass{r}},
			{passCapsules, capsulePass{r}},
			{passPlumeLight, plumeLightPass{r}},
			{passPlumeShadow, plumeShadowPass{r}},
			{passPath, pathPass{r}},
			{passCaustics, causticPass{r}},
			{passCausticsAdd, causticAddPass{r}},
			{passPathResolve, pathResolvePass{r, 0}},
			{passPathGlass, pathResolvePass{r, pathResolveGlass}},
			{passCull, cullPass{r}},
			{passShadingRate, shadingRatePass{r}},
			{gfx.PassOpaque, opaquePass{r}},
			{passDecals, decalPass{r}},
			{passFogVolumes, fogVolumePass{r}},
			{passSkyAir, skyAirPass{r}},
			{gfx.PassSky, skyPass{r}},
			{passSkyVeil, skyVeilPass{r}},
			{passClouds, cloudPass{r}},
			{passClouds, auroraPass{r}},
			{passClouds, opticsPass{r, false}},
			{passCloudDraw, cloudDrawPass{r}},
			{passCloudDraw, opticsPass{r, true}},
			{passBolts, boltPass{r}},
			{passFog, fogPass{r}},
			{passFogDraw, fogDrawPass{r}},
			{passLiquid, liquidPass{r}},
			{passParticleDepth, particleDepthPass{r}},
			{gfx.PassTransparent, effectPass{r}},
			{gfx.PassTransparent, transparentPass{r}},
			{gfx.PassTransparent, quadPass{r}},
			{gfx.PassTransparent, effectDrawPass{r}},
			{gfx.PassPost, lensPass{r}},
			{gfx.PassPost, bloomPass{r}},
			{gfx.PassPost, tonemapPass{r}},
		} {
			if err := r.passes.add(e.order, e.pass); err != nil {
				return err
			}
		}
	}
	return nil
}

// Orders of the built-in passes between the shadow and opaque slots.
const (
	passDepth gfx.PassOrder = 180
	passAO    gfx.PassOrder = 190
	passRT    gfx.PassOrder = 191
	passCull  gfx.PassOrder = 170
)

// Caps implements [gfx.Renderer].
func (r *Renderer) Caps() gfx.Caps { return r.dev.Caps() }

// Device implements [gfx.Renderer].
func (r *Renderer) Device() gfx.Device { return r.dev }

// FrameLayout implements [gfx.Renderer]. Its uniform is the Frame struct
// of shaders/types.wgsl; a pass's shader can #include "frame.wgsl".
func (r *Renderer) FrameLayout() gfx.BindGroupLayoutID { return r.lay.frame }

// RegisterPass implements [gfx.Renderer].
func (r *Renderer) RegisterPass(order gfx.PassOrder, p gfx.Pass) error {
	if r.inFrame {
		return errors.New("render: RegisterPass inside a frame")
	}
	if r.sceneScale() != 1 && order >= gfx.PassPost {
		if pass, ok := p.(gfx.TargetPass); !ok || !pass.OwnTargets() {
			return fmt.Errorf("render: native post passes cannot attach scaled scene depth")
		}
	}
	if err := r.passes.add(order, p); err != nil {
		return err
	}
	if source, ok := p.(ViewRevisionSource); ok {
		r.WatchViewInput(source)
	}
	return nil
}

// PassNames returns the registered passes in execution order.
func (r *Renderer) PassNames() []string { return r.passes.names() }

// RegisterShader implements [gfx.Renderer]. The WGSL may #include the
// renderer's files (frame.wgsl, lit_pass.wgsl, material.wgsl, mesh.wgsl,
// pbr.wgsl, ...) and files [Config.Include] resolves.
func (r *Renderer) RegisterShader(p *gfx.ShaderProgram) error { return r.cache.register(p) }

// MaterialProgram returns a material shader program for RegisterShader:
// the given WGSL with the built-in material bind groups (frame, lit pass,
// material) and the mesh vertex layout. The WGSL usually includes
// frame.wgsl, lit_pass.wgsl, material.wgsl and mesh.wgsl, and has entry
// points vs_main and fs_main. Materials name it in MaterialDesc.Shader.
func (r *Renderer) MaterialProgram(name, wgsl string, features ...string) *gfx.ShaderProgram {
	return &gfx.ShaderProgram{
		Name: name, WGSL: wgsl, Features: features, VertexEntry: "vs_main", FragmentEntry: "fs_main",
		BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.litPass, r.lay.material},
		VertexLayouts:    meshLayouts(name, meshVertexLayout(), false),
	}
}

// Pipelines implements [gfx.Renderer].
func (r *Renderer) Pipelines() gfx.PipelineCache { return r.cache }

// BuiltinKeys returns the pipeline keys of the built-in passes and the
// default material for offscreen views (output format Config.ColorFormat)
// and outputs of the given formats (window surfaces). After
// [Renderer.PrewarmSettings] they include those of every quality setting.
func (r *Renderer) BuiltinKeys(outputs ...gfx.TextureFormat) []gfx.PipelineKey {
	keys := []gfx.PipelineKey{
		depthKey(false), depthKey(true), shadowKey(false), shadowKey(true),
		fullscreenKey(ssaoShader, 0, aoFormat), r.defMat.lit, r.defMat.capture, skyKey(), quadKey(),
		fullscreenKey(envSkyShader, 0, hdrFormat), fullscreenKey(envSpecShader, 0, hdrFormat),
		fullscreenKey(envIrrShader, 0, hdrFormat), errorKey(false), errorKey(true),
		refractionKey(), volumeKey(), r.tonemapKey(r.cfg.ColorFormat), bloomDownKey(true), bloomDownKey(false), bloomUpKey(),
	}
	if r.table.on {
		keys = append(keys, r.sceneKey(tableKey(r.defMat.lit), true))
	}
	if r.cfg.OrderIndependentTransparency {
		keys = append(keys, r.sceneKey(opticalKey(), false))
	}
	if r.cfg.VirtualShadows || r.cfg.VirtualSunShadows || r.cfg.GPUShadowInvalidation {
		keys = append(keys, shadowClearKey())
	}
	if !r.cfg.DisableRayTracing {
		keys = append(keys, fullscreenKey(rtResolveAO, 0, aoFormat), fullscreenKey(rtResolveRefl, 0, hdrFormat))
		if r.cfg.PixelGI || r.allSettings {
			keys = append(keys, fullscreenKey(pixelGIResolve, 0, hdrFormat))
		}
	}
	for _, k := range keys {
		switch k.Shader {
		case depthShader, depthMaskShader, shadowShader, shadowMask, LitShader:
			keys = append(keys, r.skinKey(k))
		}
	}
	if r.temporal() {
		keys = append(keys, temporalKey(), particleMotionKey(), motionKey(), streamMotionKey(), r.skinKey(motionKey()))
	}
	if r.cfg.TemporalAtmosphere {
		keys = append(keys, airFilterKey())
	}
	if r.spatial() {
		keys = append(keys, r.edgeInputKey())
		if r.fsr() {
			keys = append(keys, easuKey())
		}
	}
	if r.morphs.registered {
		keys = append(keys, r.morphSceneKeys()...)
	}
	if r.msaa() || r.anyMSAA() {
		keys = append(keys, r.msKeys()...)
	}
	if r.allSettings {
		for _, f := range append([]gfx.TextureFormat{r.cfg.ColorFormat}, outputs...) {
			for _, fxaa := range []bool{false, true} {
				if k := tonemapKey(f, fxaa); !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
	}
	for _, f := range outputs {
		for _, k := range []gfx.PipelineKey{r.tonemapKey(f), blitKey(f)} {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	for _, f := range append([]gfx.TextureFormat{r.cfg.ColorFormat}, outputs...) {
		for _, k := range r.setStyleKeys(f) {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	// Entering a volume must not expose an ungraded first frame when the
	// application prewarmed the scene. Keep the default pipeline set small.
	if r.post.base != (PostProcess{}) || len(r.post.volumes) > 0 {
		for _, k := range keys {
			if k.Shader == tonemapShader || k.Shader == tonemapMSShader {
				k.Features |= tonemapLens
				keys = append(keys, k)
				if r.wantsLook() {
					keys = append(keys, lookKey(k))
				}
			}
		}
	}
	return keys
}

// PrewarmBuiltins builds the pipelines of the built-in passes and the
// default material now, for offscreen views and for outputs of the given
// formats (pass a window surface's format). Those New queued for the
// background builder and not yet started are built here instead.
func (r *Renderer) PrewarmBuiltins(outputs ...gfx.TextureFormat) error {
	return r.cache.Prewarm(r.BuiltinKeys(outputs...)...)
}

// CreateMesh implements [gfx.Renderer]. A MeshPosNormal mesh is widened to
// the drawn layout here.
func (r *Renderer) CreateMesh(m *gfx.MeshData) (gfx.MeshID, error) {
	return r.createMesh(m, true)
}

func (r *Renderer) createMesh(m *gfx.MeshData, staticGeometry bool) (gfx.MeshID, error) {
	var u MeshUpload
	if err := r.prepareMesh(m, &u, !staticGeometry); err != nil {
		return 0, err
	}
	if err := errors.Join(r.dev.WriteBuffer(u.mesh.vbuf, 0, u.vertices), r.dev.WriteBuffer(u.mesh.ibuf, 0, u.indices)); err != nil {
		u.release()
		return 0, err
	}
	return u.publish(staticGeometry)
}

func (r *Renderer) prepareMesh(m *gfx.MeshData, u *MeshUpload, dynamic bool) error {
	n := m.Format.Floats()
	if len(m.Vertices) == 0 || len(m.Vertices)%n != 0 || len(m.Indices) == 0 {
		return fmt.Errorf("render: mesh %q: %d floats and %d indices", m.Label, len(m.Vertices), len(m.Indices))
	}
	verts := uint32(len(m.Vertices) / n)
	for _, i := range m.Indices {
		if i >= verts {
			return fmt.Errorf("render: mesh %q: index %d out of %d vertices", m.Label, i, verts)
		}
	}
	if err := validateLevels(m, verts); err != nil {
		return err
	}
	subs := []gfx.IndexRange{{Count: uint32(len(m.Indices))}}
	if len(m.Submeshes) > 0 {
		subs = slices.Clone(m.Submeshes)
	}
	for k, s := range subs {
		if s.Count == 0 || s.Count%3 != 0 || uint64(s.First)+uint64(s.Count) > uint64(len(m.Indices)) {
			return fmt.Errorf("render: mesh %q: submesh %d is indices %d+%d of %d", m.Label, k, s.First, s.Count, len(m.Indices))
		}
	}
	var baked *bakedMesh
	var targets []morphTarget
	var deltas []uint32
	var err error
	if m.Baked != nil {
		baked, deltas, err = packBaked(m, verts)
	} else {
		targets, deltas, err = packMorphs(m, verts)
	}
	if err != nil {
		return err
	}
	vb := widenVertices(m)
	all, levels := levelIndices(m)
	ib := uint32Bytes(all)
	var msh mesh
	if len(m.Skin) > 0 {
		if len(m.Skin) != int(verts) {
			return fmt.Errorf("render: mesh %q: a skin for %d of %d vertices", m.Label, len(m.Skin), verts)
		}
		if vb, msh.joints, err = skinVertices(vb, len(vb)/len(m.Skin), m.Skin); err != nil {
			return err
		}
	}
	msh.levels = levels
	msh.extra = m.Format == gfx.MeshPosNormalUVTangentUV1Color
	msh.center, msh.half, msh.radius = meshBounds(m)
	if baked != nil {
		msh.center, msh.half, msh.radius = bakedBounds(m, msh.center, msh.half)
	}
	usage := gfx.BufferVertex | gfx.BufferCopyDst
	if _, ok := r.dev.(rayVertexDevice); ok && (r.cfg.HardwareRayQueries || len(m.Skin) != 0 || len(deltas) != 0) {
		usage |= gfx.BufferStorage
	}
	vertex := gfx.BufferDesc{Label: m.Label + ".vertices", Size: uint64(len(vb)), Usage: usage, Tag: gfx.MemMesh}
	source := gfx.BufferUsage(0)
	if r.dev.Caps().Backend.DesktopCompute() {
		source = gfx.BufferCopySrc // displacement reads its meshes back once, and tests read streams
		vertex.Usage |= source
	}
	stream := dynamic && r.dev.Caps().Backend.DesktopCompute()
	if stream {
		vertex.Usage |= gfx.BufferStorage
	}
	msh.vbuf, err = r.dev.CreateBuffer(&vertex)
	if stream && errors.Is(err, gfx.ErrUnsupported) {
		// Native ray support may already have requested storage in usage.
		// Keep the vertex draw and switch live deformation to its host path.
		vertex.Usage &^= gfx.BufferStorage
		msh.vbuf, err = r.dev.CreateBuffer(&vertex)
		if err == nil && r.autoGI.src.Meshes != nil {
			r.autoGI.hostDeformation = true
		}
	}
	if err != nil {
		return err
	}
	if msh.ibuf, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: m.Label + ".indices", Size: uint64(len(ib)),
		Usage: gfx.BufferIndex | gfx.BufferCopyDst | source, Tag: gfx.MemMesh}); err != nil {
		_ = r.dev.Release(msh.vbuf.Resource())
		return err
	}
	msh.storage = vertex.Usage&gfx.BufferStorage != 0
	msh.submeshes = subs
	*u = MeshUpload{owner: r, source: m, mesh: msh, vertices: vb, indices: ib, targets: targets, baked: baked, deltas: deltas}
	return nil
}

func (u *MeshUpload) publish(staticGeometry bool) (gfx.MeshID, error) {
	r, m, msh := u.owner, u.source, u.mesh
	if len(u.deltas) != 0 && msh.morphs == nil {
		var err error
		if msh.morphs, err = r.allocateMorphs(m.Label, u.targets, u.deltas, msh.joints != 0); err != nil {
			u.release()
			return 0, err
		}
		msh.morphs.baked = u.baked
		// Immediate uploads still need to write the packed deltas.
		u.mesh.morphs = msh.morphs
		if err := r.dev.WriteBuffer(msh.morphs.deltas, 0, uint32Bytes(u.deltas)); err != nil {
			u.release()
			return 0, err
		}
	}
	msh.dynamic = !staticGeometry
	if msh.extra {
		r.requestExtras(msh.joints != 0)
	}
	id := gfx.MeshID(r.meshes.Insert(msh))
	r.autoGI.mesh(id, m)
	if staticGeometry && r.builtins {
		if !r.cfg.DisableRayTracing {
			r.rt.addMesh(id, m, u.deltas, r.cfg.HardwareRayQueries, r.log)
		}
		if msh.joints == 0 && (len(m.Meshlets) > 0 || slices.ContainsFunc(m.LODs, func(l gfx.MeshLOD) bool { return len(l.Meshlets) > 0 })) {
			r.cull.addMesh(id, m)
		}
	}
	return id, nil
}

// widenVertices returns the mesh's vertices in the drawn layout (position,
// normal, uv, tangent, then for MeshPosNormalUVTangentUV1Color the extra
// attributes of extraLayout) as bytes.
func widenVertices(m *gfx.MeshData) []byte {
	switch m.Format {
	case gfx.MeshPosNormalUVTangent:
		return floatBytes(m.Vertices)
	case gfx.MeshPosNormalUVTangentUV1Color:
		return extraVertices(m.Vertices)
	}
	n := len(m.Vertices) / gfx.MeshVertexFloats
	out := make([]float32, 0, n*gfx.MeshFullVertexFloats)
	for i := range n {
		v := m.Vertices[i*gfx.MeshVertexFloats:][:gfx.MeshVertexFloats]
		nrm := mgl32.Vec3{v[3], v[4], v[5]}
		up := mgl32.Vec3{0, 1, 0}
		if math.Abs(float64(nrm[1])) > 0.99*float64(nrm.Len()) {
			up = mgl32.Vec3{1, 0, 0}
		}
		t := up.Cross(nrm)
		if t.Len() > 0 {
			t = t.Normalize()
		}
		out = append(out, v[0], v[1], v[2], v[3], v[4], v[5], 0, 0, t[0], t[1], t[2], 1)
	}
	return floatBytes(out)
}

// extraVertices packs MeshPosNormalUVTangentUV1Color vertices: the
// standard floats and the second UV set as they are, the colour as unorm16
// (pack2x16unorm).
func extraVertices(v []float32) []byte {
	const in = gfx.MeshExtraVertexFloats
	n := len(v) / in
	out := make([]byte, n*extraStride)
	for i := range n {
		src, dst := v[i*in:][:in], out[i*extraStride:][:extraStride]
		putFloats(dst, src[:gfx.MeshFullVertexFloats+2])
		for k := range 2 {
			putU32(dst[meshVertexStride+8+4*k:], unorm16(src[14+2*k])|unorm16(src[15+2*k])<<16)
		}
	}
	return out
}

// unorm16 is WGSL's pack2x16unorm for one component.
func unorm16(x float32) uint32 {
	return uint32(math.Floor(0.5 + 65535*float64(min(max(x, 0), 1))))
}

// DestroyMesh implements [gfx.Renderer]. The buffers are freed once the
// GPU has finished the frames that may draw them.
func (r *Renderer) DestroyMesh(id gfx.MeshID) error {
	m, ok := r.meshes.Get(meshHandle(id))
	if !ok {
		return fmt.Errorf("%w: mesh %x", gfx.ErrInvalidHandle, uint64(id))
	}
	vb, ib, shapes := m.vbuf, m.ibuf, m.morphs
	m.deformation.free(r)
	m.cloth.free(r)
	m.ripples.free(r)
	m.sea.free(r)
	r.invalidateResident()
	r.meshes.Remove(meshHandle(id))
	delete(r.autoGI.src.Meshes, id)
	delete(r.autoGI.proxies.cache, id)
	delete(r.autoGI.proxies.selected, id)
	delete(r.autoGI.src.Positions, id)
	delete(r.autoGI.live, id)
	r.rt.native.removeMesh(r, id)
	r.rt.removeMesh(id)
	r.displaced.removeMesh(r, id)
	r.hair.removeMesh(r, id)
	r.motion.removeMesh(r, id)
	r.cull.removeMesh(id)
	r.Defer(vb.Resource())
	r.Defer(ib.Resource())
	shapes.free(r)
	return nil
}

// Defer implements [gfx.Renderer].
func (r *Renderer) Defer(res gfx.Resource) {
	if res.ID == 0 {
		return
	}
	n := r.dev.Bytes(res)
	if r.inFrame {
		r.deletion.deferOpen(res, n)
	} else {
		r.deletion.deferAfter(res, n, r.last)
	}
}

// boundDeferred waits for the GPU while the objects waiting in deferred
// deletion hold more than Config.DeferredBytes, freeing the oldest as
// their submissions complete (§15.11). Deletion normally waits only for
// the frames in flight; a resize storm, which replaces every render
// target each frame, could otherwise hold several frames' targets at
// once.
func (r *Renderer) boundDeferred() error {
	for r.deletion.bytes > r.cfg.DeferredBytes {
		idx, ok := r.deletion.oldest()
		if !ok {
			return nil // only this frame's objects: nothing to wait for
		}
		if err := r.dev.Wait(idx); err != nil {
			return fmt.Errorf("render: wait for submission %d to free deferred objects: %w", idx, err)
		}
		r.stats.DeferredWaits++
		r.deletion.collect(r.dev.Completed(), r.release, r.releaseFailed)
	}
	return nil
}

func (r *Renderer) release(res gfx.Resource) error { return r.dev.Release(res) }

func (r *Renderer) releaseFailed(res gfx.Resource, err error) {
	r.log.Error("render: deferred release failed", "resource", res.String(), "err", err)
}

// ReloadShader implements [gfx.Renderer]. It is the hot-reload path of §6:
// every variant and pipeline of the program is rebuilt from the new WGSL
// before any is replaced, so a bad edit keeps the last good shader.
func (r *Renderer) ReloadShader(name, wgsl string) error {
	if r.inFrame {
		return errors.New("render: ReloadShader inside a frame")
	}
	if err := r.cache.reload(name, wgsl, r.Defer); err != nil {
		r.stats.Shaders.ReloadFailures++
		r.log.Error("render: shader reload failed; keeping the last good shader", "shader", name, "err", err)
		return err
	}
	r.shadowCache.reloaded(name)
	r.stats.Shaders.Reloads++
	return nil
}

var _ gfx.BackgroundShaderReloader = (*Renderer)(nil)

// RequestShaderReload implements [gfx.BackgroundShaderReloader]: the
// reload is built on the pipeline cache's background builder, and applied
// at the start of the first frame drawn after it is built (applyReloads).
// It is safe from any goroutine.
func (r *Renderer) RequestShaderReload(name, wgsl string) error {
	return r.cache.requestReload(name, wgsl)
}

// ShaderReload implements [gfx.BackgroundShaderReloader]. It is safe from
// any goroutine.
func (r *Renderer) ShaderReload(name string) gfx.ShaderReload { return r.cache.reloadStatus(name) }

// ApplyShaderReloads puts the background reloads built so far in use now,
// as the start of a frame does. Call it between frames.
func (r *Renderer) ApplyShaderReloads() error {
	if r.inFrame {
		return errors.New("render: ApplyShaderReloads inside a frame")
	}
	r.applyReloads()
	return nil
}

// applyReloads is the safe point of background shader reloads: between
// frames, on the render goroutine, it swaps in the reloads the background
// builder finished, or records why they failed. The old variants and
// pipelines are freed once the GPU is done with them.
func (r *Renderer) applyReloads() {
	for _, st := range r.cache.takeStaged() {
		err := st.err
		if err == nil {
			err = r.cache.commitReload(st.b, r.Defer)
		}
		switch {
		case errors.Is(err, errStaleReload):
			// Queued again by finishReload.
		case err != nil:
			r.stats.Shaders.ReloadFailures++
			r.log.Error("render: shader reload failed; keeping the last good shader", "shader", st.job.name, "err", err)
		default:
			r.stats.Shaders.Reloads++
			r.shadowCache.reloaded(st.job.name)
			r.stats.Shaders.BackgroundReloads++
		}
		r.cache.finishReload(st.job, err)
	}
}

// Render implements [gfx.Renderer].
func (r *Renderer) Render(p *gfx.FramePacket) error {
	r.useScene(nil)
	return r.renderPacket(p, 0)
}

func (r *Renderer) renderPacket(p *gfx.FramePacket, revision uint64) (err error) {
	var setup passTimer
	capturing := r.captureProfile != nil && r.captureProfile.done != nil
	if capturing {
		defer func() { r.finishCapture(err) }()
		setup.start(r)
		setup.first = 0
	}
	r.viewCache.valid = false
	if r.closed {
		return gfx.ErrClosed
	}
	r.ctx.Packet = nil
	if err := r.throttle(); err != nil {
		return err
	}
	if r.adaptive != nil {
		r.adaptive.begin(r, p)
	}
	r.deletion.collect(r.dev.Completed(), r.release, r.releaseFailed)
	if err := r.boundDeferred(); err != nil {
		return err
	}
	r.applyReloads()
	if err := r.animation.prepare(r, p); err != nil {
		return err
	}
	defer func() {
		r.animation.restore(p)
		if err != nil {
			r.animation.valid = false
			if r.animation.stats.Gathered != 0 {
				// The pending dispatch may not have reached the device.
				r.jointData = r.jointData[:0]
			}
		}
	}()
	if lights, err := r.shared.images.advance(r, p); err != nil {
		return err
	} else if lights != nil {
		// Every pass of this frame sees the lights by the mean of their
		// pictures. The packet is ours until Render returns.
		given := p.Lights
		p.Lights = lights
		defer func() { p.Lights = given }()
	}
	views := p.Views
	if err := r.planViews(p); err != nil {
		p.Views = views
		return err
	}
	if len(p.Portals) > 0 || r.portals.textured {
		defer func() { p.Views = views }()
	}
	restore, err := r.applyAir(p)
	if err != nil {
		return err
	}
	defer restore()
	if restore, err = r.beginClouds(p); err != nil {
		return err
	}
	defer restore()
	if err = r.beginOptics(p); err != nil {
		return err
	}
	if err = r.beginAurora(p); err != nil {
		return err
	}
	if err = r.beginPost(p); err != nil {
		return err
	}
	defer r.beginStrikes(p)()
	r.autoGI.active = false
	if r.cfg.DynamicGI.Enabled && r.builtins && !r.low() && len(p.Instances) > 0 && r.dev.Caps().Backend.DesktopCompute() {
		original := p.Environment.Irradiance
		defer func() { p.Environment.Irradiance = original }()
		if e := r.updateAutomaticGI(p); e != nil {
			p.Environment.Irradiance = original
			if !errors.Is(e, gfx.ErrUnsupported) {
				return fmt.Errorf("render: dynamic GI: %w", e)
			}
			if !r.autoGI.warned {
				r.log.Warn("render: dynamic GI unavailable, using packet lighting", "err", e)
				r.autoGI.warned = true
			}
		}
	}

	r.clusterCompute.stats = GPUClusterStats{}
	r.shadowCache.stats = ShadowCacheStats{}
	r.virtual.stats = VirtualShadowStats{}
	r.inFrame = true
	r.cache.inFrame.Store(true)
	var captures environmentCaptures
	defer func() {
		// Encoded layers may never have reached the device.
		if err != nil {
			r.resident.invalidate()
			r.shadowCache.invalidate()
			r.shadowCache.enabled = false // Packing may have advanced past the saved poses.
			for i := range r.views {
				if g := r.views[i].lb.gpu; g != nil {
					g.valid = false
				}
			}
		}
		captures.finish(r, err)
		if r.cfg.TemporalAtmosphere || r.temporal() {
			for i := range r.views {
				if r.temporal() {
					r.views[i].taa.finish(r.stats.Frames, err == nil && !r.incomplete)
				}
				if h := r.views[i].volume.filter; h != nil {
					h.finish(err == nil && !r.incomplete && h.next.camera.frame == r.stats.Frames)
				}
			}
		}

		for i := range r.views {
			r.views[i].indirect.finish(r.stats.Frames, err == nil && !r.incomplete)
			r.views[i].path.finish(r.stats.Frames, err == nil && !r.incomplete)
			r.views[i].caustics.finish(r.stats.Frames, err == nil && !r.incomplete)
			r.views[i].fogVolumes.finish(r.stats.Frames, err == nil)
			r.views[i].clouds.finish(r.stats.Frames, err == nil)
		}

		// A failed or skipped frame submits nothing. Objects it deferred
		// only need to wait for the previous successful submission.
		r.deletion.seal(r.last)
		r.inFrame = false
		r.cache.inFrame.Store(false)
	}()

	r.outlines.ready = false
	if err := r.growMoon(p); err != nil {
		return err
	}
	if err := r.beginFogVolumes(p); err != nil {
		return err
	}
	if err := r.trails.prepare(r, p); err != nil {
		return err
	}
	if err := r.grass.prepare(r, p); err != nil {
		return err
	}
	if err := r.hair.prepare(r, p); err != nil {
		return err
	}
	r.prepareLightExtras(p)
	r.incomplete = r.clouds.making != nil || r.clouds.waits || r.optics.making != nil && !r.optics.ready
	r.dispersion = p.Environment.GlassDispersion
	r.stats.Lights, r.stats.Morphs = gfx.LightStats{}, gfx.MorphStats{}
	if r.temporal() {
		r.motion.begin()
		defer func() { r.motion.finish(err == nil && !r.incomplete) }()
	}
	r.shadowCache.changed = r.shadowCache.changed[:0]
	r.shadowCache.moved = r.shadowCache.moved[:0]
	r.shadowCache.exhausted = false
	r.shadowCache.beginPageChanges(r, p)
	r.shadowCache.beginWind(r)
	if r.displaced.used {
		given := p.Instances
		moved, e := r.displaced.prepare(r, p)
		if e != nil {
			return fmt.Errorf("render: displacement: %w", e)
		}
		if moved != nil {
			// Displaced instances draw meshes of their own. The records kept
			// for the packet do not describe those, so nothing is reused.
			p.Instances, revision = moved, 0
			r.useScene(nil)
			defer func() { p.Instances = given }()
		}
	}
	if len(p.Plays) > 0 {
		revision = 0 // the plays' time is among the records
		r.useScene(nil)
	}
	reuse := r.resident.begin(r, p, revision)
	if reuse && r.scenes.needsLayout() {
		r.scenes.layout.begin(r, p)
		reuse = false
	} else if reuse {
		if reuse, err = r.scenes.patch(r, p); err != nil {
			// Partial writes can leave more than one mirror ahead of the device.
			r.instValid = 0
			r.resident.stream.active = 0
			r.gpuCasters.active = 0
			return err
		}
		if !reuse {
			if source := r.scenes.source; source != nil && (source.tail != 0 || r.scenes.ordered) {
				r.scenes.layout.begin(r, p)
			} else {
				r.resident.invalidate()
				r.resident.levels.requested = false
				r.resident.stats = GPUInstanceStats{}
			}
		}
	}
	if !reuse {
		err = r.prepareInstances(p)
		r.scenes.layout.active = false
		if err != nil {
			return err
		}
		r.resident.remember(r, p, revision)
	} else if r.temporal() {
		if err := r.motion.replay(r, p); err != nil {
			return err
		}
	}
	if r.builtins {
		if len(p.GPUEmitters) > 0 {
			if len(p.Billboards) == 0 {
				r.looks.prepare(r, p)
			}
			for _, e := range p.GPUEmitters {
				if e.Look > 0 && int(e.Look) <= len(p.Looks) && p.Looks[e.Look-1].Soft > 0 {
					for i := range r.looks.soft {
						r.looks.soft[i] = true
					}
					break
				}
			}
		}
		if r.temporal() {
			r.motion.addParticles(r, p)
		}
		if err := r.motion.upload(r); err != nil {
			return err
		}
		if err := r.prepareIrradiance(p); err != nil {
			return fmt.Errorf("render: irradiance volume: %w", err)
		}
	}
	if !reuse {
		if err := r.prepareCulling(p); err != nil {
			return fmt.Errorf("render: cluster culling: %w", err)
		}
	}
	if r.builtins {
		if err := r.resident.prepare(r, p, reuse); err != nil {
			return fmt.Errorf("render: resident instances: %w", err)
		}
		if err := r.table.prepare(r); err != nil {
			return err
		}
		if !reuse {
			r.prepareDepthBatches(p)
			r.scenes.index(r)
			r.shadowCache.prepare(r, p)
			if err := r.prepareGPUCasters(p); err != nil {
				return fmt.Errorf("render: shadow culling: %w", err)
			}
		} else {
			if r.shadowCache.mutable || r.animation.gpu && r.animation.changed || r.morphs.uploads.count != 0 || len(r.shadowCache.moved) > 0 {
				r.shadowCache.prepare(r, p)
			}
			r.gpuCasters.stats.Layers = 0
			r.gpuCasters.stats.ConditionalPages = 0
		}
		if err := r.prepareDecals(p); err != nil {
			return fmt.Errorf("render: decals: %w", err)
		}
		if err := r.prepareCapsules(p); err != nil {
			return fmt.Errorf("render: capsules: %w", err)
		}
		if err := r.prepareStrikes(p); err != nil {
			return err
		}
		r.prepareLiquids(p)
		if err := r.preparePlumes(p); err != nil {
			return fmt.Errorf("render: volumes: %w", err)
		}
	}
	if err := r.prepareFrameRays(p, reuse); err != nil {
		return fmt.Errorf("render: ray tracing: %w", err)
	}
	r.cmds.Reset()
	if capturing {
		setup.finishCaptureStage(r, "Frame preparation", -1)
		setup.start(r)
	}
	if len(r.live.stale) > 0 {
		if err := r.live.prepare(r); err != nil {
			return err
		}
	}
	r.animation.dispatch(r)
	if err := r.hair.encode(r, p); err != nil {
		return fmt.Errorf("render: hair volumes: %w", err)
	}
	if r.rt.on {
		if err := r.rt.coverage.tiles.encode(r, r.rt.coverage.buffer); err != nil {
			return fmt.Errorf("render: ray material textures: %w", err)
		}
	}
	r.casters.data = r.casters.data[:0]
	r.frameSurf.acquired = false
	if r.builtins {
		// Reflection captures and their shadow maps consume LOD commands too.
		r.resident.levels.dispatch(r)
		if err := r.shadeClouds(); err != nil {
			return err
		}
		if err := r.shareOptics(p); err != nil {
			return err
		}
		if err := r.shapeAurora(); err != nil {
			return err
		}
		if err := r.prepareEnvironment(p, &captures); err != nil {
			return err
		}
	}
	if capturing {
		setup.finishCaptureStage(r, "Environment", -1)
	}
	if len(r.feedback.streams) > 0 {
		r.feedback.observe(p, r.animation.gpu && r.animation.changed)
	}
	for _, i := range r.portals.order {
		if err := r.encodeView(p, int(i)); err != nil {
			r.ctx.Packet = nil
			return err
		}
	}
	if err := r.portals.upload(r, p); err != nil {
		r.ctx.Packet = nil
		return fmt.Errorf("render: portals: %w", err)
	}
	if len(r.cmds.Cmds) == 0 {
		return nil // every view was skipped: nothing to submit
	}
	if capturing {
		setup.start(r)
	}
	if len(r.casters.data) != 0 {
		if err := r.dev.WriteBuffer(r.casters.buf, 0, r.casters.data); err != nil {
			r.ctx.Packet = nil
			return fmt.Errorf("render: compact shadow instances: %w", err)
		}
	}
	r.motion.snapshots.encode(r)
	if capturing {
		setup.finishCaptureStage(r, "Frame finalization", -1)
	}
	idx, err := r.submitFrame()
	r.motion.snapshots.finish(err == nil)
	if err != nil {
		r.ctx.Packet = nil
		return fmt.Errorf("render: submit frame %d: %w", p.Frame, err)
	}
	if r.rt.on {
		r.rt.coverage.tiles.jobs = r.rt.coverage.tiles.jobs[:0]
	}
	r.last = idx
	r.inflight = append(r.inflight, idx)
	r.stats.Frames++
	r.revision = max(r.revision, p.Revision)
	r.drawn = true
	r.lastIncomp = r.incomplete
	for i := range r.cmds.Cmds {
		cmd := &r.cmds.Cmds[i]
		switch cmd.Op {
		case gfx.OpDraw, gfx.OpDrawIndexed:
			r.stats.Draws++
			r.stats.Instances += uint64(cmd.Instances)
		case gfx.OpDrawIndirect, gfx.OpDrawIndexedIndirect:
			r.stats.Draws++
			// Meshlet culling writes index counts only. Each early and late
			// record has a fixed instance count of one (prepareCulling).
			// Other indirect buffers can have GPU-generated instance counts.
			if cmd.Op == gfx.OpDrawIndexedIndirect && r.cull.active && gfx.BufferID(cmd.ID) == r.cull.args {
				r.stats.Instances += uint64(max(cmd.Count, 1))
			}
		}
	}
	return nil
}

// Settled implements [gfx.Renderer].
func (r *Renderer) Settled(revision uint64) gfx.Settle {
	s := gfx.Settle{
		Revision:         r.revision,
		Incomplete:       r.lastIncomp,
		PendingPipelines: r.cache.pendingCount(),
		PendingProbes:    r.pendingProbes(),
		GPUBusy:          r.last != 0 && r.dev.Completed() < r.last,
	}
	if remaining, active := r.GIProgress(); active {
		s.PendingProbes += remaining
	}
	s.Settled = r.drawn && r.revision >= revision && !s.Incomplete &&
		s.PendingPipelines == 0 && s.PendingProbes == 0 && !s.GPUBusy
	return s
}

// throttle drops finished frames from the in-flight list and waits for the
// oldest one while FramesInFlight frames are still on the GPU.
func (r *Renderer) throttle() error {
	done := r.dev.Completed()
	n := 0
	for n < len(r.inflight) && r.inflight[n] <= done {
		n++
	}
	if len(r.inflight) > 0 && len(r.inflight)-n >= r.cfg.FramesInFlight {
		oldest := r.inflight[n]
		if err := r.dev.Wait(oldest); err != nil {
			return fmt.Errorf("render: wait for submission %d: %w", oldest, err)
		}
		n++
	}
	r.inflight = r.inflight[:copy(r.inflight, r.inflight[n:])]
	return nil
}

// Large rooms can leave a mostly empty vertex buffer after unloading.
// Require sustained low use, and size for the peak over the entire window
// so a single sparse frame cannot trigger a grow/shrink cycle.
const instanceTrimFrames = 60

func (r *Renderer) resizeInstances(n uint32) error {
	trim := n <= r.instCap
	if trim {
		// Keep small allocations. Above 3/8 use, the next power of two
		// would leave less than a quarter of the buffer free or save nothing.
		if r.instCap <= 1024 || n > r.instCap/8*3 {
			r.instLowFrames, r.instLowPeak = 0, 0
			return nil
		}
		r.instLowPeak = max(r.instLowPeak, n)
		r.instLowFrames++
		if r.instLowFrames < instanceTrimFrames {
			return nil
		}
		n = r.instLowPeak
	}
	r.instLowFrames, r.instLowPeak = 0, 0
	capacity := uint32(64)
	for capacity < n {
		capacity *= 2
	}
	desc := gfx.BufferDesc{Label: "instances", Size: uint64(capacity) * instanceStride, Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance}
	gpu := r.gpuCasterSupported(desc.Size)
	storage := gpu || r.resident.supported(r, desc.Size)
	if storage {
		desc.Usage |= gfx.BufferStorage
	}
	buf, err := r.dev.CreateBuffer(&desc)
	if err != nil && storage {
		gpu, storage = false, false
		desc.Usage &^= gfx.BufferStorage
		buf, err = r.dev.CreateBuffer(&desc)
	}
	if err != nil {
		if trim {
			return nil // The existing allocation still fits the frame.
		}
		return fmt.Errorf("render: instance buffer: %w", err)
	}
	if r.instBuf != 0 {
		r.Defer(r.instBuf.Resource())
	}
	r.resident.releaseBuffers(r)
	r.resident.storage = storage
	r.gpuCasters.releaseBuffers(r)
	r.gpuCasters.enabled = gpu
	r.instBuf, r.instCap = buf, capacity
	r.instValid = 0
	if trim {
		r.instData = nil
	}
	return nil
}

// prepareInstances sorts the packet's instances by mesh and material,
// packs them into the instance buffer with their room probe, and builds
// the draw batches. Only buffer resizes allocate on the packing path.
func (r *Renderer) prepareInstances(p *gfx.FramePacket) error {
	r.stats.PoseSamples = len(p.Palettes)
	if err := r.uploadJoints(p); err != nil {
		return err
	}
	layout := &r.scenes.layout
	r.order = r.order[:0]
	r.motion.slots = r.motion.slots[:0]
	r.draws.reset()
	r.morphs.reset()
	r.morphs.plays.begin(p)
	r.instLOD = slices.Grow(r.instLOD[:0], len(p.Instances))[:len(p.Instances)]
	r.mirror = slices.Grow(r.mirror[:0], len(p.Instances))[:len(p.Instances)]
	r.spheres = slices.Grow(r.spheres[:0], len(p.Instances))[:len(p.Instances)]
	r.lod.reset(p, r.views)
	camera := r.instanceCamera(p, len(p.Instances))
	if r.resident.keepAll {
		camera = instanceCamera{}
	}
	split := camera.enabled && camera.shadows && r.cfg.SeparateShadowCasters
	if split {
		r.shadowOnly = slices.Grow(r.shadowOnly[:0], len(p.Instances))[:len(p.Instances)]
	}
	var indexed *propTree
	var build *propBuild
	var hits, rejected int
	if r.cfg.AutoInstanceIndex {
		indexed, build = r.index.begin(&camera, len(p.Instances))
	}
	for i := range p.Instances {
		in := &p.Instances[i]
		if layout.active && layout.retained[i] {
			if len(layout.bounds) != 0 {
				old := layout.old(r.scenes.source, i)
				r.instLOD[i], r.spheres[i], r.mirror[i] = 0, layout.bounds[old], layout.winding[old]
			}
			r.resident.stats.Reused++
			continue
		}
		if indexed != nil && indexed.reject(i, in) {
			r.instLOD[i] = 0
			hits++
			continue
		}
		if m, ok := r.meshes.Get(meshHandle(p.Instances[i].Mesh)); ok && int(p.Instances[i].Submesh) < len(m.submeshes) {
			var shape morphed
			if m.morphs != nil && p.Instances[i].Morphs.Count != 0 {
				var err error
				if shape, err = r.morphInstance(p, i, m); err != nil {
					return err
				}
			} else if in.Play != 0 && m.morphs != nil && m.morphs.baked != nil {
				var err error
				if shape, err = r.playInstance(p, i, m); err != nil {
					return err
				}
			}
			bind, stretch := m.radius+shape.grow, float32(1)
			radius := bind
			mat, found := r.material(in.Material)
			if m.joints != 0 {
				if found && mat.lit.Shader != LitShader && r.morphs.custom[mat.lit.Shader] == 0 {
					return fmt.Errorf("render: skinning requires the built-in PBR shader or a registered morph material")
				}
				joints, err := jointsOf(p, &p.Instances[i], m)
				if err != nil {
					return err
				}
				if joints == nil {
					continue
				}
				// A convex blend stays inside a sphere enclosing every
				// transformed bind sphere. Include moving extremities when
				// deciding which cascades can skip this caster.
				radius, stretch = r.animation.bounds(m, joints, bind, radius, stretch)
				shape.grow = radius - m.radius
			}
			t := &in.Transform
			// A fully collapsed rigid model sends every vertex to one point.
			// Leave custom vertex programs and even flat (one zero axis)
			// transforms alone. Picking still uses the original packet index.
			if m.joints == 0 && t[0] == 0 && [12]float32(t[:12]) == ([12]float32{}) {
				if found && mat.lit.Shader == LitShader {
					continue
				}
			}
			cx, cy, cz, scale := instanceBounds(t, m.center)
			sphere := mgl32.Vec4{cx, cy, cz, radius * scale}
			if found {
				sphere[3] += mat.margin
			}
			var level uint8
			if len(m.levels) > 1 && !r.resident.gpuLOD(r, p, m, mat, found, i, shape, stretch) {
				level = r.lod.level(m, mgl32.Vec3{cx, cy, cz}, scale, shape, stretch)
			}
			r.instLOD[i] = level
			// Leave clustered levels to the GPU, including its visibility
			// history and readback. Skinned and custom shaders may move vertices.
			shadowOnly := false
			if camera.enabled && m.morphs == nil && m.joints == 0 && (len(m.levels) == 0 || !m.levels[level].meshlets) {
				if !in.ReflectInWater && found && mat.rigid && (split || !camera.shadows || mat.noCast) && !camera.contains(sphere) {
					shadowOnly = camera.shadows && !mat.noCast
					if !shadowOnly {
						if len(m.levels) == 0 {
							rejected++
							if build != nil {
								build.record(i, in, sphere)
							}
						}
						continue
					}
				}
			}
			r.order = append(r.order, int32(i))
			r.mirror[i] = mirroredTransform(t)
			r.spheres[i] = sphere
			key := newGroupKey(in, r.instLOD[i], r.mirror[i], shape.state != 0)
			if found {
				key.sub |= uint64(mat.tableClass) << 48
			}
			if split {
				r.shadowOnly[i] = shadowOnly
				if shadowOnly {
					key.tail |= 1 << 33
				}
			}
			if layout.active {
				layout.changed = append(layout.changed, layoutEntry{key, int32(i)})
			} else {
				r.draws.add(m, key)
			}
		}
	}
	if r.cfg.AutoInstanceIndex && camera.enabled {
		r.index.finish(indexed, build, len(p.Instances), rejected+hits, hits)
	}
	inst := p.Instances
	if layout.active {
		r.order = layout.merge(r.order)
	} else {
		r.draws.sort(r.order)
	}
	r.batches = r.batches[:0]
	// Allow for power-of-two buffer growth and int-sized byte slices on wasm.
	limit := min(math.MaxInt/instanceStride/2, 1<<30)
	if len(r.order) > limit || len(p.Views) > 0 && len(p.Billboards) > (limit-len(r.order))/len(p.Views) {
		return fmt.Errorf("render: instance buffer too large")
	}
	n := uint32(len(r.order) + len(p.Views)*len(p.Billboards))
	if err := r.resizeInstances(n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	need := int(n) * instanceStride
	if cap(r.instData) < need {
		r.instData = make([]byte, need, int(r.instCap)*instanceStride)
		r.instValid = 0
	}
	r.instData = r.instData[:need]
	// Compare the packed records while building batches, then upload
	// bounded ranges that cover all changes, including billboard data.
	// The CPU mirror stops representing the GPU as soon as packing starts.
	// Publish its valid extent only after every upload succeeds.
	oldValid := r.instValid
	r.instValid = 0
	var uploads instanceUploads
	var packed [instanceStride]byte
	batchEnd := 0
	var current *batch
	tableOf, tableSlot := gfx.MaterialID(0), r.table.slot(r, 0)
	for j, i := range r.order {
		in := &inst[i]
		// A floating origin changes the translation of entire forests.
		// If Z changed, pack directly into the mirror. Otherwise retain
		// the full byte comparison to catch changes in every field.
		offset := j * instanceStride
		dst := (*[instanceStride]byte)(r.instData[offset:])
		if layout.active && layout.retained[i] && !r.scenes.source.probeBoxes && offset < oldValid && i == layout.old(r.scenes.source, int(i)) && r.scenes.slots[i] == uint32(j) {
			cached := j != batchEnd && in.Fade == 0 && (in.MotionID == 0 || !r.temporal())
			if cached {
				continue
			}
		}
		changed := offset >= oldValid || binary.LittleEndian.Uint32(dst[56:]) != math.Float32bits(in.Transform[14])
		record := &packed
		if changed {
			r.rememberCaster(uint32(j), in, dst, offset < oldValid)
			record = dst
		}
		putInstanceBase(record, in)
		var probe uint32
		if len(p.Probes) > 0 {
			probe = probeFor(p, in.Transform.Col(3).Vec3())
		}
		if in.Material != tableOf {
			tableOf, tableSlot = in.Material, r.table.slot(r, in.Material)
		}
		putU32(record[80:], probeWord(probe, in)|tableSlot)
		var palette uint32
		if k := in.Palette; k != 0 && uint64(k) <= uint64(len(p.Palettes)) {
			palette = p.Palettes[k-1].First
		}
		putU32(record[84:], palette)
		putU32(record[88:], uint32(i)+1)
		putF32(record[92:], in.Fade)
		shape := r.morphs.state(i)
		putU32(record[96:], shape)
		if !changed && *dst != packed {
			r.rememberCaster(uint32(j), in, dst, true)
			*dst = packed
			changed = true
		}
		if changed {
			uploads.add(offset, offset+instanceStride)
		}
		if j == batchEnd {
			// Counting sort leaves each group's exclusive end in rank. A
			// single group skips sorting and covers the whole instance list.
			batchEnd = len(r.order)
			if layout.active {
				batchEnd = layout.ends[len(r.batches)]
			} else if len(r.draws.groups) > 1 {
				group := uint32(r.draws.keys[len(r.batches)].tail)
				batchEnd = int(r.draws.rank[group])
			}
			r.batches = append(r.batches, batch{shadowOnly: split && r.shadowOnly[i], mesh: in.Mesh, material: in.Material, submesh: in.Submesh, lod: r.instLOD[i],
				mirrored: r.mirror[i], morphed: shape != 0, first: uint32(j), count: uint32(batchEnd - j), job: -1})
			current = &r.batches[len(r.batches)-1]
		}
		if in.Fade != 0 {
			current.fading = true
		}
		if in.MotionID != 0 && !current.shadowOnly && r.temporal() {
			r.motion.slots = append(r.motion.slots, uint32(j))
			if err := r.motion.add(r, p, in, current.lod, dst[:], palette, shape); err != nil {
				return err
			}
		}
	}
	if len(p.Billboards) != 0 && len(p.Views) != 0 {
		need = r.packQuads(p, &uploads, oldValid)
		r.instData = r.instData[:need]
	}
	if err := r.uploadMorphs(); err != nil {
		return err
	}
	if err := uploads.write(r.dev, r.instBuf, r.instData); err != nil {
		return err
	}
	if uploads.count != 0 {
		r.resident.visible = false
	}
	r.instValid = need
	return nil
}

// groupKey is the draw state instances are batched by, as a sort key:
// by mesh, unmorphed before morphed, submesh, LOD, material, then unmirrored
// before mirrored. When sorting, tail also holds the group's number, which
// makes every key distinct.
type groupKey struct {
	mesh     gfx.MeshID
	sub      uint64 // morphed << 63 | table class << 48 | submesh << 8 | LOD
	material gfx.MaterialID
	tail     uint64 // shadowOnly << 33 | mirrored << 32 | group number
}

func newGroupKey(in *gfx.Instance, lod uint8, mirrored, morphed bool) groupKey {
	k := groupKey{mesh: in.Mesh, sub: uint64(in.Submesh)<<8 | uint64(lod), material: in.Material}
	if mirrored {
		k.tail = 1 << 32
	}
	if morphed {
		k.sub |= 1 << 63
	}
	return k
}

func compareGroupKeys(a, b groupKey) int {
	switch {
	case a.mesh != b.mesh:
		return cmp.Compare(a.mesh, b.mesh)
	case a.sub != b.sub:
		return cmp.Compare(a.sub, b.sub)
	case a.material != b.material:
		return cmp.Compare(a.material, b.material)
	}
	return cmp.Compare(a.tail, b.tail)
}

// drawGroups sorts a frame's instances into draw order: by groupKey,
// then by packet index. A frame has far fewer groups than instances, so
// it sorts the distinct groups and then places the instances by counting,
// in O(n) rather than O(n log n) comparisons of instances. Each mesh
// uses a short chain, switching to a shared lookup table when many
// variants of that mesh would make a linear search expensive.
type drawGroups struct {
	epoch  uint64 // bumped every frame, which empties every mesh's chain
	groups []groupKey
	lookup map[groupKey]int32 // meshes with more than chainLimit groups
	next   []int32            // the next group of the same mesh, or -1
	of     []int32            // the group of each added instance
	rank   []int32            // group number -> count, then start, then exclusive end
	keys   []groupKey         // the groups, then in sorted order
	sorted []int32            // scratch for the placed instances
}

func (d *drawGroups) reset() {
	d.epoch++
	clear(d.lookup)
	d.groups = d.groups[:0]
	d.next = d.next[:0]
	d.of = d.of[:0]
}

const (
	chainLimit        = 8
	indexedHead int32 = -2
)

// add records the group of the next instance, of mesh m.
func (d *drawGroups) add(m *mesh, g groupKey) {
	// Packets often hold runs of one group.
	if n := len(d.of); n > 0 && d.groups[d.of[n-1]] == g {
		d.of = append(d.of, d.of[n-1])
		return
	}
	if m.drawEpoch != d.epoch {
		m.drawEpoch, m.drawHead, m.drawCount = d.epoch, -1, 0
	}
	for id := m.drawHead; id >= 0; id = d.next[id] {
		if d.groups[id] == g {
			d.of = append(d.of, id)
			return
		}
	}
	if m.drawHead == indexedHead {
		if id, ok := d.lookup[g]; ok {
			d.of = append(d.of, id)
			return
		}
	} else if m.drawCount == chainLimit {
		if d.lookup == nil {
			d.lookup = make(map[groupKey]int32, 2*chainLimit)
		}
		for id := m.drawHead; id >= 0; id = d.next[id] {
			d.lookup[d.groups[id]] = id
		}
		m.drawHead = indexedHead
	}
	id := int32(len(d.groups))
	d.groups = append(d.groups, g)
	d.next = append(d.next, m.drawHead)
	if m.drawHead == indexedHead {
		d.lookup[g] = id
	} else {
		m.drawHead = id
		m.drawCount++
	}
	d.of = append(d.of, id)
}

// sort reorders order, which holds the instances added in increasing
// packet index, by group and then packet index: a stable counting sort
// on the groups' sorted ranks.
func (d *drawGroups) sort(order []int32) {
	ng := len(d.groups)
	if ng < 2 {
		return
	}
	d.keys = slices.Grow(d.keys[:0], ng)
	for g, k := range d.groups {
		k.tail |= uint64(g)
		d.keys = append(d.keys, k)
	}
	slices.SortFunc(d.keys, compareGroupKeys)
	// rank[g] becomes the first place of group g in the sorted order.
	d.rank = slices.Grow(d.rank[:0], ng)[:ng]
	clear(d.rank)
	for _, g := range d.of {
		d.rank[g]++
	}
	at := int32(0)
	for _, k := range d.keys {
		g := uint32(k.tail)
		n := d.rank[g]
		d.rank[g] = at
		at += n
	}
	d.sorted = slices.Grow(d.sorted[:0], len(order))[:len(order)]
	for j, i := range order {
		g := d.of[j]
		d.sorted[d.rank[g]] = i
		d.rank[g]++
	}
	copy(order, d.sorted)
}

// probeFor returns 1 + the index of the first placed probe whose box holds
// pos, or 0 for the environment.
func probeFor(p *gfx.FramePacket, pos mgl32.Vec3) uint32 {
	for i := range min(len(p.Probes), MaxProbes) {
		b := &p.Probes[i]
		if pos[0] >= b.BoxMin[0] && pos[1] >= b.BoxMin[1] && pos[2] >= b.BoxMin[2] &&
			pos[0] <= b.BoxMax[0] && pos[1] <= b.BoxMax[1] && pos[2] <= b.BoxMax[2] {
			return uint32(i + 1)
		}
	}
	return 0
}

// acquireSurface returns the window's swapchain image for this frame,
// acquiring it on first use.
func (r *Renderer) acquireSurface() (gfx.SurfaceTexture, bool, error) {
	fs := &r.frameSurf
	if !fs.acquired {
		if r.surf == nil {
			return gfx.SurfaceTexture{}, false, fmt.Errorf("%w: a surface view needs a device with a window surface", gfx.ErrUnsupported)
		}
		tex, ok, err := r.surf.AcquireSurface()
		if err != nil {
			return gfx.SurfaceTexture{}, false, fmt.Errorf("render: acquire surface: %w", err)
		}
		fs.acquired, fs.ok, fs.tex = true, ok, tex
	}
	return fs.tex, fs.ok, nil
}

// encodeView writes view i's frame uniform and records every pass. A
// surface view with no swapchain image this frame is skipped, and so is a
// view of zero width or height (a collapsed dock panel): its targets are
// freed, so ReadView reports it as not rendered instead of returning an
// older picture.
func (r *Renderer) encodeView(p *gfx.FramePacket, i int) error {
	var setup passTimer
	capturing := r.captureProfile != nil && r.captureProfile.done != nil
	if capturing {
		setup.start(r)
	}
	v := &p.Views[i]
	var t *viewTargets
	var err error
	if v.Target == gfx.TargetSurface || v.Target == gfx.TargetPanel && v.Width > 0 && v.Height > 0 {
		st, ok, err := r.acquireSurface()
		if err != nil {
			return err
		}
		if !ok {
			r.stats.SkippedViews++
			return nil
		}
		// A resize can race acquisition. Never stretch the old view or
		// submit a viewport outside the acquired image.
		if v.Target == gfx.TargetPanel && (v.X >= st.Width || v.Y >= st.Height ||
			v.Width > st.Width-v.X || v.Height > st.Height-v.Y) {
			// The overlay preserves the surface. Do not expose stale or
			// undefined pixels behind it while waiting for the next layout.
			r.cmds.BeginPass(gfx.RenderPassDesc{Label: "panel.clear", Color: gfx.ColorAttachment{Target: st.Texture, Load: gfx.LoadClear}})
			r.cmds.EndPass()
			r.stats.SkippedViews++
			return nil
		}
		if t, err = r.surfaceTargets(i, st, v); err != nil {
			return err
		}
		r.stats.SurfaceFrames++
	} else if v.Width == 0 || v.Height == 0 {
		if t := r.slot(i); t.out != 0 {
			r.freeTargets(t, true)
		}
		r.stats.SkippedViews++
		return nil
	} else {
		r.setRole(r.slot(i), r.portals.role(i, v))
		if t, err = r.viewTargets(i, v.Width, v.Height); err != nil {
			return err
		}
	}
	// A raster-only view needs no storage buffer of ray results. The
	// preset may enable tracing without changing the bucket.
	if r.rt.on && t.rtOut == 0 && t.role != roleScene {
		if err := r.rtTargets(t, fmt.Sprintf("view%d", i)); err != nil {
			return err
		}
	}
	if t.role != roleScene {
		if err := r.preparePath(p, v, t, i); err != nil {
			return err
		}
		if err := r.prepareCaustics(p, v, t, i); err != nil {
			return err
		}
	}
	if err := r.prepareSkyAir(p, v, t, i); err != nil {
		return err
	}
	if err := r.prepareFogVolumes(p, v, t, i); err != nil {
		return err
	}
	if err := r.prepareClouds(p, v, t, i); err != nil {
		return err
	}
	if err := r.prepareOptics(v, t, i); err != nil {
		return err
	}
	if err := r.prepareAurora(v, t, i); err != nil {
		return err
	}
	if t.role != roleScene {
		if err := r.preparePixelGI(t, i); err != nil {
			return err
		}
	}
	r.cur = t
	r.stats.SceneSamples = 1
	if t.msColor != 0 {
		r.stats.SceneSamples = 4
	}
	r.stats.InternalWidth, r.stats.InternalHeight = t.w, t.h
	r.stats.OutputWidth, r.stats.OutputHeight = t.nativeW, t.nativeH
	if err := r.prepareVolume(t, &p.Environment); err != nil {
		return err
	}
	r.fillViewFrame(p, v, t, i)
	if err := r.prepareLook(p, v, t, i); err != nil {
		return err
	}
	if err := r.prepareRates(v, t); err != nil {
		return err
	}
	if err := t.indirect.upload(r, t, v); err != nil {
		return err
	}
	if err := t.path.upload(r, t, p, v); err != nil {
		return err
	}
	if err := t.caustics.upload(r, t, v); err != nil {
		return err
	}
	if err := r.resident.dispatch(r, t); err != nil {
		return err
	}
	if err := r.dev.WriteBuffer(t.uniform, 0, r.frameData[:]); err != nil {
		return err
	}
	if r.builtins {
		if r.cfg.VirtualShadows {
			if err := r.uploadShadowPages(t); err != nil {
				return err
			}
		}
		if err := t.lb.dispatch(r); err != nil {
			return err
		}
		if err := t.lb.upload(r.dev); err != nil {
			return err
		}
	}

	color, format := t.out, t.outFormat
	if r.builtins {
		color, format = t.hdr, hdrFormat
	}
	r.ctx = gfx.PassContext{Samples: 1,
		Packet: p, View: v, ViewIndex: i, Cmds: &r.cmds, Pipelines: r.cache,
		FrameGroup: t.frameGroup, ColorFormat: format, Depth: gfx.ReverseZDepth(true),
		Width: t.w, Height: t.h, Color: color, DepthTarget: t.depth,
		ColorLoad: gfx.LoadClear, DepthLoad: gfx.LoadClear, ClearColor: v.Clear,
	}
	ctx := &r.ctx
	post := false
	if capturing {
		setup.finishCaptureStage(r, "View preparation", i)
	}
	for k := range r.passes.entries {
		e := &r.passes.entries[k]
		// The single-sample prepass feeds SSAO and the depth pyramid.
		// Opaque geometry writes fresh per-sample depth for sky and particles.
		if e.order == gfx.PassOpaque && ctx.Samples == 1 && t.msColor != 0 {
			ctx.Color, ctx.DepthTarget, ctx.DepthLoad, ctx.Samples = t.msColor, t.msDepth, gfx.LoadClear, 4
		}
		if e.order >= gfx.PassPost && t.role == roleScene {
			break
		}
		if r.builtins && !post && e.order >= gfx.PassPost {
			if ctx.Samples > 1 {
				t.resolveScene(ctx.Cmds)
				ctx.DepthTarget, ctx.Samples = t.depth, 1
			}
			post = true
			ctx.Width, ctx.Height = t.nativeW, t.nativeH
			ctx.Color, ctx.ColorFormat, ctx.ColorLoad = t.out, t.outFormat, gfx.LoadClear
		}
		var timer passTimer
		if r.profile != nil || r.captureProfile != nil {
			timer.start(r)
		}
		if !e.own {
			r.cmds.BeginPass(r.passFor(ctx, e.pass))
		}
		err := e.pass.Encode(ctx)
		if r.rates.drawing {
			err = r.endRated(ctx, e.pass, err)
		}
		if !e.own {
			r.cmds.EndPass()
			ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
		}
		if r.profile != nil || r.captureProfile != nil {
			timer.finish(r, e.pass.Name(), i)
		}
		if err != nil {
			return fmt.Errorf("render: pass %q, view %d: %w", e.pass.Name(), i, err)
		}
	}
	if capturing {
		setup.start(r)
		defer setup.finishCaptureStage(r, "View output", i)
	}
	if t.role == roleScene {
		if ctx.Samples > 1 {
			t.resolveScene(ctx.Cmds)
		}
		return r.finishPortal(ctx, t)
	}
	if ctx.ColorLoad == gfx.LoadClear && (!r.builtins || post) {
		// No pass drew the output: still clear it (colour alone: it may be
		// the swapchain image, of another size than the depth target).
		r.cmds.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: ctx.Color, Clear: ctx.ClearColor}})
		r.cmds.EndPass()
	}
	if len(r.feedback.streams) > 0 {
		t.feedbackFrame = r.stats.Frames + 1
		t.feedbackKey = feedbackKey{r.feedback.depthRevision, v.View, v.Proj, t.w, t.h, len(p.Instances), i}
	}
	if t.swap != 0 {
		return r.encodeBlit(t)
	}
	if t.role == roleTexture {
		return r.showView(v, t)
	}
	return nil
}

// viewPass is a render pass on the context's colour and depth targets.
func (r *Renderer) viewPass(ctx *gfx.PassContext) gfx.RenderPassDesc {
	return gfx.RenderPassDesc{
		Color:    gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
		HasDepth: true,
		Depth:    gfx.DepthAttachment{Target: ctx.DepthTarget, Load: ctx.DepthLoad, Clear: gfx.DepthClearReverseZ},
		Width:    ctx.Width, Height: ctx.Height, // the view's part of its bucket-sized targets
	}
}

// ReadView implements [gfx.Renderer].
func (r *Renderer) ReadView(i int, dst []byte) error {
	if i < 0 || i >= len(r.views) || r.views[i].out == 0 {
		return fmt.Errorf("render: view %d has not been rendered", i)
	}
	if r.views[i].surface {
		return fmt.Errorf("%w: view %d draws to the window surface and cannot be read back", gfx.ErrUnsupported, i)
	}
	t := &r.views[i]
	if t.outFormat == hdrFormat || t.outFormat == gfx.FormatRGB10A2Unorm {
		return r.readSDR(i, dst)
	}
	return gfx.ReadPixelsRegion(r.dev, t.out, t.outFormat, t.nativeW, t.nativeH, dst) // the view's part of its bucket-sized output
}

// TargetSize returns the size view i's render targets are allocated at:
// the view's size rounded up to a size bucket, or larger while a shrink
// is debounced (see targets.go). It is 0 by 0 for a view not drawn.
func (r *Renderer) TargetSize(i int) (w, h uint32) {
	if i < 0 || i >= len(r.views) {
		return 0, 0
	}
	return r.views[i].bw, r.views[i].bh
}

// Stats implements [gfx.Renderer].
func (r *Renderer) Stats() gfx.RenderStats {
	s := r.stats
	s.Passes = len(r.passes.entries)
	s.FramesInFlight = r.cfg.FramesInFlight
	s.DeferredPending = r.deletion.pending()
	s.DeferredFreed = r.deletion.freed
	s.DeferredBytes = r.deletion.bytes
	s.Pipelines = r.cache.Stats()
	s.Device = r.dev.Stats()
	s.Memory.Live = s.Device.Memory
	s.Memory.Total = s.Memory.Live.Total()
	s.Memory.Budget = r.textureBudget(s.Device)
	s.PendingBVHs, s.MeshBVHs = r.rt.bvh.stats()
	return s
}

// Close implements [gfx.Renderer]. It waits for the GPU, then frees
// everything the renderer created, deferred objects included.
func (r *Renderer) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	for u := range r.pendingMeshes {
		u.Cancel()
	}
	var errs []error
	if err := r.index.close(); err != nil {
		errs = append(errs, err)
	}
	if r.last != 0 {
		errs = append(errs, r.dev.Wait(r.last))
	}
	if a := r.adaptive; a != nil && a.probes != nil {
		_, _, err := a.probes(true)
		errs = append(errs, err)
		a.probes = nil
	}
	if a := r.adaptive; a != nil && a.poll != nil {
		_, _, err := a.poll(true)
		errs = append(errs, err)
		a.poll = nil
	}
	if r.fidelity != nil {
		errs = append(errs, r.fidelity.close())
		r.fidelity = nil
	}
	r.displaced.free(r)
	r.trails.free(r)
	r.grass.free(r)
	r.hair.free(r)
	r.cloths.free(r)
	r.live.free(r)
	r.portals.free(r)
	r.outlines.release(r)
	errs = append(errs, r.autoGI.stop(), r.cache.close(), r.rt.bvh.close())
	r.autoGI = automaticGI{}
	var handles []core.Handle[mesh]
	for h, m := range r.meshes.All() {
		m.deformation.free(r)
		m.cloth.free(r)
		m.ripples.free(r)
		m.sea.free(r)
		r.Defer(m.vbuf.Resource())
		r.Defer(m.ibuf.Resource())
		m.morphs.free(r)
		handles = append(handles, h)
	}
	for _, h := range handles {
		r.meshes.Remove(h)
	}
	var mats []core.Handle[material]
	for h, m := range r.materials.All() {
		m.free(r)
		mats = append(mats, h)
	}
	for _, h := range mats {
		r.materials.Remove(h)
	}
	r.defMat.free(r)
	r.table.release(r)
	for id := range r.textures {
		r.Defer(id.Resource())
	}
	clear(r.textures)
	for i := range r.views {
		r.freeTargets(&r.views[i], false)
	}
	r.Defer(r.hud.texture.Resource())
	r.looks.free(r)
	r.look.free(r)
	r.shared.free(r)
	r.rayLights.free(r)
	r.neural.free(r)
	for _, id := range r.reference {
		r.Defer(id.Resource())
	}
	r.rt.free(r)
	r.pixelGI.free(r)
	r.path.free(r)
	r.caustics.free(r)
	r.gi.free(r)
	r.feedback.free(r)
	r.effects.free(r)
	r.cull.free(r)
	r.animation.free(r)
	r.resident.free(r)
	r.gpuCasters.free(r)
	r.clusterCompute.free(r)
	r.decals.free(r)
	r.capsules.free(r)
	r.air.free(r)
	r.clouds.free(r)
	r.strikes.free(r)
	r.optics.free(r)
	r.aurora.free(r)
	r.plumes.close(r)
	r.liquids.close(r)
	r.morphs.free(r)
	if r.casters.buf != 0 {
		r.Defer(r.casters.buf.Resource())
		r.casters = casterStream{}
	}
	r.motion.release(r)
	if r.instBuf != 0 {
		r.Defer(r.instBuf.Resource())
		r.instBuf, r.instCap = 0, 0
		r.instLowFrames, r.instLowPeak = 0, 0
	}
	r.lay.release(r)
	r.deletion.flush(r.release, func(res gfx.Resource, err error) {
		errs = append(errs, fmt.Errorf("render: release %s: %w", res, err))
	})
	return errors.Join(errs...)
}

// Fixed offsets avoid the per-component loop and slice bounds checks in
// this hot path. The GPU expects matrix columns followed by linear colour.
func putInstanceBase(dst *[instanceStride]byte, in *gfx.Instance) {
	putF32(dst[0:], in.Transform[0])
	putF32(dst[4:], in.Transform[1])
	putF32(dst[8:], in.Transform[2])
	putF32(dst[12:], in.Transform[3])
	putF32(dst[16:], in.Transform[4])
	putF32(dst[20:], in.Transform[5])
	putF32(dst[24:], in.Transform[6])
	putF32(dst[28:], in.Transform[7])
	putF32(dst[32:], in.Transform[8])
	putF32(dst[36:], in.Transform[9])
	putF32(dst[40:], in.Transform[10])
	putF32(dst[44:], in.Transform[11])
	putF32(dst[48:], in.Transform[12])
	putF32(dst[52:], in.Transform[13])
	putF32(dst[56:], in.Transform[14])
	putF32(dst[60:], in.Transform[15])
	putF32(dst[64:], in.Color[0])
	putF32(dst[68:], in.Color[1])
	putF32(dst[72:], in.Color[2])
	putF32(dst[76:], in.Color[3])
}

func putFloats(dst []byte, f []float32) {
	for i, v := range f {
		binary.LittleEndian.PutUint32(dst[i*4:], math.Float32bits(v))
	}
}

// uploadBytes borrows pointer-free words or matrices in GPU byte order. Callers
// must treat the view as read-only. Device.WriteBuffer copies its input
// before returning, so the owner can reuse the source after the call.
func uploadBytes[T float32 | uint32 | mgl32.Mat4](words []T) []byte {
	var element T
	return unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(words))), len(words)*int(unsafe.Sizeof(element)))
}

func floatBytes(f []float32) []byte {
	if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 {
		return uploadBytes(f)
	}
	b := make([]byte, len(f)*4)
	putFloats(b, f)
	return b
}

func uint32Bytes(u []uint32) []byte {
	if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 {
		return uploadBytes(u)
	}
	b := make([]byte, len(u)*4)
	for i, v := range u {
		binary.LittleEndian.PutUint32(b[i*4:], v)
	}
	return b
}

// The tighter limit wins when a user cap and a device report coexist.
func (r *Renderer) textureBudget(s gfx.DeviceStats) uint64 {
	limit := r.cfg.VRAMBudget
	if s.HeapBudget != 0 && (limit == 0 || s.HeapBudget < limit) {
		return s.HeapBudget
	}
	return limit
}
