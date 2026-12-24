// The physically based sky: S. Hillaire, "A Scalable and Production Ready
// Sky and Atmosphere Rendering Technique", EGSR 2020. Package airlight makes
// the first two tables with the same functions and explains them. Lengths
// are in kilometres. Everything works on the height above the ground rather
// than the distance to the planet's centre, which 32 bits hold to half a
// metre only.
#include "sky_air_pass.wgsl"

const AIR_PI = 3.14159265;
const AIR_SLICES = 32.0;
const AIR_TILE = 32.0;

struct AirMedium {
    rayleigh: vec3<f32>,
    haze: vec3<f32>,
    loss: vec3<f32>,
};

struct AirLight {
    light: vec3<f32>,
    through: vec3<f32>,
};

fn air_medium(h: f32) -> AirMedium {
    var m: AirMedium;
    let haze = exp(-h * air.shape.w);
    m.rayleigh = air.rayleigh.rgb * exp(-h * air.shape.z);
    m.haze = air.haze.rgb * haze;
    m.loss = m.rayleigh + air.haze_loss.rgb * haze + air.ozone.rgb * max(0.0, 1.0 - abs(h - 25.0) / 15.0);
    return m;
}

// Distance to where a ray leaves the air, and 1 if it meets the ground first.
fn air_reach(h: f32, mu: f32) -> vec2<f32> {
    let r = air.shape.x + h;
    let b = r * mu;
    let low = h * (2.0 * air.shape.x + h);
    let ground = b * b - low;
    if (mu < 0.0 && ground >= 0.0) {
        return vec2<f32>(low / max(sqrt(ground) - b, 1e-9), 1.0);
    }
    let high = max(0.0, (air.shape.y - h) * (2.0 * air.shape.x + air.shape.y + h));
    let root = sqrt(b * b + high);
    if (b > 0.0) {
        return vec2<f32>(high / max(b + root, 1e-9), 0.0);
    }
    return vec2<f32>(root - b, 0.0);
}

// Height at a distance on a ray, and the distance to the planet's centre.
fn air_along(h: f32, mu: f32, d: f32) -> vec2<f32> {
    let r = air.shape.x + h;
    let more = d * (d + 2.0 * r * mu);
    let q = sqrt(max(0.0, r * r + more));
    return vec2<f32>((more + h * (2.0 * air.shape.x + h)) / (q + air.shape.x), q);
}

// The share of a light's rays that reach height h.
fn air_sunlight(height: f32, mus: f32, size: f32) -> vec3<f32> {
    let h = clamp(height, 0.0, air.shape.y);
    let r = air.shape.x + h;
    let low = sqrt(h * (2.0 * air.shape.x + h));
    let horizon = -low / r;
    let shown = smoothstep(0.0, 1.0, (mus - horizon) / max(2.0 * size, 1e-5) + 0.5);
    if (shown <= 0.0) { return vec3<f32>(0.0); }
    let whole = sqrt(air.shape.y * (2.0 * air.shape.x + air.shape.y));
    let least = air.shape.y - h;
    let d = air_reach_top(h, max(mus, horizon));
    let uv = vec2<f32>((d - least) / (low + whole - least), low / whole);
    return shown * textureSampleLevel(air_through, air_sampler, uv, 0.0).rgb;
}

fn air_reach_top(h: f32, mu: f32) -> f32 {
    let b = (air.shape.x + h) * mu;
    let high = max(0.0, (air.shape.y - h) * (2.0 * air.shape.x + air.shape.y + h));
    let root = sqrt(b * b + high);
    return select(root - b, high / max(b + root, 1e-9), b > 0.0);
}

fn air_many(h: f32, mus: f32) -> vec3<f32> {
    let uv = vec2<f32>(mus * 0.5 + 0.5, sqrt(clamp(h / air.shape.y, 0.0, 1.0))) * (31.0 / 32.0) + 0.5 / 32.0;
    return textureSampleLevel(air_spread, air_sampler, uv, 0.0).rgb;
}

fn air_haze_phase(nu: f32) -> f32 {
    let g = air.rayleigh.w;
    return 3.0 / (8.0 * AIR_PI) * (1.0 - g * g) * (1.0 + nu * nu)
        / ((2.0 + g * g) * pow(max(1e-4, 1.0 + g * g - 2.0 * g * nu), 1.5));
}

// Light scattered toward the camera at a point, per kilometre, from one of
// the two lights.
fn air_scatter(m: AirMedium, h: f32, mus: f32, nu: f32, toward: vec4<f32>, light: vec3<f32>) -> vec3<f32> {
    let direct = air_sunlight(h, mus, toward.w);
    let single = m.rayleigh * (3.0 / (16.0 * AIR_PI) * (1.0 + nu * nu)) + m.haze * air_haze_phase(nu);
    return light * (single * direct + (m.rayleigh + m.haze) * air_many(h, mus));
}

// Integrates the air from the camera along dir, up to limit.
fn air_march(dir: vec3<f32>, limit: f32, steps: u32, with_ground: bool) -> AirLight {
    var out: AirLight;
    out.light = vec3<f32>(0.0);
    out.through = vec3<f32>(1.0);
    var h = max(air.eye.w, 0.0);
    var mu = dot(dir, air.eye.xyz);
    var suns = vec2<f32>(dot(air.sun.xyz, air.eye.xyz), dot(air.moon.xyz, air.eye.xyz));
    let nu = vec2<f32>(dot(dir, air.sun.xyz), dot(dir, air.moon.xyz));
    var rest = limit;
    if (h > air.shape.y) {
        // From space the ray first has to meet the air.
        let r = air.shape.x + h;
        let b = r * mu;
        let disc = b * b - (h - air.shape.y) * (2.0 * air.shape.x + air.shape.y + h);
        if (mu >= 0.0 || disc < 0.0) { return out; }
        let skip = -b - sqrt(disc);
        rest -= skip;
        if (rest <= 0.0) { return out; }
        let r1 = air.shape.x + air.shape.y;
        h = air.shape.y;
        mu = (b + skip) / r1;
        suns = (r * suns + skip * nu) / r1;
    }
    let reach = air_reach(h, mu);
    let far = min(reach.x, rest);
    let r = air.shape.x + h;
    var last = 0.0;
    for (var i = 1u; i <= steps; i++) {
        // More steps near the camera, where the air is thickest.
        let f = f32(i) / f32(steps);
        let next = far * f * f;
        let dt = next - last;
        let t = last + 0.3 * dt;
        last = next;
        let at = air_along(h, mu, t);
        let there = (r * suns + t * nu) / at.y;
        let m = air_medium(at.x);
        var light = air_scatter(m, at.x, there.x, nu.x, air.sun, air.sun_light.rgb);
        if (air.moon_light.w >= 0.0) {
            light += air_scatter(m, at.x, there.y, nu.y, air.moon, air.moon_light.rgb);
        }
        let step = exp(-m.loss * dt);
        out.light += out.through * light * (1.0 - step) / max(m.loss, vec3<f32>(1e-9));
        out.through *= step;
    }
    if (with_ground && reach.y > 0.0 && reach.x <= rest) {
        let at = air_along(h, mu, reach.x);
        let there = (r * suns + reach.x * nu) / at.y;
        var light = air.sun_light.rgb * (air_sunlight(0.0, there.x, air.sun.w) * max(there.x, 0.0) / AIR_PI + air_many(0.0, there.x));
        if (air.moon_light.w >= 0.0) {
            light += air.moon_light.rgb * (air_sunlight(0.0, there.y, air.moon.w) * max(there.y, 0.0) / AIR_PI + air_many(0.0, there.y));
        }
        out.light += out.through * air.ground.rgb * light;
        out.through = vec3<f32>(0.0);
    }
    out.light *= AIR_PI;
    return out;
}

// The sky table: columns go around, rows bunch up at the horizon.
fn air_view_dir(uv: vec2<f32>) -> vec3<f32> {
    let h = clamp(air.eye.w, 0.0, air.shape.y);
    let dip = acos(clamp(sqrt(h * (2.0 * air.shape.x + h)) / (air.shape.x + h), 0.0, 1.0));
    let horizon = AIR_PI - dip;
    var angle: f32;
    if (uv.y < 0.5) {
        let c = 1.0 - 2.0 * uv.y;
        angle = horizon * (1.0 - c * c);
    } else {
        let c = 2.0 * uv.y - 1.0;
        angle = horizon + dip * c * c;
    }
    let around = uv.x * 2.0 * AIR_PI;
    let front = cross(air.eye.xyz, air.side.xyz);
    return air.eye.xyz * cos(angle) + (air.side.xyz * cos(around) + front * sin(around)) * sin(angle);
}

fn air_view_uv(dir: vec3<f32>) -> vec2<f32> {
    let h = clamp(air.eye.w, 0.0, air.shape.y);
    let dip = acos(clamp(sqrt(h * (2.0 * air.shape.x + h)) / (air.shape.x + h), 0.0, 1.0));
    let horizon = AIR_PI - dip;
    let angle = acos(clamp(dot(dir, air.eye.xyz), -1.0, 1.0));
    var v: f32;
    if (angle < horizon) {
        v = 0.5 - 0.5 * sqrt(max(0.0, 1.0 - angle / horizon));
    } else {
        v = 0.5 + 0.5 * sqrt(clamp((angle - horizon) / dip, 0.0, 1.0));
    }
    let front = cross(air.eye.xyz, air.side.xyz);
    let around = atan2(dot(dir, front), dot(dir, air.side.xyz)) / (2.0 * AIR_PI);
    return vec2<f32>(fract(around + 1.0), v);
}

// Above this the horizon is too thin for the table, and rays are marched.
fn air_high() -> bool { return air.eye.w > 0.15 * air.shape.y || air.ozone.w == 0.0; }

// The sky in a direction, without the discs.
fn air_sky(dir: vec3<f32>) -> vec3<f32> {
    if (air_high()) { return air_march(dir, 1e9, 32u, true).light; }
    let size = vec2<f32>(256.0, 128.0);
    let uv = air_view_uv(dir);
    return textureSampleLevel(air_view, air_sampler, (uv * (size - 1.0) + 0.5) / size, 0.0).rgb;
}

// What the air between the camera and a point does: light added, and in w
// the share of what is behind that it hides.
fn air_veil(uv: vec2<f32>, dir: vec3<f32>, distance: f32) -> vec4<f32> {
    let d = distance * air.haze.w;
    if (air_high()) {
        let a = air_march(dir, d, 16u, false);
        return vec4<f32>(a.light, 1.0 - dot(a.through, vec3<f32>(1.0 / 3.0)));
    }
    let z = sqrt(min(d / air.haze_loss.w, 1.0)) * AIR_SLICES - 1.0;
    let near = floor(z);
    let b = air_slice(uv, min(near + 1.0, AIR_SLICES - 1.0));
    if (near < 0.0) {
        // The first slice begins at the camera, where there is no air yet.
        let f = z + 1.0;
        return b * f * f;
    }
    return mix(air_slice(uv, near), b, z - near);
}

fn air_slice(uv: vec2<f32>, slice: f32) -> vec4<f32> {
    let tile = vec2<f32>(slice % 8.0, floor(slice / 8.0));
    let at = (tile * AIR_TILE + clamp(uv * AIR_TILE, vec2<f32>(0.5), vec2<f32>(AIR_TILE - 0.5))) / vec2<f32>(256.0, 128.0);
    return textureSampleLevel(air_far, air_sampler, at, 0.0);
}
