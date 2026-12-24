// Mirrors and portals (portals.go): a flat opening that shows a view drawn
// just before with the same projection, so a pixel of the opening is the
// same pixel of that view.
#include "frame.wgsl"
#include "portal_pass.wgsl"

struct PortalIn {
    @location(0) right: vec4<f32>,    // half side, w 1 for an ellipse
    @location(1) up: vec4<f32>,       // half side, w repeats of the normal map per metre
    @location(2) centre: vec4<f32>,   // w how far the normal map bends the image, in metres
    @location(3) rect: vec4<f32>,     // the part of this view it covers: origin, one over its size
    @location(4) tint: vec4<f32>,     // w the mip level of the blur
    @location(5) fallback: vec4<f32>, // w reflectance seen face on
    @location(6) used: vec4<f32>,     // xy the part of the texture drawn, z 1 to flip x, w how much of the view shows
};

struct PortalOut {
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) at: vec2<f32>, // from -1 to 1 across the opening
    @location(1) world: vec3<f32>,
    @location(2) @interpolate(flat) right: vec4<f32>,
    @location(3) @interpolate(flat) up: vec4<f32>,
    @location(4) @interpolate(flat) rect: vec4<f32>,
    @location(5) @interpolate(flat) tint: vec4<f32>,
    @location(6) @interpolate(flat) fallback: vec4<f32>,
    @location(7) @interpolate(flat) used: vec4<f32>,
    @location(8) @interpolate(flat) bend: f32,
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, in: PortalIn) -> PortalOut {
    var corners = array<vec2<f32>, 6>(vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, -1.0), vec2<f32>(1.0, 1.0),
        vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, 1.0), vec2<f32>(-1.0, 1.0));
    var out: PortalOut;
    out.at = corners[i];
    out.world = in.centre.xyz + in.right.xyz * out.at.x + in.up.xyz * out.at.y;
    out.clip = frame.view_proj * vec4<f32>(out.world, 1.0);
    // Someone walking through an opening gets closer to it than the near
    // plane, which must not cut a hole in it.
    out.clip.z = min(out.clip.z, out.clip.w * 0.99999);
    out.right = in.right;
    out.up = in.up;
    out.rect = in.rect;
    out.tint = in.tint;
    out.fallback = in.fallback;
    out.used = in.used;
    out.bend = in.centre.w;
    return out;
}

@fragment
fn fs_depth(in: PortalOut) {
    if (in.right.w > 0.5 && dot(in.at, in.at) > 1.0) { discard; }
}

@fragment
fn fs_main(in: PortalOut) -> @location(0) vec4<f32> {
    let across = normalize(in.right.xyz);
    let upward = normalize(in.up.xyz);
    let metres = in.at * vec2<f32>(length(in.right.xyz), -length(in.up.xyz)) * in.up.w;
    let bend = textureSample(portal_bend, portal_repeat, metres).xy * 2.0 - vec2<f32>(1.0);
    if (in.right.w > 0.5 && dot(in.at, in.at) > 1.0) { discard; }
    var shown = in.fallback.rgb;
    if (in.used.w > 0.0) {
        var uv = in.clip.xy * frame.viewport.zw;
        if (in.bend > 0.0) {
            // Where the image of a point moves when the surface tilts.
            let here = frame.view_proj * vec4<f32>(in.world, 1.0);
            let moved = frame.view_proj * vec4<f32>(in.world + (across * bend.x + upward * bend.y) * in.bend, 1.0);
            uv += (moved.xy / max(moved.w, 1e-4) - here.xy / max(here.w, 1e-4)) * vec2<f32>(0.5, -0.5);
        }
        uv = clamp((uv - in.rect.xy) * in.rect.zw, vec2<f32>(0.0), vec2<f32>(1.0));
        if (in.used.z > 0.5) { uv.x = 1.0 - uv.x; }
        let size = vec2<f32>(textureDimensions(portal_view, 0));
        let edge = 0.5 / size;
        uv = clamp(uv * in.used.xy, edge, in.used.xy - edge);
        var image = textureSampleLevel(portal_view, portal_sampler, uv, in.tint.w).rgb;
        if (in.tint.w > 0.0) {
            // Eight more taps hide the squares of the mip level.
            let step = exp2(in.tint.w) / size;
            for (var k = 0; k < 8; k++) {
                let a = 0.7853982 * f32(k) + 0.39;
                let r = select(0.55, 1.15, (k & 1) == 1);
                let tap = clamp(uv + vec2<f32>(cos(a), sin(a)) * r * step, edge, in.used.xy - edge);
                image += textureSampleLevel(portal_view, portal_sampler, tap, in.tint.w).rgb;
            }
            image /= 9.0;
        }
        let n = cross(across, upward);
        let facing = clamp(dot(n, normalize(frame.camera_pos.xyz - in.world)), 0.0, 1.0);
        let share = in.fallback.w + (1.0 - in.fallback.w) * pow(1.0 - facing, 5.0);
        shown = mix(shown, image * in.tint.rgb, share * in.used.w);
    }
    return vec4<f32>(shown, 1.0);
}
