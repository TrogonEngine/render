// Package scenerender draws a world: it is the bridge between the world
// store, the asset registry and the renderer (blueprint §3 stage 4, §6).
//
// Each frame, after transform propagation and before render.publish, it
// reads one world's gfx.mesh_instance and gfx.light components with their
// world.global_transform and appends instances and lights to the back
// frame packet. The mesh and material assets those components name are
// requested from the asset registry, uploaded to the renderer when they
// arrive, and uploaded again when they hot-reload. An instance whose mesh
// is not uploaded yet, or failed to load, is not drawn. Each submesh of a
// mesh is drawn with the instance's material if it names one, and with the
// mesh's own material for that submesh otherwise.
//
// The gfx.camera of Config.Camera, or else the first one in storage order,
// becomes the packet's view, and
// the first gfx.sun its sun and the first gfx.fog its fog. A gfx.lens on the
// camera's entity is the view's lens; gfx.decal components become decals
// once their material has loaded. A gfx.morph_weights blends the mesh of its
// entity towards its morph targets. A gfx.portal is a mirror, or a way to
// look at another place. A gfx.screen shows a camera on its mesh, and a
// gfx.video a film that Config.Video opens. A gfx.volume draws the smoke or
// fire of a baked OpenVDB file. Where the view draws is configuration: into
// the window's swapchain image, or offscreen at a fixed size. A world
// without a camera adds no view: the composition root, or an agent API
// capture, says where to look.
//
// The plugin also installs a [gfx.SceneExtractor], so an agent API capture
// can draw any world, not only the one drawn each frame.
//
// Config.Shaders binds shader programs to WGSL assets (§6 shader hot
// reload): each time a bound asset loads or reloads (a save of the file or
// of one of its #includes re-bakes it), the program's source is replaced
// with the asset's. Where the renderer can (gfx.BackgroundShaderReloader),
// the program's variants and pipelines are rebuilt on its background
// builder and swapped in at the start of a later frame, so no frame waits
// on the compile. A source that does not compile keeps the last good
// pipelines; the error is logged once with the asset file and line, and
// reported by ShaderStatus.
//
// When the renderer is rebuilt (a new gfx.Renderer resource), every upload
// is made again on the new one from the loaded assets.
//
// A frame that ran no tick skips extraction, and draws the last packet
// again, when nothing the last extraction read has changed (blueprint
// §15.1): the world drawn (same world, same epoch, store change counter
// unchanged, see world.Store.Changes), the uploads (no asset loading, none
// reloaded), the renderer, the view's size, and on a play world the
// frame's alpha, unless nothing drawn moved between the last two ticks.
// See gfx.Packets.Extract. With RedrawOnChange, unchanged worlds can also
// reuse their last viewport contribution when a tick forces publication.
//
// On a play world, every entity is drawn between its pose at the previous
// tick and its current world.global_transform, blended by the frame's
// alpha (blueprint §3 "Render interpolation"), so motion is smooth at any
// frame rate. The world store says where an entity has nothing to blend
// from (new, loaded, reparented, teleported): it is then drawn where it
// is. An entity spawned since the last tick has no world pose yet, so it is
// not drawn until that tick places it (drawing it would show it at the
// origin for a frame or two). Edit worlds, which do not tick, and agent
// API captures draw the current pose.
//
// Once a frame the plugin also reports the renderer's live GPU memory
// into the asset plugin's [assets.VRAM] account, so the asset loader's
// mip dropping sees what the renderer holds (see reportVRAM).
//
// Unused uploads are released after two consecutive frames without a
// reference from the published viewport or a live world capture. When
// budget permits, the viewport restores dropped mip levels one at a time.
// Levels left out of the CPU asset cannot be restored without a reload.
package scenerender

import (
	"cmp"
	"image"
	"log/slog"
	"math"
	"time"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/platform"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render/video"
)

// ID is the plugin's ID.
const ID = "scenerender"

// SystemExtract is the PostUpdate system that fills the frame packet.
const SystemExtract = "scenerender.extract"

// Config configures the [Plugin].
type Config struct {
	// Skin returns immutable vertex influences when a mesh asset is loaded.
	// Pose supplies current mesh-local joint transforms per entity. Both are
	// optional. A positive MotionRadius supplies a fixed bound on local
	// displacement in metres. Zero estimates it from each pose and morph.
	Skin         func(mesh uuid.UUID) []gfx.Influence
	Pose         func(entity uuid.UUID) []mgl32.Mat4
	MotionRadius float32
	// Partition filters viewport mesh demand before any new asset request.
	Partition Partition
	// GeometryUploadBytes limits detail transfers across all paged meshes
	// in one extraction. Zero uses 1 MiB. Coarse roots load immediately.
	GeometryUploadBytes int
	// OnDemand exposes ExtractWorld without extracting a viewport every
	// frame. The caller supplies its own camera and decides when to draw.
	OnDemand bool
	// World names the world to draw. Empty draws the first live world, in
	// creation order.
	World string
	// Camera is the entity whose gfx.camera to draw. The zero UUID draws the
	// first one, in storage order. Where several people play in one world,
	// each has a camera in it, and each machine draws its own.
	Camera uuid.UUID
	// Surface makes the camera draw into the window's swapchain image,
	// sized from the platform.Window resource. Otherwise it draws offscreen
	// at Width by Height; a zero size adds no view.
	Surface bool
	// OverrideViewport may supply an alternate preview before the normal
	// world is extracted. Return true after filling the back packet, or
	// false without modifying it. Register a Packets change source for
	// preview changes between ticks. Captures still extract the world.
	OverrideViewport func(gfx.Renderer, *gfx.FramePacket, image.Rectangle) bool
	// ViewportLighting applies a preview look after scene extraction, even
	// when reusing a snapshot. It never changes the world or alternate panels.
	ViewportLighting func(*gfx.DirectionalLight, *gfx.Environment)
	// Panel optionally restricts the surface view to a physical pixel
	// rectangle within the framebuffer. Called on the app thread.
	Panel         func(width, height int) image.Rectangle
	Width, Height uint32
	// Log receives load and upload errors, once per asset; nil means
	// slog.Default().
	Log *slog.Logger
	// Shaders binds shader programs, by name, to the WGSL assets that
	// hot-reload them. Each program must be registered with the renderer
	// (gfx.Renderer.RegisterShader) before its asset loads: the binding
	// replaces its source, it does not register it.
	Shaders map[string]assets.GUID
	// Video opens the film that a gfx.video names. It runs on the app
	// thread, once for each entity; a film that takes long to open can start
	// as a decoder that opens it in its first Decode.
	Video func(name uuid.UUID) (video.Decoder, error)
	// OnPendingChanged requests a redraw when the number of instances
	// awaiting uploads changes. Runs on the host thread after extraction.
	OnPendingChanged func()
}

// Plugin draws a world through the renderer. It requires the world store,
// the renderer and the asset registry.
type Plugin struct {
	partition                    partitionState
	geometryTurn                 int
	geometryStats                GeometryStats
	geometryHeadroom             uint64
	geometry, virtual, streaming bool
	streams                      []*streamedMesh
	core.BasePlugin
	cfg Config
	log *slog.Logger

	app   *core.App
	reg   assets.Registry
	r     gfx.Renderer
	scope assets.ScopeID

	vram      assets.VRAM     // nil without one
	vramLive  gfx.MemoryBytes // the renderer's memory as last reported
	vramFrame uint64          // the frame of the last report

	mips       mipSchedule
	publishing uint64                 // packet publication the next draw contributes to
	capture    *core.World            // non-nil during an on-demand extraction
	bound      map[gfx.TextureID]bool // scratch for sweep
	retired    []gfx.TextureID        // replaced textures awaiting material rebinding
	meshes     map[uuid.UUID]*meshEntry
	materials  map[uuid.UUID]*materialEntry
	textures   map[assets.GUID]*textureEntry
	shaders    []*shaderEntry // Config.Shaders, by program name
	impostors  map[impostorKey]*impostorEntry
	// What the gfx.screen of each entity shows.
	screenPictures map[uuid.UUID]*screenEntry
	films          map[uuid.UUID]*filmEntry // by the entity that shows it
	clips          map[uuid.UUID]*clipEntry // by the asset that gfx.volume names
	clipPlayers    map[uuid.UUID]*clipPlayer
	bake           *impostorBake   // the picture being made, or nil
	tasks          *core.TaskGroup // nil in tests: bake at once

	// Per-frame state, kept here so a frame allocates nothing. The
	// world's store and views are borrowed: draw sets them and clears
	// them before it returns.
	frame            uint64 // the last frame a world was drawn in
	packet           *gfx.FramePacket
	store            world.Store                                                 //god3:borrowed
	inst             world.View[gfx.MeshInstance, *gfx.MeshInstance]             //god3:borrowed
	morphs           world.View[gfx.MorphWeights, *gfx.MorphWeights]             //god3:borrowed
	lights           world.View[gfx.SceneLight, *gfx.SceneLight]                 //god3:borrowed
	cameras          world.View[gfx.Camera, *gfx.Camera]                         //god3:borrowed
	suns             world.View[gfx.Sun, *gfx.Sun]                               //god3:borrowed
	fogs             world.View[gfx.SceneFog, *gfx.SceneFog]                     //god3:borrowed
	decals           world.View[gfx.SceneDecal, *gfx.SceneDecal]                 //god3:borrowed
	lenses           world.View[gfx.SceneLens, *gfx.SceneLens]                   //god3:borrowed
	pictures         world.View[gfx.SceneImpostor, *gfx.SceneImpostor]           //god3:borrowed
	capsules         world.View[gfx.CapsuleShadow, *gfx.CapsuleShadow]           //god3:borrowed
	plays            world.View[gfx.SceneClipPlay, *gfx.SceneClipPlay]           //god3:borrowed
	clothes          world.View[gfx.SceneCloth, *gfx.SceneCloth]                 //god3:borrowed
	clothBodies      world.View[gfx.SceneClothCollider, *gfx.SceneClothCollider] //god3:borrowed
	cloths           sceneCloths
	trackFields      world.View[gfx.SceneTracks, *gfx.SceneTracks]           //god3:borrowed
	trackSources     world.View[gfx.SceneTrackSource, *gfx.SceneTrackSource] //god3:borrowed
	tracks           sceneTracks
	grassFields      world.View[gfx.SceneGrass, *gfx.SceneGrass]               //god3:borrowed
	grassPushers     world.View[gfx.SceneGrassPusher, *gfx.SceneGrassPusher]   //god3:borrowed
	hairVolumes      world.View[gfx.SceneHairVolume, *gfx.SceneHairVolume]     //god3:borrowed
	portals          world.View[gfx.ScenePortal, *gfx.ScenePortal]             //god3:borrowed
	screens          world.View[gfx.SceneScreen, *gfx.SceneScreen]             //god3:borrowed
	videos           world.View[gfx.SceneVideo, *gfx.SceneVideo]               //god3:borrowed
	volumes          world.View[gfx.SceneVolume, *gfx.SceneVolume]             //god3:borrowed
	global           world.View[world.GlobalTransform, *world.GlobalTransform] //god3:borrowed
	eye              mgl32.Vec3                                                // the camera's position, with hasEye
	hasEye           bool
	withMesh         []core.ComponentID
	withLight        []core.ComponentID
	withCamera       []core.ComponentID
	withSun          []core.ComponentID
	withFog          []core.ComponentID
	withClothBody    []core.ComponentID
	withTracks       []core.ComponentID
	withTrackSource  []core.ComponentID
	withGrass        []core.ComponentID
	withGrassPusher  []core.ComponentID
	withHairVolume   []core.ComponentID
	withDecal        []core.ComponentID
	withPortal       []core.ComponentID
	withVideo        []core.ComponentID
	withVolume       []core.ComponentID
	visitMesh        func(world.Entity) bool
	visitLight       func(world.Entity) bool
	visitCamera      func(world.Entity) bool
	visitSun         func(world.Entity) bool
	visitFog         func(world.Entity) bool
	visitClothBody   func(world.Entity) bool
	visitTracks      func(world.Entity) bool
	visitTrackSource func(world.Entity) bool
	visitGrass       func(world.Entity) bool
	visitGrassPusher func(world.Entity) bool
	visitHairVolume  func(world.Entity) bool
	visitDecal       func(world.Entity) bool
	visitPortal      func(world.Entity) bool
	visitVideo       func(world.Entity) bool
	visitVolume      func(world.Entity) bool
	viewRect         image.Rectangle // the camera's physical rectangle this frame
	alpha            float32         // the blend from previous to current; 1 draws current
	play             bool            // a play world: draw only what a tick has placed
	blended          world.GlobalTransform
	scratch          []float32 // weights, by target
	pending          int       // instances left out this frame: an asset still loading
	moving           bool      // an entity drawn has a previous pose unlike its current one
	last             lastFrame
	snapshot         viewportSnapshot
	changes          instanceChanges
	filmStep         time.Duration // of this extraction
	skies            skies
	extracted        uint64
	textureID        func(assets.GUID) gfx.TextureID
	desc             gfx.MaterialDesc // scratch for updateMaterial
}

// lastFrame is what the last frame's extraction read, for the change
// source that lets a zero-tick frame skip extraction.
type lastFrame struct {
	w              *core.World // nil: nothing was drawn
	epoch, changes uint64
	pending        int
	viewRect       image.Rectangle
	play, moving   bool
	skies          bool // Plugin.skies moved
	alpha          float32
}

// New returns the plugin.
func New(cfg Config) *Plugin {
	p := &Plugin{
		cfg:             cfg,
		bound:           map[gfx.TextureID]bool{},
		meshes:          map[uuid.UUID]*meshEntry{},
		materials:       map[uuid.UUID]*materialEntry{},
		textures:        map[assets.GUID]*textureEntry{},
		impostors:       map[impostorKey]*impostorEntry{},
		withMesh:        []core.ComponentID{gfx.MeshInstanceComponentID, world.GlobalTransformComponentID},
		withLight:       []core.ComponentID{gfx.SceneLightComponentID, world.GlobalTransformComponentID},
		withCamera:      []core.ComponentID{gfx.CameraComponentID, world.GlobalTransformComponentID},
		withSun:         []core.ComponentID{gfx.SunComponentID, world.GlobalTransformComponentID},
		withClothBody:   []core.ComponentID{gfx.SceneClothColliderComponentID, world.GlobalTransformComponentID},
		withTracks:      []core.ComponentID{gfx.SceneTracksComponentID},
		withTrackSource: []core.ComponentID{gfx.SceneTrackSourceComponentID, world.GlobalTransformComponentID},
		withGrass:       []core.ComponentID{gfx.SceneGrassComponentID},
		withGrassPusher: []core.ComponentID{gfx.SceneGrassPusherComponentID, world.GlobalTransformComponentID},
		withHairVolume:  []core.ComponentID{gfx.SceneHairVolumeComponentID, world.GlobalTransformComponentID},
		withFog:         []core.ComponentID{gfx.SceneFogComponentID, world.GlobalTransformComponentID},
		withDecal:       []core.ComponentID{gfx.SceneDecalComponentID, world.GlobalTransformComponentID},
		withPortal:      []core.ComponentID{gfx.ScenePortalComponentID, world.GlobalTransformComponentID},
		withVideo:       []core.ComponentID{gfx.SceneVideoComponentID},
		withVolume:      []core.ComponentID{gfx.SceneVolumeComponentID, world.GlobalTransformComponentID},
	}
	p.visitMesh = p.drawMesh
	p.visitLight = p.drawLight
	p.visitCamera = p.drawCamera
	p.visitSun = p.drawSun
	p.visitFog = p.drawFog
	p.visitClothBody = p.drawClothBody
	p.visitTracks, p.visitTrackSource = p.drawTracks, p.drawTrackSource
	p.visitGrass, p.visitGrassPusher = p.drawGrass, p.drawGrassPusher
	p.visitHairVolume = p.drawHairVolume
	p.visitDecal = p.drawDecal
	p.visitPortal = p.drawPortal
	p.visitVideo = p.playFilm
	p.visitVolume = p.drawVolume
	p.textureID = p.uploadedTexture
	return p
}

// ID implements [core.Plugin].
func (*Plugin) ID() string { return ID }

// Requires implements [core.Plugin].
func (*Plugin) Requires() []core.Capability {
	return []core.Capability{world.Capability, gfx.CapRenderer, assets.CapAssets}
}

// RegisterComponents installs the scene schema on a world host without
// requiring a device or renderer. Call it after the world plugin builds.
func RegisterComponents(app *core.App) error {
	return world.Register(app, append(skyComponents(),
		world.Define[gfx.MeshInstance](gfx.DefaultMeshInstance()),
		world.Define[gfx.SceneLight](gfx.DefaultSceneLight()),
		world.Define[gfx.Camera](gfx.DefaultCamera()),
		world.Define[gfx.Sun](gfx.DefaultSun()),
		world.Define[gfx.SceneFog](gfx.DefaultSceneFog()),
		world.Define[gfx.SceneDecal](gfx.DefaultSceneDecal()),
		world.Define[gfx.SceneLens](gfx.DefaultSceneLens()),
		world.Define[gfx.MorphWeights](gfx.DefaultMorphWeights()),
		world.Define[gfx.SceneImpostor](gfx.DefaultSceneImpostor()),
		world.Define[gfx.CapsuleShadow](gfx.DefaultCapsuleShadow()),
		world.Define[gfx.SceneClipPlay](gfx.DefaultSceneClipPlay()),
		world.Define[gfx.SceneCloth](gfx.DefaultSceneCloth()),
		world.Define[gfx.SceneClothCollider](gfx.DefaultSceneClothCollider()),
		world.Define[gfx.SceneTracks](gfx.DefaultSceneTracks()),
		world.Define[gfx.SceneTrackSource](gfx.DefaultSceneTrackSource()),
		world.Define[gfx.SceneGrass](gfx.DefaultSceneGrass()),
		world.Define[gfx.SceneGrassPusher](gfx.DefaultSceneGrassPusher()),
		world.Define[gfx.SceneHairVolume](gfx.DefaultSceneHairVolume()),
		world.Define[gfx.ScenePortal](gfx.DefaultScenePortal()),
		world.Define[gfx.SceneScreen](gfx.DefaultSceneScreen()),
		world.Define[gfx.SceneVideo](gfx.DefaultSceneVideo()),
		world.Define[gfx.SceneVolume](gfx.DefaultSceneVolume()),
	)...)
}

// Build registers the components and the extraction system.
func (p *Plugin) Build(app *core.App) error {
	if err := p.cfg.Partition.validate(); err != nil {
		return err
	}
	if (p.cfg.Skin == nil) != (p.cfg.Pose == nil) {
		return core.Codef(core.CodeInvalid, "scenerender: supply both Skin and Pose for animated meshes")
	}
	if !finite(p.cfg.MotionRadius) || p.cfg.MotionRadius < 0 {
		return core.Codef(core.CodeInvalid, "scenerender: invalid animation motion radius")
	}
	if p.cfg.GeometryUploadBytes != 0 && p.cfg.GeometryUploadBytes < 4 {
		return core.Codef(core.CodeInvalid, "scenerender: geometry upload budget must allow at least four bytes")
	}
	p.log = p.cfg.Log
	if p.log == nil {
		p.log = slog.Default()
	}
	if err := RegisterComponents(app); err != nil {
		return err
	}
	app.SetResource[gfx.SceneExtractor](p)
	collect := core.System{
		Name:      "scenerender.collect",
		WritesRes: core.Types(core.T[gfx.Renderer](), core.T[assets.Registry]()),
		Run:       p.collect,
	}
	if p.cfg.OnDemand {
		return app.AddSystem(core.PostUpdate, collect)
	}
	collect.After = []string{"render.publish"}
	collect.ReadsRes = core.Types(core.T[*gfx.Packets]())
	if err := app.AddSystem(core.PostUpdate, collect); err != nil {
		return err
	}
	systems, ok := app.Resource[world.Systems]()
	if !ok {
		return core.Codef(core.CodeInternal, "scenerender: no world.Systems resource")
	}
	return systems.AddSystem(core.PostUpdate, world.System{
		Decl: core.System{
			Name:   SystemExtract,
			After:  []string{"world.propagate_edit"},
			Before: []string{"render.publish"},
			Reads: core.Types(core.T[gfx.MeshInstance](), core.T[gfx.SceneLight](), core.T[gfx.Camera](), core.T[gfx.Sun](),
				core.T[gfx.SceneFog](), core.T[gfx.SceneDecal](), core.T[gfx.SceneLens](), core.T[gfx.MorphWeights](), core.T[gfx.SceneImpostor](), core.T[gfx.CapsuleShadow](), core.T[gfx.ScenePortal](), core.T[gfx.SceneScreen](), core.T[gfx.SceneVideo](),
				core.T[gfx.SceneFogVolume](), core.T[gfx.SceneAir](), core.T[gfx.SceneAurora](), core.T[gfx.SceneSkyOptics](), core.T[gfx.SceneClouds](), core.T[gfx.SceneClipPlay](), core.T[gfx.SceneCloth](), core.T[gfx.SceneClothCollider](), core.T[gfx.SceneTracks](), core.T[gfx.SceneTrackSource](), core.T[gfx.SceneGrass](), core.T[gfx.SceneGrassPusher](), core.T[gfx.SceneHairVolume](),
				core.T[gfx.SceneVolume](), core.T[gfx.ScenePostVolume](), core.T[gfx.SceneHeatHaze](),
				core.T[world.GlobalTransform]()),
			ReadsRes:  core.Types(core.T[platform.Window]()),
			WritesRes: core.Types(core.T[*gfx.Packets](), core.T[gfx.Renderer](), core.T[assets.Registry](), core.T[assets.VRAM]()),
		},
		Derived: true, // it writes no world state, so it runs on edit worlds too
		Run:     p.extract,
	})
}

// Init takes the registry and renderer and opens the plugin's asset scope.
func (p *Plugin) Init(app *core.App) error {
	p.app = app
	p.reg = app.MustResource[assets.Registry]()
	p.r = app.MustResource[gfx.Renderer]()
	p.vram, _ = app.Resource[assets.VRAM]()
	s, err := p.reg.NewScope(ID)
	if err != nil {
		return err
	}
	p.scope = s
	if p.tasks, err = app.NewTaskGroup("scenerender.impostors", nil); err != nil {
		return err
	}
	if err := p.bindShaders(); err != nil {
		return err
	}
	if pk, ok := app.Resource[*gfx.Packets](); ok && !p.cfg.OnDemand {
		pk.AddChangeSource(p.changed)
	}
	return nil
}

// SetWorld selects a different viewport source between frames and
// invalidates the previous extraction, even if both stores are idle.
func (p *Plugin) SetWorld(name string) {
	if p.cfg.World != name {
		p.cfg.World = name
		p.snapshot.drop()
		p.last = lastFrame{}
	}
}

// Extractions returns how many frames the plugin filled a packet in.
func (p *Plugin) Extractions() uint64 { return p.extracted }

// changed is the plugin's change source (see gfx.Packets.Extract): it
// reports whether the world drawn last frame, or anything else the
// extraction read, has changed since. It brings the uploads up to date
// first: a load that finished or a hot reload is a change.
func (p *Plugin) changed(t core.FrameTime) bool {
	l := &p.last
	if p.cfg.Pose != nil && t.Ticks > 0 {
		return true
	}
	if l.w == nil || !l.w.Alive() || l.w.Epoch() != l.epoch || l.pending > 0 {
		return true
	}
	if s, ok := world.StoreOf(l.w); !ok || s.Changes() != l.changes {
		return true
	}
	if r, ok := p.app.Resource[gfx.Renderer](); !ok || r != p.r {
		return true
	}
	if p.refresh() {
		p.snapshot.valid = false
		return true
	}
	if p.bounds(p.app.Resource[platform.Window]()) != l.viewRect {
		return true
	}
	if p.skiesChanged() {
		return true
	}
	return l.play && (l.moving || l.skies) && (t.Ticks > 0 || t.Alpha != l.alpha)
}

// bounds returns the physical rectangle of the view this frame.
func (p *Plugin) bounds(win platform.Window, ok bool) image.Rectangle {
	if !p.cfg.Surface {
		return image.Rect(0, 0, int(p.cfg.Width), int(p.cfg.Height))
	}
	if !ok || win == nil {
		return image.Rectangle{}
	}
	w, h := win.FramebufferSize()
	if w <= 0 || h <= 0 {
		return image.Rectangle{}
	}
	frame := image.Rect(0, 0, w, h)
	if p.cfg.Panel != nil {
		return p.cfg.Panel(w, h).Intersect(frame)
	}
	return frame
}

// Shutdown frees every upload and releases the asset scope. It runs before
// the renderer's, which the plugin requires.
func (p *Plugin) Shutdown(*core.App) error {
	p.snapshot.drop()
	p.reportVRAM(nil)
	for _, i := range p.impostors {
		p.freeImpostor(i)
	}
	clear(p.impostors)
	for _, e := range p.screenPictures {
		p.freeScreen(e)
	}
	clear(p.screenPictures)
	for id := range p.films {
		p.closeFilm(id)
	}
	for _, e := range p.clips {
		p.dropFrames(e)
	}
	clear(p.clips)
	_ = p.cloths.free()
	for _, e := range p.materials {
		p.freeMaterial(e)
	}
	for _, e := range p.meshes {
		p.freeMesh(e)
	}
	for _, e := range p.textures {
		if e.id != 0 {
			_ = p.r.DestroyTexture(e.id)
		}
	}
	for _, id := range p.retired {
		_ = p.r.DestroyTexture(id)
	}
	p.retired = nil
	clear(p.materials)
	clear(p.meshes)
	clear(p.textures)
	p.shaders, p.skies = nil, skies{}
	if p.reg != nil {
		return p.reg.ReleaseScope(p.scope)
	}
	return nil
}

func (p *Plugin) publishViewport(ctx *core.SystemCtx, r gfx.Renderer, s world.Store, pk *gfx.Packets, w *core.World, changes uint64) {
	if p.cfg.OverrideViewport != nil && p.cfg.OverrideViewport(r, pk.Back(), p.viewRect) {
		// The override owns its own resources. Its edits are unknown to the
		// world journal, so let the renderer reconcile this complete packet.
		p.snapshot.drop()
		p.changes.packets = nil
		p.pending, p.streaming, p.moving = 0, false, false
	} else {
		tracker := p.beginTracking(pk, r)
		before, first := p.snapshot.reused, len(pk.Back().Instances)
		rebased := p.snapshot.morphBase != uint32(len(pk.Back().Morphs))
		p.viewport(ctx, r, s, pk.Back(), w, changes)
		p.drawSkies(ctx, s, pk.Back())
		if apply := p.cfg.ViewportLighting; apply != nil {
			dst := pk.Back()
			apply(&dst.Sun, &dst.Environment)
		}
		p.finishTracking(pk, tracker, first, p.snapshot.reused != before, rebased)
	}
}

// extract is the per-world system: it draws the configured world, or the
// first world it sees in a frame.
func (p *Plugin) extract(ctx *core.SystemCtx, w *core.World, s world.Store) {
	frame := ctx.Time().Frame
	if p.vramFrame != frame {
		p.vramFrame = frame
		r, _ := ctx.Resource[gfx.Renderer]()
		p.reportVRAM(r)
	}
	pk := ctx.MustResource[*gfx.Packets]()
	if !pk.Extract(ctx.Time()) {
		return
	}
	if p.cfg.World != "" && w.Name() != p.cfg.World {
		return
	}
	if p.cfg.World == "" && p.frame == frame {
		return // an earlier world was drawn this frame
	}
	r, ok := ctx.Resource[gfx.Renderer]()
	if !ok || r == nil {
		return // a renderer being rebuilt after a lost device
	}
	p.frame = frame
	p.alpha, p.play = 1, w.Mode() == core.WorldPlay
	if p.play {
		p.alpha = ctx.Time().Alpha
		// Between the last two ticks, as the entities are.
		p.skies.seconds = max(ctx.Time().Seconds()+(float64(p.alpha)-1)*ctx.Time().TickSeconds(), 0)
	}
	p.viewRect = p.bounds(ctx.Resource[platform.Window]())
	p.publishing = pk.Published() + 1
	changes := s.Changes()
	p.publishViewport(ctx, r, s, pk, w, changes)
	pk.Back().Elapsed = float32(ctx.Time().Delta.Seconds())
	p.extracted++
	if (p.pending != p.last.pending || p.streaming) && p.cfg.OnPendingChanged != nil {
		p.cfg.OnPendingChanged()
	}
	p.last = lastFrame{w: w, epoch: w.Epoch(), changes: changes, pending: p.pending,
		viewRect: p.viewRect, play: p.play, moving: p.moving, alpha: p.alpha, skies: p.skies.moving}
}

// ExtractWorld implements [gfx.SceneExtractor]. The returned packet borrows
// uploads until the next capture of this world, world restart or destruction,
// renderer rebuild or asset reload. Re-extract after any of these changes.
func (p *Plugin) ExtractWorld(w *core.World, dst *gfx.FramePacket) (int, error) {
	if p.app == nil {
		return 0, core.Codef(core.CodeInternal, "scenerender: not started")
	}
	s, ok := world.StoreOf(w)
	if !ok {
		return 0, core.Codef(core.CodeNotFound, "scenerender: world %q has no store", w.Name())
	}
	r, ok := p.app.Resource[gfx.Renderer]()
	if !ok || r == nil {
		return 0, core.Codef(core.CodeInternal, "scenerender: no renderer")
	}
	p.viewRect = image.Rectangle{} // the caller adds its own view
	p.alpha, p.play = 1, w.Mode() == core.WorldPlay
	for _, e := range p.meshes {
		delete(e.use.captures, w)
	}
	for _, e := range p.materials {
		delete(e.use.captures, w)
	}
	p.capture = w
	p.draw(nil, r, s, dst)
	p.drawSkies(nil, s, dst)
	p.capture = nil
	return p.pending, nil
}

// draw brings the uploads up to date and fills dst from s. ctx is nil
// outside the frame's system.
func (p *Plugin) draw(ctx *core.SystemCtx, r gfx.Renderer, s world.Store, dst *gfx.FramePacket) {
	p.snapshot.valid = false
	p.prepare(r)
	p.emit(ctx, s, dst, true)
}

func (p *Plugin) prepare(r gfx.Renderer) {
	if r != p.r {
		p.snapshot.valid = false
		p.renderer(r)
	}
	if !p.refresh() {
		return
	}
	p.snapshot.valid = false
	if p.capture != nil && !p.cfg.OnDemand {
		// A capture may have refreshed a mesh or material in the front
		// packet. Even a zero-tick viewport frame must now re-extract.
		p.app.MustResource[*gfx.Packets]().Invalidate()
	}
}

func (p *Plugin) emit(ctx *core.SystemCtx, s world.Store, dst *gfx.FramePacket, meshes bool) {
	p.snapshot.moon = false
	p.snapshot.sun, p.snapshot.fog, p.snapshot.volume, p.snapshot.transient = false, false, false, false
	p.packet, p.store, p.pending, p.moving = dst, s, 0, false
	p.streaming = false
	p.partition.active = false
	p.hasEye = false
	if meshes {
		p.snapshot.impostors = false
	}
	p.inst = world.Read[gfx.MeshInstance](ctx, s)
	p.morphs = world.Read[gfx.MorphWeights](ctx, s)
	p.lights = world.Read[gfx.SceneLight](ctx, s)
	p.cameras = world.Read[gfx.Camera](ctx, s)
	p.suns = world.Read[gfx.Sun](ctx, s)
	p.fogs = world.Read[gfx.SceneFog](ctx, s)
	p.decals = world.Read[gfx.SceneDecal](ctx, s)
	p.lenses = world.Read[gfx.SceneLens](ctx, s)
	p.pictures = world.Read[gfx.SceneImpostor](ctx, s)
	p.capsules = world.Read[gfx.CapsuleShadow](ctx, s)
	p.plays = world.Read[gfx.SceneClipPlay](ctx, s)
	p.clothes = world.Read[gfx.SceneCloth](ctx, s)
	p.trackFields, p.trackSources = world.Read[gfx.SceneTracks](ctx, s), world.Read[gfx.SceneTrackSource](ctx, s)
	p.grassFields, p.grassPushers = world.Read[gfx.SceneGrass](ctx, s), world.Read[gfx.SceneGrassPusher](ctx, s)
	p.hairVolumes = world.Read[gfx.SceneHairVolume](ctx, s)
	p.clothBodies = world.Read[gfx.SceneClothCollider](ctx, s)
	p.portals = world.Read[gfx.ScenePortal](ctx, s)
	p.screens = world.Read[gfx.SceneScreen](ctx, s)
	p.videos = world.Read[gfx.SceneVideo](ctx, s)
	p.volumes = world.Read[gfx.SceneVolume](ctx, s)
	p.global = world.Read[world.GlobalTransform](ctx, s)
	if !p.viewRect.Empty() {
		if p.cfg.Camera == (uuid.UUID{}) {
			s.Each(p.withCamera, p.visitCamera)
		} else if e, ok := s.Lookup(p.cfg.Camera); ok && p.cameras.Get(e) != nil {
			p.drawCamera(e)
		}
	}
	s.Each(p.withSun, p.visitSun)
	s.Each(p.withFog, p.visitFog)
	if meshes {
		p.filmStep = 0
		if ctx != nil && p.play {
			p.filmStep = ctx.Time().Delta
		}
		s.Each(p.withVideo, p.visitVideo)
		p.cloths.begin()
		s.Each(p.withClothBody, p.visitClothBody)
		s.Each(p.withMesh, p.visitMesh)
		if p.partition.active {
			p.drawPartition()
		}
		p.flushMeshes()
		p.sweepCloths()
	}
	s.Each(p.withLight, p.visitLight)
	s.Each(p.withDecal, p.visitDecal)
	s.Each(p.withPortal, p.visitPortal)
	s.Each(p.withVolume, p.visitVolume)
	p.emitTracks(s)
	p.emitGrass(s)
	s.Each(p.withHairVolume, p.visitHairVolume)
	p.flushColors()
	p.packet, p.store = nil, nil
	p.pictures = world.View[gfx.SceneImpostor, *gfx.SceneImpostor]{}
	p.capsules = world.View[gfx.CapsuleShadow, *gfx.CapsuleShadow]{}
	p.plays = world.View[gfx.SceneClipPlay, *gfx.SceneClipPlay]{}
	p.clothes, p.clothBodies = world.View[gfx.SceneCloth, *gfx.SceneCloth]{}, world.View[gfx.SceneClothCollider, *gfx.SceneClothCollider]{}
	p.trackFields, p.trackSources = world.View[gfx.SceneTracks, *gfx.SceneTracks]{}, world.View[gfx.SceneTrackSource, *gfx.SceneTrackSource]{}
	p.grassFields, p.grassPushers = world.View[gfx.SceneGrass, *gfx.SceneGrass]{}, world.View[gfx.SceneGrassPusher, *gfx.SceneGrassPusher]{}
	p.hairVolumes = world.View[gfx.SceneHairVolume, *gfx.SceneHairVolume]{}
	p.portals = world.View[gfx.ScenePortal, *gfx.ScenePortal]{}
	p.screens = world.View[gfx.SceneScreen, *gfx.SceneScreen]{}
	p.videos = world.View[gfx.SceneVideo, *gfx.SceneVideo]{}
	p.volumes = world.View[gfx.SceneVolume, *gfx.SceneVolume]{}
	p.morphs = world.View[gfx.MorphWeights, *gfx.MorphWeights]{}
	p.inst, p.lights, p.cameras = world.View[gfx.MeshInstance, *gfx.MeshInstance]{}, world.View[gfx.SceneLight, *gfx.SceneLight]{}, world.View[gfx.Camera, *gfx.Camera]{}
	p.suns, p.global = world.View[gfx.Sun, *gfx.Sun]{}, world.View[world.GlobalTransform, *world.GlobalTransform]{}
	p.fogs, p.decals, p.lenses = world.View[gfx.SceneFog, *gfx.SceneFog]{}, world.View[gfx.SceneDecal, *gfx.SceneDecal]{}, world.View[gfx.SceneLens, *gfx.SceneLens]{}
}

// drawCamera adds the view of a camera and stops.
func (p *Plugin) drawCamera(e world.Entity) bool {
	c := p.cameras.Get(e)
	g := p.pose(e)
	if g == nil || !finite3(g.Position) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) || g.Rotation.Len() == 0 {
		return true // try the next camera
	}
	if p.cfg.Partition.Size > 0 && p.capture == nil {
		p.partition.begin(g.Position, p.cfg.Partition.Size)
		// Camera or mesh edits may cross a cell boundary. A transform-only
		// patch would leave stale assets in the cached draw list.
		p.snapshot.transient = true
	}
	p.eye, p.hasEye = g.Position, true
	target := gfx.TargetOffscreen
	if p.cfg.Surface {
		target = gfx.TargetSurface
		if p.cfg.Panel != nil {
			target = gfx.TargetPanel
		}
	}
	var lens gfx.Lens
	if l := p.lenses.Get(e); l != nil {
		lens = l.Lens()
	}
	rect := p.viewRect
	p.packet.Views = append(p.packet.Views, gfx.View{
		Width: uint32(rect.Dx()), Height: uint32(rect.Dy()), Target: target,
		X: uint32(rect.Min.X), Y: uint32(rect.Min.Y),
		View:  viewMatrix(g),
		Proj:  gfx.PerspectiveReverseZ(c.FovY, float32(rect.Dx())/float32(rect.Dy()), c.Near),
		Clear: gfx.Color{R: float64(c.Clear[0]), G: float64(c.Clear[1]), B: float64(c.Clear[2]), A: float64(c.Clear[3])},
		Lens:  lens,
	})
	return false
}

// drawSun sets the packet's sun from the first gfx.sun, and its moon from
// the first with Moon set, and stops at both.
func (p *Plugin) drawSun(e world.Entity) bool {
	sun := p.suns.Get(e)
	g := p.pose(e)
	if g == nil || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) || g.Rotation.Len() == 0 {
		return true
	}
	to, seen := &p.packet.Sun, &p.snapshot.sun
	if sun.Moon {
		to, seen = &p.packet.Moon, &p.snapshot.moon
	}
	if *seen {
		return true
	}
	*seen = true
	*to = gfx.DirectionalLight{
		Direction:      g.Rotation.Normalize().Rotate(mgl32.Vec3{0, 0, -1}),
		Color:          tinted(sun.Color, sun.Temperature),
		Ambient:        sun.Ambient,
		Shadows:        sun.Shadows,
		ShadowDistance: sun.ShadowDistance,
		Channels:       sun.Channels,
	}
	return !p.snapshot.sun || !p.snapshot.moon
}

// pose returns where to draw e this frame: its world.global_transform, or
// on a play world the blend from its previous pose to that by the frame's
// alpha, and nil for an entity on a play world that no tick has placed
// yet. The result is valid until the next call.
func (p *Plugin) pose(e world.Entity) *world.GlobalTransform {
	return p.interpolate(p.store, e, p.global.Get(e))
}

func (p *Plugin) interpolate(s world.Store, e world.Entity, g *world.GlobalTransform) *world.GlobalTransform {
	if !p.play {
		return g
	}
	prev, ok := s.Previous(e)
	if !ok {
		p.snapshot.transient = true // the first tick may place this entity
		return nil
	}
	if prev != *g {
		p.moving = true
		if c := &p.snapshot; c.follow {
			c.moving = append(c.moving, s.ID(e))
		}
	}
	if p.alpha >= 1 {
		return g
	}
	p.blended = blend(&prev, g, max(p.alpha, 0))
	return &p.blended
}

// blend returns a blended to b by t in [0, 1]: position and scale
// linearly, rotation along the shorter arc (normalized lerp, close to
// slerp for one tick's turn). It is the per-axis-scale form of
// gfx.LerpPose.
func blend(a, b *world.GlobalTransform, t float32) world.GlobalTransform {
	qb := b.Rotation
	if a.Rotation.Dot(qb) < 0 {
		qb = qb.Scale(-1)
	}
	q := mgl32.Quat{
		W: a.Rotation.W + (qb.W-a.Rotation.W)*t,
		V: a.Rotation.V.Add(qb.V.Sub(a.Rotation.V).Mul(t)),
	}
	if l := q.Len(); l > 0 {
		q = q.Scale(1 / l)
	}
	return world.GlobalTransform{
		Position: a.Position.Add(b.Position.Sub(a.Position).Mul(t)),
		Rotation: q,
		Scale:    a.Scale.Add(b.Scale.Sub(a.Scale).Mul(t)),
	}
}

// viewMatrix is the world-to-view matrix of a camera at g: the inverse of
// its rotation and translation (scale is ignored).
func viewMatrix(g *world.GlobalTransform) mgl32.Mat4 {
	inv := g.Rotation.Normalize().Inverse()
	t := inv.Rotate(g.Position.Mul(-1))
	m := inv.Mat4()
	m[12], m[13], m[14] = t[0], t[1], t[2]
	return m
}

// drawFog sets the packet's fog from the first gfx.fog and stops.
func (p *Plugin) drawFog(e world.Entity) bool {
	g := p.pose(e)
	if g == nil || !finite3(g.Position) {
		return true
	}
	f := p.fogs.Get(e)
	p.snapshot.fog = true
	if f.Volumetric {
		p.snapshot.volume = true
		p.packet.Fog = gfx.Fog{}
		p.packet.Environment.Fog = gfx.VolumetricFog{
			Color: f.Color, Density: f.Density, Falloff: f.Falloff, BaseHeight: g.Position[1],
			Start: f.Start, Distance: f.Distance, Sun: f.Sun, Anisotropy: f.Anisotropy, Steps: int(f.Steps),
			SunShafts: f.SunShafts, SunShaftDistance: f.SunShaftDistance,
		}
		return false
	}
	p.packet.Fog = gfx.Fog{Color: f.Color, Density: f.Density, Falloff: f.Falloff, Height: g.Position[1],
		Start: f.Start, MaxOpacity: f.MaxOpacity, Sun: f.Sun}
	return false
}

func (p *Plugin) drawDecal(e world.Entity) bool {
	d := p.decals.Get(e)
	g := p.pose(e)
	if g == nil {
		return true
	}
	mat := p.materialFor(d.Material)
	if mat == 0 && d.Material != (uuid.UUID{}) {
		// Unlike a mesh, a decal without its picture is better not drawn.
		if p.loadingMaterial(d.Material) {
			p.pending++
		}
		return true
	}
	box := *g
	for i := range 3 {
		box.Scale[i] *= d.Size[i]
	}
	m, ok := modelMatrix(&box)
	if !ok {
		return true
	}
	p.packet.Decals = append(p.packet.Decals, gfx.Decal{Transform: m, Material: mat, Color: d.Color, MaxAngle: d.MaxAngle, Order: d.Order})
	return true
}

func (p *Plugin) drawMesh(e world.Entity) bool {
	if p.partition.active {
		return p.queuePartition(e)
	}
	return p.drawPlaced(e, nil)
}

func (p *Plugin) drawPlaced(e world.Entity, g *world.GlobalTransform) bool {
	mi := p.inst.Get(e)
	me := p.meshFor(mi.Mesh)
	if me == nil || me.id == 0 && me.stream == nil {
		if p.loadingMesh(mi.Mesh) {
			p.pending++
		}
		return true
	}
	if g == nil {
		g = p.pose(e)
	}
	if g == nil {
		return true // not placed yet
	}
	m, ok := modelMatrix(g)
	if !ok {
		return true // a non-finite transform is not drawn (§15)
	}
	picture, fade := p.impostorFor(e, mi, me, g.Position)
	if fade > 0 {
		in := gfx.Instance{Entity: p.store.ID(e), Mesh: picture.image.Mesh, Material: picture.image.Material, Transform: m, Color: mi.Color, Channels: mi.Channels}
		if fade < 1 {
			in.Fade = -fade
		}
		p.appendInstance(in)
		if fade == 1 {
			return true
		}
	}
	// Every submesh, with the instance's material or else the mesh's own.
	waiting := false
	morphs, clip := p.weights(e, &me.morphs), p.playFor(e, &me.clips)
	entity := p.store.ID(e)
	var palette uint32
	if me.skinned {
		p.snapshot.transient = true
		pose := p.cfg.Pose(entity)
		if len(pose) < me.joints {
			p.pending++
			return true
		}
		var dst []mgl32.Mat4
		palette, dst = p.packet.AddPalette(len(pose))
		copy(dst, pose)
	}
	p.drawCapsules(e, mi.Mesh, me, palette, m)
	mesh, still := me.id, true
	stream := me.stream
	if c := p.clothFor(e, mi, me, g, m); c != nil {
		mesh, m, stream, still = c.cloth.Mesh(), c.place(), nil, false
	}
	var motion displacement
	if stream != nil || p.virtual {
		motion = p.motionFor(&me.motion, palette, morphs)
		motion.unknown = motion.unknown || clip != 0
	}
	shown := cmp.Or(p.filmFor(e), p.screenFor(e))
	for i, own := range me.mats {
		g := cmp.Or(mi.Material, own)
		mat := p.materialFor(g)
		if shown != 0 {
			mat = shown
		}
		waiting = waiting || (mat == 0 && p.loadingMaterial(g))
		in := gfx.Instance{
			Entity:    entity,
			Mesh:      mesh,
			Material:  mat,
			Submesh:   uint32(i),
			Transform: m,
			Color:     mi.Color,
			Morphs:    morphs,
			Play:      clip,
			Palette:   palette,
			Fade:      fade,
			Channels:  mi.Channels,
		}
		// A rest frame still supplies the previous pose for the next blend.
		if !still || me.skinned || len(me.morphs.defaults) != 0 || me.clips.count != 0 {
			in.TrackEntityMotion()
		}
		if entry := p.materials[g]; entry != nil {
			if entry.pages != nil {
				p.snapshot.transient = true
				p.queueColor(me, in, entry.pages, motion)
			}
			if p.virtual {
				for _, guid := range entry.wanted {
					if tex := p.textures[guid]; tex != nil && p.loading(tex.h) {
						waiting = true
						break
					}
				}
			}
		}
		if stream != nil {
			p.snapshot.transient = true
			p.queueMesh(me, in, motion)
		} else {
			p.appendInstance(in)
		}
	}
	if waiting {
		p.pending++
	}
	return true
}

func (p *Plugin) drawLight(e world.Entity) bool {
	l := p.lights.Get(e)
	g := p.pose(e)
	if g == nil || !finite3(g.Position) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) {
		return true
	}
	t := gfx.LightPoint
	switch l.Type {
	case 1:
		t = gfx.LightSpot
	case 2:
		t = gfx.LightRect
	case 3:
		t = gfx.LightDisc
	case 4:
		t = gfx.LightTube
	}
	// An area light faces the entity's -Z, its height along its +Y; its
	// size is the component's, not scaled by the transform, like Range.
	p.packet.Lights = append(p.packet.Lights, gfx.Light{
		Type:      t,
		Position:  g.Position,
		Direction: g.Rotation.Rotate(mgl32.Vec3{0, 0, -1}),
		Up:        g.Rotation.Rotate(mgl32.Vec3{0, 1, 0}),
		Color:     tinted(l.Color, l.Temperature),
		Intensity: l.Intensity,
		Range:     l.Range,
		Inner:     l.Inner,
		Outer:     l.Outer,
		Shadows:   l.Shadows,
		Width:     l.Width,
		Height:    l.Height,
		TwoSided:  l.TwoSided, Profile: l.Profile, Pattern: l.Pattern, Volumetric: l.Volumetric,
		Channels: l.Channels, Image: l.Image, Projector: l.Projector,
	})
	return true
}

// tinted is a light's colour at a colour temperature, 0 for none.
func tinted(color mgl32.Vec3, kelvin float32) mgl32.Vec3 {
	k := gfx.KelvinRGB(kelvin)
	return mgl32.Vec3{color[0] * k[0], color[1] * k[1], color[2] * k[2]}
}

// modelMatrix returns the model-to-world matrix of a global transform:
// scale, then rotate, then translate. It reports false for a non-finite
// one.
func modelMatrix(g *world.GlobalTransform) (mgl32.Mat4, bool) {
	if !finite3(g.Position) || !finite3(g.Scale) || !finite4(g.Rotation.V.Vec4(g.Rotation.W)) {
		return mgl32.Mat4{}, false
	}
	m := g.Rotation.Normalize().Mat4()
	for c := range 3 {
		for r := range 3 {
			m[c*4+r] *= g.Scale[c]
		}
	}
	m[12], m[13], m[14] = g.Position[0], g.Position[1], g.Position[2]
	return m, true
}

func finite(x float32) bool { return !math.IsNaN(float64(x)) && !math.IsInf(float64(x), 0) }

func finite3(v mgl32.Vec3) bool { return finite(v[0]) && finite(v[1]) && finite(v[2]) }

func finite4(v mgl32.Vec4) bool { return finite3(v.Vec3()) && finite(v[3]) }
