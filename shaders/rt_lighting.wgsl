#include "photometry.wgsl"
#include "area_geometry.wgsl"
#include "tube_geometry.wgsl"

// The light channels the surface being lit is not in (light_extras.wgsl).
var<private> hit_unshared: u32 = 0u;

// Read a hit's roughness and remember its light channels.
fn take_surface(albedo_w: f32) -> f32 {
    let channels = floor(albedo_w * 0.5);
#ifdef TROGON_LIGHT_EXTRAS
    hit_unshared = u32(channels);
#endif
    return albedo_w - 2.0 * channels;
}

fn hit_shares(unshared: u32) -> bool {
#ifdef TROGON_LIGHT_EXTRAS
    return ((unshared | hit_unshared) & 255u) != 255u;
#else
    return true;
#endif
}

// hit_moon is the second directional light on a ray's hit.
fn hit_moon(p: vec3<f32>, n: vec3<f32>) -> vec3<f32> {
#ifdef TROGON_LIGHT_EXTRAS
    let facing = -dot(n, frame.moon_dir.xyz);
    if (facing <= 0.0 || !any(frame.moon_color.rgb > vec3<f32>(0.0)) || !hit_shares(frame.light_extra.z)) {
        return vec3<f32>(0.0);
    }
    return frame.moon_color.rgb * (facing * moon_cloud_visibility(p) * visibility(p + n * 0.01, -frame.moon_dir.xyz, RT_FAR, false));
#else
    return vec3<f32>(0.0);
#endif
}

// A secondary hit can be behind the eye. Test the view's resident light
// records in world space, including the tail omitted from raster clusters.
fn local_target(k: u32, p: vec3<f32>, n: vec3<f32>, eye: vec3<f32>) -> vec3<f32> {
#ifdef TROGON_LIGHT_EXTRAS
    if (!hit_shares(u32(fract(rt_lights[k].direction_type.w * 4.0) * 256.0))) { return vec3<f32>(0.0); }
#endif
    let at = rt_lights[k].position_range;
    let delta = at.xyz - p;
    let d2 = max(dot(delta, delta), 0.0001);
    let shape = rt_lights[k].direction_type;
    let kind = u32(shape.w + 0.5);
    let dir = delta * inverseSqrt(d2);
    var f = d2 / (at.w * at.w);
    var factor = dot(n, dir) / d2;
#ifdef TROGON_LIGHT_EXTRAS
    if (is_tube(shape.w)) {
        let tube = tube_facing(-delta, rt_lights[k].cone.xyz, rt_lights[k].cone.w);
        f = tube.past / (at.w * at.w);
        if (f >= 1.0) { return vec3<f32>(0.0); }
        let plain = mat3x3<f32>(vec3<f32>(1,0,0),vec3<f32>(0,1,0),vec3<f32>(0,0,1));
        factor = area_form_factor(plain, area_shape(-delta, tube.right, tube.up, 2u, n, eye), true);
        if (tube.end_radius > 0.0) { factor += area_form_factor(plain, tube_end(tube, n, eye), true); }
        factor = min(factor, 1.0);
    } else
#endif
    if (kind >= 2u) {
        let front = dot(delta, shape.xyz) < 0.0;
        if (!front && (kind & 1u) == 0u) { return vec3<f32>(0.0); }
        let side = rt_lights[k].cone;
        let right = side.xyz;
        let up = cross(shape.xyz, normalize(right)) * side.w;
        var uv = vec2<f32>(dot(-delta,right),dot(-delta,up)) / vec2<f32>(dot(right,right),side.w*side.w);
        if (kind >= 4u) {
            uv /= max(length(uv),1.0);
        } else {
            uv = clamp(uv,vec2<f32>(-1.0),vec2<f32>(1.0));
        }
        let off = delta + right * uv.x + up * uv.y;
        f = dot(off,off) / (at.w * at.w);
        if (f >= 1.0) { return vec3<f32>(0.0); }
        let polygon = area_shape(-delta, right, up, kind, n, eye);
        let identity = mat3x3<f32>(vec3<f32>(1,0,0),vec3<f32>(0,1,0),vec3<f32>(0,0,1));
        factor = area_form_factor(identity, polygon, front);
    } else if (kind == 1u) {
        let cone = rt_lights[k].cone.xy;
        let spot = clamp((dot(-dir, shape.xyz) - cone.x) * cone.y, 0.0, 1.0);
        factor *= spot * spot;
    }
    if kind<2u {factor *= beam_attenuation(rt_lights[k],dir);}
    if (f >= 1.0 || factor <= 0.0) { return vec3<f32>(0.0); }
    let fade = 1.0 - f*f;
    return rt_lights[k].color_shadow.rgb * (factor * fade * fade);
}

fn local_visibility(k: u32, p: vec3<f32>, n: vec3<f32>) -> f32 {
    if (rt_lights[k].color_shadow.w >= 0.0) {
        let at = rt_lights[k].position_range;
        let origin = p + n * 0.001;
        let beam = at.xyz - origin;
        let extent = length(beam);
        if (extent > 0.001) {
            return visibility(origin, beam / extent, extent - 0.001, false);
        }
    }
    return 1.0;
}

fn reflected_local(k: u32, p: vec3<f32>, n: vec3<f32>, eye: vec3<f32>) -> vec3<f32> {
    let value = local_target(k,p,n,eye);
    if (!any(value>vec3<f32>(0.0))) {return value;}
    return value * local_visibility(k,p,n);
}

fn reflected_ambient(p: vec3<f32>, n: vec3<f32>) -> vec3<f32> {
    var layer = 0;
    var intensity = frame.env.x;
    for (var k = 0u; k < frame.counts.z; k++) {
        let probe = frame.probes[k];
        if (probe.box_min_layer.w > 0.0 && all(p >= probe.box_min_layer.xyz) && all(p <= probe.box_max.xyz)) {
            layer = i32(probe.box_min_layer.w);
            intensity *= probe.center_intensity.w;
            break;
        }
    }
    let env = textureSampleLevel(rt_irradiance, rt_sampler, n, layer, 0.0).rgb * intensity;
    if (frame.gi_min.w > 0.5) {
        let outside = max(max(frame.gi_min.xyz - p, p - frame.gi_max.xyz), vec3<f32>(0.0));
        let weight = clamp(1.0 - length(outside)*2.0, 0.0, 1.0);
        if (weight > 0.0) { return mix(env, gi_irradiance(p, n), weight); }
    }
    return env;
}
