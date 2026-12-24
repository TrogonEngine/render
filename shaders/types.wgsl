// GPU-facing structs shared by the renderer's shaders. tools/gpugen reads
// this file (and the binding files) and generates the matching Go structs
// in gpu_gen.go; edit here, then run go generate in plugins/render.

// A point or spot light. Its colour already includes the intensity.
struct Light {
    position_range: vec4<f32>, // xyz position (an area light's centre), w range in metres
    // xyz spot direction or an area light's front, w the type: 0 point,
    // 1 spot, 2 rectangle, 4 disc, plus 1 for a two-sided area light, 3.25
    // a tube, plus in 1/1024ths the light channels it is not in
    direction_type: vec4<f32>,
    color_shadow: vec4<f32>,   // rgb colour (an area light's radiance), w shadow slot (-1: none), plus its picture in 1/128ths
    // spot: x cos(outer), y 1/(cos(inner)-cos(outer)); area: xyz the right
    // half side (the disc's radius along it), w the up half side's length;
    // tube: xyz from its centre to its tip, w its radius
    cone: vec4<f32>,
};

// A room probe placed for this frame. Layer is its cube in the
// environment arrays (0 is the sky).
struct Probe {
    center_intensity: vec4<f32>, // xyz capture point, w intensity
    box_min_layer: vec4<f32>,    // xyz box minimum, w cube layer
    box_max: vec4<f32>,
};

// Per-camera data: bind group 0 of every pass.
struct Frame {
    view_proj: mat4x4<f32>,
    view: mat4x4<f32>,
    proj: mat4x4<f32>,
    inv_proj: mat4x4<f32>,
    inv_view_proj: mat4x4<f32>,
    camera_pos: vec4<f32>,      // xyz position, w 1 for a probe capture face
    sun_dir: vec4<f32>,         // xyz direction light travels, w 1 if shadowed
    sun_color: vec4<f32>,       // rgb colour
    cascade_splits: vec4<f32>,  // view distance where each cascade ends
    cascade_texel: vec4<f32>,   // world size of one shadow texel, per cascade
    counts: vec4<u32>,          // lights, cascades, probes, first light-shadow layer
    cluster: vec4<f32>,         // light cluster grid: tiles x, tiles y, depth slices, local shadow page side (0 for fixed)
    cluster_z: vec4<f32>,       // a view distance d is in slice log(d) * x + y, z enables game lighting filters, w cascade overlap fraction
    env: vec4<f32>,             // intensity, exposure, specular mip count - 1, AO map drawn
    viewport: vec4<f32>,        // width, height, 1/width, 1/height
    target_size: vec4<f32>,     // the view's render targets (size buckets, at least the viewport): width, height, 1/width, 1/height
    shadow: vec4<f32>,          // 1/shadow size, depth bias, normal bias, spot bias
    post: vec4<f32>,            // x bloom strength (0: off), y 1/bloom levels, zw the drawn size of the first bloom level
    output_size: vec4<f32>,     // native width, height and reciprocals
    hud: vec4<f32>,             // origin in pixels, inverse size (zero when hidden)
    hud_opacity: f32,           // scales both colour and coverage after tone mapping
    fog: vec4<f32>,             // density at the camera (0: no fog), falloff per metre, clear distance, sun glow
    fog_color: vec4<f32>,       // rgb, w most opacity
    lens: vec4<f32>,            // vignette, grain, grain seed, auto exposure on
    exposure: vec4<f32>,        // least and most EV, this frame's share of the way to a brighter and to a darker scene
    focus: vec4<f32>,           // x focus distance, y blur radius at infinity and z the most, in pixels
    soft: vec4<f32>,            // x sun penumbra per metre (0: hard), y contact shadow length (0: off), z AO on, w ray tracing on (2: with per-pixel indirect light)
    cascade_depth: vec4<f32>,   // metres per shadow-depth unit, per cascade
    gi_min: vec4<f32>,          // irradiance volume: xyz box min, w 1 when there is one
    gi_max: vec4<f32>,          // xyz box max
    gi_res: vec4<u32>,          // probes along x, y, z
    cascades: array<mat4x4<f32>, 4>,
    // Spots use one slot or five local faces (+X, -X, +Y, -Y, +Z)
    // for wide cones. Point lights use six world faces, ending with -Z.
    slots: array<mat4x4<f32>, 12>,
    slot_params: array<vec4<f32>, 12>, // x a, y b (distance = b / (depth + a)), z uv per unit of x/d, w light radius
    probes: array<Probe, 8>,
    balance: vec4<f32>,         // RGB balance (zero when off), fringe radius in output pixels
    dark_grade: vec4<f32>,      // shadow gain offsets, contrast
    mid_grade: vec4<f32>,       // midtone gain offsets, saturation
    bright_grade: vec4<f32>,    // highlight gain offsets, sharpening
    ao_settings: vec4<f32>, // world radius, strength, depth bias
    air_color: vec4<f32>, // ambient colour and density
    fog_layer: vec4<f32>, // base height, falloff, start and end distance
    fog_light: vec4<f32>, // sunlight strength, anisotropy, variation, steps
    wind: vec4<f32>, // XZ velocity, gust, active corridor count
    wind_phase: vec4<f32>, // XZ origin, seconds, active
    wind_paths: array<vec4<f32>, 4>, // segment endpoints
    wind_flows: array<vec4<f32>, 4>, // velocity, inverse length squared, inverse radius squared
    cloud_layer: vec4<f32>, // base, thickness, extinction, coverage
    cloud_flow: vec4<f32>, // XZ offset, inverse scale, maximum distance
    cloud_steps: vec4<f32>, // x cloud steps, yz reduced atmosphere size (0 for inline), w shadow strength
    sun_shafts: vec4<f32>, // RGB additional scattering and shadow range
    fog_bounce: vec4<f32>, // RGB ground reflectance
    fog_noise: vec4<f32>, // world offset and frequency
    daylight: vec4<f32>, // haze density, clear start, fade distance, sun radius
    horizon: vec4<f32>, // linear horizon colour
    zenith: vec4<f32>, // linear zenith colour
    previous_clip: mat4x4<f32>, // current clip to previous clip, including world origin changes
    shutter: vec4<f32>, // open fraction, max streak pixels, protected depth, sample pairs
    defocus: vec4<f32>, // focal depth, radius at infinity in output pixels
    grade: vec4<f32>, // tone curve (0 ACES, 1 AgX), contrast, vibrance, skin diffusion
    air_filter: vec4<f32>,
    temporal_clip: mat4x4<f32>, // current stable clip space to prior stable clip space
    temporal_jitter: vec4<f32>, // XY current, ZW previous raster shift in NDC
    motion_previous: mat4x4<f32>, // prior stable view-projection in the prior local origin
    prior_view: mat4x4<f32>, // previous billboard orientation
    prior_wind: vec4<f32>,
    prior_wind_phase: vec4<f32>,
    prior_wind_paths: array<vec4<f32>, 4>,
    prior_wind_flows: array<vec4<f32>, 4>,
    temporal_upscale: u32, // reconstruct internal samples at the output grid
    motion_active: u32,
    temporal_weight: f32, // zero for a new sequence or camera cut
    ray_history: u32, // one when the previous ray targets match this viewport
    pixel_lights: u32,
    optical_blend: u32,
    fog_lamp_count: u32,
    fog_lamps: array<Light,16>,
    ray_light_count: u32, // includes the off-camera tail of the light buffer
    reservoir_bank: u32, // 0 disabled, 1 or 2 current write bank
    reservoir_seed: u32,
    climate: vec4<f32>, // wetness, snow, puddles, seconds
    immersion: vec4<f32>, // extinction and submerged fraction
    water_tint: vec4<f32>, // inscatter and water level
    display: vec4<f32>, // white / peak, peak / 80, UI / 80
    optics: vec4<f32>, // distortion, glare, metering, curves enabled
    tone_curve: array<vec4<f32>,17>,
    fog_slots: array<vec4<u32>,4>, // four one-based shadow addresses per uniform row
    iris: vec4<f32>, // blade count, rotation, roundness, horizontal squeeze
    smoke_box: vec4<f32>,
    smoke_side: u32,
    ground_offset: u32, // end of the projector table in vec4s
    ground_patch: vec4<f32>,
    storms: array<vec4<f32>,4>,
    precipitation: array<vec4<f32>,4>,
    water_light: vec4<f32>, // caustic gain, rain intensity, puddle reflection gain
    light_extra: vec4<u32>, // x: the table of light pictures in ltc_table, y: the light channels the sun is not in (light_extras.wgsl), z: those the moon is not in, w: the shadow layer of the moon's first cascade
    moon_dir: vec4<f32>, // the second directional light: where it shines, and its shadow cascades
    moon_color: vec4<f32>, // w: twice the tangent of its angular radius
    moon_cascades: array<mat4x4<f32>,4>, // by the sun's slices
    air_veil: vec4<f32>, // what the physical sky's air at the camera takes from light a metre, w its falloff with height (air_media.wgsl)
    fog_grid: vec4<f32>, // fog volumes: far edge of the first slice, slices per e-fold of distance, 1 when there are any, weight of the last frame's grid
    fog_ambient: vec4<f32>, // the sky's light on them, w asymmetry
    fog_shift: vec4<f32>, // where in its cell the grid is sampled, 0 to 1 per axis
    fog_prior: mat4x4<f32>, // world to the clip space of the grid of the last frame
    fog_prior_eye: vec4<f32>, // its camera
    cloud_shade: vec4<f32>, // painted clouds' shadow: x and z of its middle, height of its plane, 1 over how high the clouds reach above it
    cloud_shade_look: vec4<f32>, // half the width that has the finest detail, strength for the sun and the moon, 1 when there are any
    flash_info: vec4<f32>, // x how many strikes light the clouds
    flashes: array<vec4<f32>, 8>, // two a strike: where it is, and its colour
    sky_ground: vec4<f32>, // linear colour of the sky below the horizon
    trail_area: vec4<f32>, // ground tracks (trails.wgsl): XZ of the first cell's corner, cells per metre
    trail_info: vec4<u32>, // where they are in ltc_table, the first cell's place, cells a side (0: none)
    trail_look: vec4<f32>, // the height of the world's origin
    grass_area: vec4<f32>, // trodden plants (grass.wgsl): XZ of the first cell's middle, cells per metre
    grass_info: vec4<u32>, // the first cell's place in bend_field, cells a side (0: none)
    grass_prior: vec4<f32>, // XZ of the same cell in the coordinates of the last frame
    hair_info: vec4<u32>, // hair volumes (hair_volume.wgsl): where in ltc_table, how many, cells a side
};

// A material's parameters: bind group 2.
struct Material {
    wind_bend: vec4<f32>, // constant sway, height bend, UV flutter, maximum displacement
    base_color: vec4<f32>,
    emissive: vec4<f32>,       // rgb, w clearcoat
    params: vec4<f32>,         // metallic, roughness, normal scale, occlusion strength
    alpha: vec4<f32>,          // x alpha cutoff, y XY normal (1 in game presets, 2 in all views), z mask 1 / blend -1, w glass IOR
    scatter: vec4<f32>,        // wrapped diffuse strengths RGB, w maximum
    transmission: vec4<f32>, // RGB absorption per metre, w slab thickness
    surface: vec4<f32>,      // wetness, anisotropy, sheen, coating
    subsurface: vec4<f32>,   // RGB diffusion distances, w maximum
    uv_sets: vec4<u32>,        // x: UV1, y: virtual root, z: two-sided, w: packed coat (1), glass (2), strand (4), R8 coverage (8), impostor (16), iris recess in upper 16 bits
    dielectric: vec4<f32>,     // RGB normal-incidence reflectance, transmission fraction
    fibre: vec4<f32>,          // normalized sheen tint and roughness
    coating: vec4<f32>,        // tangent rotation cos/sin, coat roughness, custom dielectric flag
    film: vec4<f32>,           // thin film strength, IOR and thickness in nanometres
    push: vec4<f32>,           // x: radians a metre of a plant leans when pressed flat
};

// A BVH node of the ray-traced scene: a box, and either two children
// (count 0: left_or_first and left_or_first + 1) or a leaf of count
// triangles (or instances) from left_or_first.
struct BvhNode {
    bmin: vec3<f32>,
    left_or_first: u32,
    bmax: vec3<f32>,
    count: u32,
};

// An instance of the ray-traced scene: world to object (rows of a 3x4
// matrix), where its mesh's BVH starts, and its colour for reflections.
struct RtInstance {
    inv0: vec4<f32>,
    inv1: vec4<f32>,
    inv2: vec4<f32>,
    offsets: vec4<u32>, // x first node, y first triangle
    albedo: vec4<f32>,   // rgb colour, w roughness plus twice the light channels it is not in
    emission: vec4<f32>, // rgb emitted radiance, w metallic
};

// A meshlet of the cluster-culling pass, in its mesh's object space.
struct CullMeshlet {
    sphere: vec4<f32>,      // centre, radius
    cone: vec4<f32>,        // axis, cutoff (1: never culled)
    apex: vec4<f32>,        // xyz apex
    range: vec4<u32>,       // x first index (in its level), y index count
};

// One instance's cluster culling: its transform, its level's meshlets and
// indices, and where its visible triangles go.
struct CullJob {
    transform: mat4x4<f32>,
    meshlets: vec4<u32>,    // x first meshlet, y count, z first output index, w the level's first index
    scale: vec4<f32>,       // x the transform's largest axis scale
    visible: vec4<u32>,     // x the job's first word of occ_visible
};

// A view's depth pyramid (HZB) for occlusion culling: level 0 is half the
// view's size, each next half the last (rounded up) down to 1x1; a texel
// holds the farthest depth (the least, reverse Z) of the pixels it covers.
struct HzbInfo {
    levels: array<vec4<u32>, 16>, // x first texel in occ_hzb, y width, z height
    params: vec4<u32>,            // x level count, y 1 when occ_visible holds last frame's, z 1 when occlusion culling is on
    size: vec4<f32>,              // xy the view's size in pixels
};

// One step of the depth pyramid build: bind group 1 of cs_hzb.
struct HzbStep {
    src: vec4<u32>,         // x first texel, y width, z height, w 1 when the source is the depth texture
    dst: vec4<u32>,         // x first texel, y width, z height
};

// One step of the bloom chain: bind group 1 of the bloom passes. A
// level's texture is allocated for the view's size bucket and drawn in
// its top-left part, so positions are in source texels, kept inside the
// part drawn.
struct BloomPass {
    texel: vec4<f32>,          // xy 1/source texture size, zw source texels per output pixel
    bounds: vec4<f32>,         // the drawn part of the source, inset half a texel: xy min, zw max
};

// One shadow-map layer: bind group 1 of the shadow pass.
struct CasterBlock {
    // First input, lane count, batch output base, indirect record number.
    span: vec4<u32>,
    // Index count and first index, followed by padding.
    draw: vec4<u32>,
};

struct ShadowPass {
    view_proj: mat4x4<f32>,
    reach: vec4<f32>,
    tile: vec4<f32>, // origin in pixels, page side (zero for a full map), atlas side
};

// Environment capture and filtering: bind group 0 of the env passes.
struct EnvPass {
    sky_zenith: vec4<f32>,
    sky_horizon: vec4<f32>,
    sky_ground: vec4<f32>,
    params: vec4<f32>,         // x source size, y samples, z first layer
    roughness: array<vec4<f32>, 16>, // x: roughness of each mip
};

// Position of the first pixel copied to the surface.
struct BlitPass {
    origin: vec4<f32>,
};

#ifdef SURFACE_DECALS
// World-to-box rows, linear tint, angle ramp, receiver flag and channel bits.
struct SurfaceBox {
    region: vec4<f32>,
    factors: vec4<f32>,
    glow: vec4<f32>,
    inv0: vec4<f32>,
    inv1: vec4<f32>,
    inv2: vec4<f32>,
    tint: vec4<f32>,
    params: vec4<f32>,
};

struct SurfaceDecals {
    boxes: array<SurfaceBox, 8>,
    count: u32,
};
#endif

// A point light owns six consecutive virtual faces. Nonresident quadrants
// have page zero. A repeated page number means a coarse full-face mapping.
struct ShadowFace {
    matrix: mat4x4<f32>,
    params: vec4<f32>,
    pages: vec4<u32>,
};
struct ShadowTable {
    faces: array<ShadowFace,96>,
};

// Painted clouds (cloud_cover.go).
struct CloudSky {
    place: vec4<f32>,     // x and z of the map's corner, 1 over its size
    layer: vec4<f32>,     // base, thickness, extinction per metre, 1 over the size of the noise
    drift: vec4<f32>,     // x and z of the noise, churn, 1 when the map repeats
    look: vec4<f32>,      // distance, 1 over twice the planet's radius, 1 with rain, 1 with cirrus
    sun_low: vec4<f32>,   // sunlight at the base, w weight of the last frame
    sun_high: vec4<f32>,  // and at the top, w most steps along a ray
    sun_dir: vec4<f32>,   // toward it, w 1 when the table of the air is there
    moon_light: vec4<f32>, // w scale of the air's light
    moon_dir: vec4<f32>,  // w noise of this frame
    sky: vec4<f32>,       // light from above, w half the width of the shadow's finest part
    ground: vec4<f32>,    // and from below, w the width of a pixel a metre away
    eye: vec4<f32>,       // w brightness of all of it
    shade: vec4<f32>,     // x and z of the middle of the shadow, how far the clouds moved since the last frame
    prior: mat4x4<f32>,   // world to clip space of the last frame
    flash_info: vec4<f32>, // as in Frame
    flashes: array<vec4<f32>, 8>,
};

// The curtains of an aurora (aurora.go), in kilometres.
struct AuroraSky {
    color: vec4<f32>,
    crown: vec4<f32>,
    fringe: vec4<f32>,
    pole: vec4<f32>,   // x and z toward it, brightness, seconds
    place: vec4<f32>,  // how far poleward each curtain hangs
    weight: vec4<f32>, // and how bright it is
};

// Rainbows and halos (optics.go).
struct OpticsSky {
    eye: vec4<f32>,        // w the base of the painted clouds, 0 without any
    sun_dir: vec4<f32>,    // toward it, w strength of its dogs
    sun_light: vec4<f32>,
    moon_dir: vec4<f32>,
    moon_light: vec4<f32>,
    look: vec4<f32>,       // strength of rainbow and halo, rain per metre and depth of ice everywhere
    place: vec4<f32>,      // as in CloudSky
    map: vec4<f32>,        // 1 when it repeats, has rain, has ice; the height of the ice
    shade: vec4<f32>,      // the middle of the clouds' shadow, half the width of its finest part
};

// A patch of fog (fog_volume.go).
struct FogVolume {
    inverse: mat4x4<f32>,  // world to the unit cube
    fog: vec4<f32>,        // scattering, w extinction per metre
    size: vec4<f32>,       // of the cube in metres, w its shape
    look: vec4<f32>,       // edge, falloff, noise and 1 over the size of its clouds
    offset: vec4<f32>,
};

// The hot air in a view. A volume is the same as one of fog, with its strength
// in fog.w.
struct HeatVolumes {
    count: vec4<u32>, // x
    volumes: array<FogVolume, 16>,
};

struct FogVolumes {
    volumes: array<FogVolume, 128>,
};

// Bind group 1 of the physically based sky (sky_air.wgsl). Lengths are in
// kilometres.
struct SkyAir {
    eye: vec4<f32>,       // which way is up at the camera, and its height
    shape: vec4<f32>,     // planet radius, thickness of the air, 1/height of the air and of the haze
    rayleigh: vec4<f32>,  // scattering at sea level, w asymmetry of the haze
    haze: vec4<f32>,      // scattering, w kilometres per unit of the packet
    haze_loss: vec4<f32>, // scattering and absorption, w reach of the aerial table
    ozone: vec4<f32>,     // absorption, w 1 when the tables of the view are drawn
    ground: vec4<f32>,    // what the planet reflects
    sun: vec4<f32>,       // toward the sun, w angular radius
    sun_light: vec4<f32>, // above the air, w radius of the disc that is drawn, 0 for none
    moon: vec4<f32>,      // the same of the second light
    moon_light: vec4<f32>,
    side: vec4<f32>,      // where the azimuth of the sky table starts
};

// What a view's camera look needs besides Frame: bind group 2 of the tone
// mapper and the passes before it (camera_look.go).
struct CameraLook {
    info: vec4<u32>,                    // x colour tables, y 1 with air of its own (look_light.wgsl), z 1 with a glow, w 1 with local exposure
    table_at: array<vec4<u32>, 4>,      // cube: first entry and side, curve: first entry and length
    table_min: array<vec4<f32>, 4>,     // domain of the cube, w share of the table
    table_scale: array<vec4<f32>, 4>,   // 1 over its extent
    curve_min: array<vec4<f32>, 4>,
    curve_scale: array<vec4<f32>, 4>,
    small_size: vec4<f32>,              // xy 1 over the drawn size of the quarter picture, zw 1 over its texture's
    glow_size: vec4<f32>,               // the same of the glow
    halation: vec4<f32>,                // rgb strength, w threshold
    halation_spread: vec4<f32>,         // rgb width in texels of the quarter picture, w taps to a side
    flare: vec4<f32>,                   // strength, threshold, gain of the ghosts and of the ring
    flare_look: vec4<f32>,              // gain of the burst, size in stops, rays, rotation
    flare_iris: vec4<f32>,              // blades, roundness, squeeze, cat eye
    flare_color: vec4<f32>,
    local_exposure: vec4<f32>,          // shadows, highlights, detail
    heat: vec4<f32>,                    // x 1 with hot air
    heat_size: vec4<f32>,               // as small_size, of its shifts
    flare_sun: vec4<f32>,               // the sun's disc: xy uv, z radius in heights of the picture, w its light over what is drawn
};

// The stylised looks of a view (camera_style.go). Lengths are in pixels of the
// picture that a pass draws.
struct CameraStyle {
    info: vec4<u32>,                    // x 1 if the picture is encoded for an upscaler, y 1 to smooth edges as it is shown
    size: vec4<f32>,                    // xy 1 over the drawn size of the picture, zw 1 over its texture's
    flow_size: vec4<f32>,               // the same of the structure tensor
    paint: vec4<f32>,                   // strength, radius, how much edges stretch a stroke
    ink: vec4<f32>,                     // strength of lines and hatching, width, angle of a crease
    ink_look: vec4<f32>,                // spacing of the hatching, paper, distance where lines end
    ink_color: vec4<f32>,
    pixel: vec4<f32>,                   // strength, size, levels, dither
    pixel_at: vec4<f32>,                // xy where the pattern starts
    dots: vec4<f32>,                    // strength, size, black dots alone
    screens: array<vec4<f32>, 4>,       // of cyan, magenta, yellow and black: cosine and sine of the angle, zw start in dots
};
