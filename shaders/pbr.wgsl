#include "reflection_direction.wgsl"
#include "photometry.wgsl"
#include "projector.wgsl"
// Metallic-roughness BRDF, shadows and lights for the opaque pass.
#include "sun_shadow.wgsl"

const PI: f32 = 3.14159265;

fn d_ggx(nh: f32, a: f32) -> f32 {
    let a2 = a * a;
    let d = nh * nh * (a2 - 1.0) + 1.0;
    return a2 / (PI * d * d);
}

// Height-correlated Smith visibility.
fn v_smith(nv: f32, nl: f32, a: f32) -> f32 {
    let a2 = a * a;
    let gv = nl * sqrt(nv * nv * (1.0 - a2) + a2);
    let gl = nv * sqrt(nl * nl * (1.0 - a2) + a2);
    return 0.5 / max(gv + gl, 1e-5);
}

fn f_schlick(f0: vec3<f32>, vh: f32) -> vec3<f32> {
    return f0 + (vec3<f32>(1.0) - f0) * pow(1.0 - vh, 5.0);
}

// Light colours are what a white diffuse surface facing the light
// reflects, so the diffuse term has no 1/pi and the specular term is
// scaled by pi to match.
#include "skin_profile.wgsl"
#ifdef DEEP_HAIR
#include "hair_volume.wgsl"
#endif
#include "strand.wgsl"

// A single GGX bounce drops light that hits a second microfacet. ab is
// the split-sum table's scale and bias, whose sum is the share a white
// metal keeps. The result is the light to add back, relative to the
// single bounce and tinted by f0 (Turquin 2019). The floor bounds the
// gain when an imported table holds bad values.
fn recovered_specular(f0: vec3<f32>, ab: vec2<f32>) -> vec3<f32> {
    return f0 * (1.0 / clamp(ab.x + ab.y, 0.25, 1.0) - 1.0);
}

// RGB holds full lighting. W tracks diffuse luminance for skin diffusion,
// so a glint or an emissive mark can stay sharp in the post pass.
fn shade_lobes(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, radiance: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, recovered: vec3<f32>) -> vec4<f32> {
    let nl = dot(n, l);
    if (nl <= 0.0) {
        return vec4<f32>(0.0);
    }
    let h = normalize(v + l);
    let nv = max(dot(n, v), 1e-4);
    let nh = max(dot(n, h), 0.0);
    let a = rough * rough;
    let f = f_schlick(f0, max(dot(v, h), 0.0));
    let spec = d_ggx(nh, a) * v_smith(nv, nl, a) * f * PI * (vec3<f32>(1.0) + recovered);
    let body = diffuse * (vec3<f32>(1.0) - f);
    return vec4<f32>((body + spec) * radiance * nl, skin_luma(body * radiance) * nl);
}

fn shade(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, radiance: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, recovered: vec3<f32>) -> vec3<f32> {
    return shade_lobes(n,v,l,radiance,diffuse,f0,rough,recovered).rgb;
}

struct Layers {
    axis: vec3<f32>,
    finish: vec4<f32>, // wet film, tangent stretch, sheen and clearcoat
    transmission: vec3<f32>,
    fibre: vec4<f32>,
    coat_alpha: f32,
    strand: bool,
    recovered: vec3<f32>, // relative gain from recovered_specular, zero for none
};

// Elliptical GGX distribution with height-correlated visibility. Swapping
// the sign swaps the long and short axes without changing lobe area.
fn brushed(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, h: vec3<f32>, a: f32, layers: Layers) -> f32 {
    let stretch = layers.finish.y;
    let aspect = sqrt(1.0 - 0.9 * abs(stretch));
    let axes = vec2<f32>(a / aspect, a * aspect);
    let width = max(vec2<f32>(0.001), select(axes, axes.yx, stretch < 0.0));
    let t = layers.axis;
    let b = cross(n, t);
    let hw = vec3<f32>(vec2<f32>(dot(h,t), dot(h,b)) / width, dot(n,h));
    let vw = vec3<f32>(vec2<f32>(dot(v,t), dot(v,b)) * width, dot(n,v));
    let lw = vec3<f32>(vec2<f32>(dot(l,t), dot(l,b)) * width, dot(n,l));
    let d = dot(hw,hw);
    let vis = 0.5 / max(lw.z * length(vw) + max(vw.z, 1e-4) * length(lw), 1e-5);
    return vis / (width.x * width.y * d * d);
}

// Normalized wrap approximates diffuse scattering around a terminator.
// At zero strength the original specular and diffuse terms are unchanged.
fn shade_scatter(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, radiance: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, scatter: vec4<f32>, layers: Layers) -> vec4<f32> {
    if layers.strand {
        return vec4<f32>(strand_light(layers.axis,v,l,radiance,diffuse,f0,rough),0.0);
    }
    let nl = dot(n, l);
    let body = diffuse * (vec3<f32>(1.0) - layers.transmission);
    let base = shade_lobes(n, v, l, radiance, body, f0, rough, layers.recovered);
    var surface = base.rgb;
    var energy = base.w;
    if (nl < 0.0) {
        let back = diffuse * layers.transmission * radiance * (-nl);
        surface += back;
        energy += skin_luma(back);
    }
    if (nl > 0.0 && any(layers.finish.yzw != vec3<f32>(0.0))) {
        let h = normalize(v + l);
        let nv = max(dot(n,v), 1e-4);
        let nh = clamp(dot(n,h), 0.0, 1.0);
        let vh = clamp(dot(v,h), 0.0, 1.0);
        let a = rough * rough;
        if (layers.finish.y != 0.0) {
            let iso = d_ggx(nh,a) * v_smith(nv,nl,a) * PI;
            surface += (brushed(n,v,l,h,a,layers) - iso) * f_schlick(f0,vh) * (vec3<f32>(1.0) + layers.recovered) * radiance * nl;
        }
        if (layers.finish.z > 0.0) {
            // Charlie distribution and Neubelt visibility for woven fibres.
            let tinted = any(layers.fibre.rgb > vec3<f32>(0.0));
            let width = select(a, layers.fibre.w * layers.fibre.w, tinted);
            let inv = 1.0 / max(width, 0.07);
            let cloth = (1.0 + 0.5 * inv) * pow(max(1.0 - nh*nh, 0.0), 0.5 * inv);
            let vis = 0.25 / max(nv + nl - nv*nl, 1e-4);
            let tint = select(sqrt(max(body, vec3<f32>(0.0))), layers.fibre.rgb, tinted);
            surface += layers.finish.z * cloth * vis * tint * radiance * nl;
        }
        if (layers.finish.w > 0.0) {
            let fresnel = (0.04 + 0.96 * pow(1.0 - vh, 5.0)) * layers.finish.w;
            let coat = d_ggx(nh, layers.coat_alpha) * v_smith(nv, nl, layers.coat_alpha) * PI * nl;
            surface = mix(surface, radiance * coat, fresnel);
            energy *= 1.0-fresnel;
        }
    }
    if (scatter.w <= 0.0) { return vec4<f32>(surface,energy); }
    let wrapped = max(0.0, nl + 0.5) / 2.25;
    let delta = wrapped - max(nl, 0.0);
    let fresnel = f_schlick(f0, sqrt(clamp(0.5 + 0.5 * dot(v,l), 0.0, 1.0)));
    let wrap = body * (vec3<f32>(1.0) - fresnel) * radiance * scatter.rgb * delta;
    return vec4<f32>(surface+wrap,energy+skin_luma(wrap));
}

// The focal length in UV units converts the shadow texel to metres.
// Keep the previous 2% cap on coarse faces and very wide cones.
fn local_receiver(world: vec3<f32>, n: vec3<f32>, dist: f32, focal: f32, pixels: f32) -> vec3<f32> {
    let texel = dist * min(0.02, 1.0 / max(1.0, pixels * focal));
    return world + n * (frame.shadow.z * texel);
}

// A virtual face covers four quadrants. Page numbers are one based. A
// repeated page covers a whole face at half resolution under pressure.
fn paged_shadow(i: u32, world: vec3<f32>, n: vec3<f32>, dist: f32, spin: vec2<f32>) -> f32 {
    let face = shadow_table.faces[i];
    let ids = face.pages;
    let split = ids.x == 0u || ids.x != ids.y;
    let resolution = frame.cluster.w * select(1.0, 2.0, split);
    let receiver = local_receiver(world, n, dist, face.params.z, resolution);
    let p = face.matrix * vec4<f32>(receiver, 1.0);
    if (p.w <= 0.0) { return 1.0; }
    let q = p.xyz / p.w;
    var uv = vec2<f32>(q.x * 0.5 + 0.5, 0.5 - q.y * 0.5);
    let depth = q.z + frame.shadow.w;
    if (!in_map(uv, depth)) { return 1.0; }
    let right = uv.x >= 0.5;
    let bottom = uv.y >= 0.5;
    let page = select(select(ids.x, ids.y, right), select(ids.z, ids.w, right), bottom);
    if (page == 0u) { return 1.0; }
    let index = page - 1u;
    let layer = i32(frame.counts.w + (index >> 2u));
    let size = frame.cluster.w;
    let origin = vec2<f32>(f32(index & 1u), f32((index >> 1u) & 1u)) * size;
    var pixels = size;
    var limit = MAX_FILTER_TEXELS;
    if (split) {
        // Same overlap as pageScale. Project into the interior so PCF
        // and blocker search can cross a tile boundary without a seam.
        let border = min(11.0, floor(size / 8.0));
        let scale = 1.0 - 2.0 * border / size;
        let tile = select(vec2<f32>(0.0), vec2<f32>(1.0), uv >= vec2<f32>(0.5));
        uv = (uv * 2.0 - tile - vec2<f32>(0.5)) * scale + vec2<f32>(0.5);
        pixels = 2.0 * size * scale;
        limit = min(limit, border - 0.5);
    }
    let sp = face.params;
    var radius = 1.0;
    if (sp.w > 0.0) {
        var sum = 0.0;
        var hits = 0.0;
        for (var tap = 0; tap < SHADOW_TAPS; tap++) {
            let at = clamp(uv * size + shadow_offset(tap, spin * limit), vec2<f32>(0.0), vec2<f32>(size - 1.0));
            let d = textureLoad(shadow_map, vec2<i32>(origin) + vec2<i32>(at), layer, 0);
            if (d > depth) {
                sum += d;
                hits += 1.0;
            }
        }
        if (hits == 0.0) { return 1.0; }
        let db = sp.y / (sum / hits + sp.x);
        let penumbra = sp.w * max(p.w - db, 0.0) / max(db, 1e-3);
        radius = min(limit, soft_radius(penumbra * sp.z / p.w * pixels));
    }
    let turn = spin * (radius / size);
    var visibility = 0.0;
    for (var tap = 0; tap < SHADOW_TAPS; tap++) {
        let at = clamp((uv + shadow_offset(tap, turn)) * size, vec2<f32>(0.5), vec2<f32>(size - 0.5));
        // Round in page space before adding the atlas offset. The same
        // tap must retain its subtexel weight when a dirty page moves
        // from one quadrant to another during a partial redraw.
        let local = round(at * 256.0) / 256.0;
        visibility += textureSampleCompareLevel(shadow_map, shadow_sampler, (origin + local) * frame.shadow.x, layer, depth);
    }
    return visibility / f32(SHADOW_TAPS);
}

// The shadow of a point or spot light from shadow slot i.
fn slot_shadow(i: u32, world: vec3<f32>, n: vec3<f32>, dist: f32, spin: vec2<f32>) -> f32 {
    if (frame.cluster.w > 0.0) {
        return paged_shadow(i, world, n, dist, spin);
    }
    let receiver = local_receiver(world, n, dist, frame.slot_params[i].z, 1.0 / frame.shadow.x);
    let p = frame.slots[i] * vec4<f32>(receiver, 1.0);
    if (p.w <= 0.0) {
        return 1.0;
    }
    let q = p.xyz / p.w;
    let uv = vec2<f32>(q.x * 0.5 + 0.5, 0.5 - q.y * 0.5);
    let depth = q.z + frame.shadow.w;
    let layer = frame.counts.w + i;
    if (!in_map(uv, depth)) {
        return 1.0;
    }
    let sp = frame.slot_params[i];
    var radius = 1.0;
    if (sp.w > 0.0) {
        let dr = p.w;
        let size = 1.0 / frame.shadow.x;
        // uv per metre at distance d is sp.z / d; casters can be anywhere
        // between the light and the receiver, so the search is capped.
        let b = blockers(uv, layer, depth, MAX_FILTER_TEXELS, spin, vec2<f32>(0.0));
        if (b.y == 0.0) {
            return 1.0;
        }
        let db = sp.y / (b.x + sp.x);
        let penumbra = sp.w * max(dr - db, 0.0) / max(db, 1e-3); // metres at the receiver
        radius = soft_radius(penumbra * sp.z / dr * size);
    }
    return shadow_filter(uv, layer, depth, radius, spin, vec2<f32>(0.0));
}

#include "local_shadow_face.wgsl"

// Area lights: the GGX lobe and the diffuse cosine integrated over the
// light's polygon with linearly transformed cosines (Heitz, Dupuy, Hill and
// Neubelt 2016). A rectangle is four corners; a disc an octagon of the
// same area.

// ltc_cell unpacks a cell's inverse matrix terms m00, m02, m20, m22.
fn ltc_cell(c: vec4<u32>) -> vec4<f32> {
    return vec4<f32>(unpack2x16float(c.x), unpack2x16float(c.y));
}

// LtcFit is the table's lobe for a roughness and a view angle: what turns
// it into a cosine, and its scale and Fresnel terms.
struct LtcFit {
    minv: mat3x3<f32>,
    lobe: vec2<f32>,
};

fn ltc_fit(rough: f32, nv: f32) -> LtcFit {
    // The table's cells, bilinearly: 64 roughnesses by 64 view angles.
    let cell = clamp(vec2<f32>(rough, sqrt(1.0 - clamp(nv, 0.0, 1.0))), vec2<f32>(0.0), vec2<f32>(1.0)) * 63.0;
    let c0 = vec2<u32>(floor(cell));
    let c1 = min(c0 + vec2<u32>(1u), vec2<u32>(63u));
    let part = cell - floor(cell);
    let a = ltc_table[c0.x + c0.y * 64u];
    let b = ltc_table[c1.x + c0.y * 64u];
    let c = ltc_table[c0.x + c1.y * 64u];
    let d = ltc_table[c1.x + c1.y * 64u];
    let m = mix(mix(ltc_cell(a), ltc_cell(b), part.x), mix(ltc_cell(c), ltc_cell(d), part.x), part.y);
    let lobe = mix(mix(unpack2x16float(a.z), unpack2x16float(b.z), part.x), mix(unpack2x16float(c.z), unpack2x16float(d.z), part.x), part.y);
    let minv = mat3x3<f32>(vec3<f32>(m.x, 0.0, m.y), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(m.z, 0.0, m.w));
    return LtcFit(minv, lobe);
}

#include "area_geometry.wgsl"
#ifdef TROGON_LIGHT_EXTRAS
#include "light_extras.wgsl"
#endif

// area_light adds the area light at index k. Its shadow is seen from its
// centre, its front's in its slot and its back's in the next.
fn area_light(k: u32, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, spin: vec2<f32>, recovered: vec3<f32>) -> vec4<f32> {
    let at = lights[k].position_range;
    let shape = lights[k].direction_type;
    let kind = u32(shape.w + 0.5);
    let to = world - at.xyz;
    let front = dot(to, shape.xyz) > 0.0;
    if (!front && (kind & 1u) == 0u) {
        return vec4<f32>(0.0);
    }
    let half_side = lights[k].cone;
    let right = half_side.xyz;
    let w = length(right);
    let up = cross(shape.xyz, right) * (half_side.w / w);
    // Reject a source entirely below the receiver's tangent plane
    // before evaluating the two area integrals. A disc fits its rectangle.
    if (dot(n,to) >= abs(dot(n,right)) + abs(dot(n,up))) {
        return vec4<f32>(0.0);
    }
    // The range is measured from the closest point of the light.
    var local = vec2<f32>(dot(to, right), dot(to, up)) / vec2<f32>(w * w, half_side.w * half_side.w);
    if (kind >= 4u) {
        local = local / max(length(local), 1.0);
    } else {
        local = clamp(local, vec2<f32>(-1.0), vec2<f32>(1.0));
    }
    let off = to - right * local.x - up * local.y;
    let f = dot(off, off) / (at.w * at.w);
    if (f >= 1.0) {
        return vec4<f32>(0.0);
    }
    var window = (1.0 - f * f) * (1.0 - f * f);
    let slot = lights[k].color_shadow.w;
    if (slot >= 0.0) {
        window = window * slot_shadow(u32(slot) + select(1u, 0u, front), world, n, length(to), spin);
        if (window <= 0.0) {
            return vec4<f32>(0.0);
        }
    }
    let polygon = area_shape(to, right, up, kind, n, v);
    let fit = ltc_fit(rough, dot(n, v));
#ifdef TROGON_LIGHT_EXTRAS
    let picture = light_picture(k);
    if (picture > 0u) {
        let level = mat3x3<f32>(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(0.0, 0.0, 1.0));
        let shine = area_picture(fit.minv, polygon, front, picture) * (f0 * fit.lobe.x + (vec3<f32>(1.0) - f0) * fit.lobe.y) * (vec3<f32>(1.0) + recovered);
        let wash = diffuse * area_picture(level, polygon, front, picture);
        let color = lights[k].color_shadow.rgb * window;
        return vec4<f32>(color * (wash + shine), skin_luma(color * wash));
    }
#endif
    let spec = area_form_factor(fit.minv, polygon, front) * (f0 * fit.lobe.x + (vec3<f32>(1.0) - f0) * fit.lobe.y) * (vec3<f32>(1.0) + recovered);
    let diff = area_form_factor(mat3x3<f32>(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(0.0, 0.0, 1.0)), polygon, front);
    let light = lights[k].color_shadow.rgb;
    return vec4<f32>(light * (window * (diffuse * diff + spec)), skin_luma(light * diffuse) * (window * diff));
}

// point_light adds the light at index k, or the area light there. It
// reads each field where it is used: a light behind the surface or out of
// reach costs one read, and fewer values are held while the shadow is
// filtered.
fn point_lobes(k: u32, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, spin: vec2<f32>, scatter: vec4<f32>, layers: Layers) -> vec4<f32> {
#ifdef TROGON_LIGHT_EXTRAS
    if (!shares_channel(light_unshared(k))) {
        return vec4<f32>(0.0);
    }
    if (is_tube(lights[k].direction_type.w)) {
        return tube_light(k, world, n, v, diffuse, f0, rough, spin, layers.recovered);
    }
#endif
    if (lights[k].direction_type.w > 1.5) {
        return area_light(k, world, n, v, diffuse, f0, rough, spin, layers.recovered);
    }
    let at = lights[k].position_range;
    let d = at.xyz - world;
    let dist2 = max(dot(d, d), 1e-4);
    let f = dist2 / (at.w * at.w);
    if (f >= 1.0 || (!layers.strand && scatter.w == 0.0 && !any(layers.transmission > vec3<f32>(0.0)) && dot(n, d) <= 0.0)) {
        return vec4<f32>(0.0);
    }
    let dir = d * inverseSqrt(dist2);
    let window = 1.0 - f * f;
    var atten = window * window / dist2 * projector_gain(lights[k],dir);
    var slot = lights[k].color_shadow.w;
    let spot = lights[k].direction_type;
    if (spot.w > 0.5) {
        let cone = lights[k].cone.xy;
        let s = clamp((dot(-dir, spot.xyz) - cone.x) * cone.y, 0.0, 1.0);
        atten = atten * s * s;
    }
    if (atten > 0.0 && slot >= 0.0) {
        slot = slot + f32(local_shadow_face(-d, spot, lights[k].cone.x));
#ifdef DEEP_HAIR
        let out = min(hair_exit(dir), 0.95*sqrt(dist2));
        atten = atten * slot_shadow(u32(slot), world+dir*out, n, sqrt(dist2)-out, spin);
#else
        atten = atten * slot_shadow(u32(slot), world, n, sqrt(dist2), spin);
#endif
    }
    if (atten <= 0.0) {
        return vec4<f32>(0.0);
    }
#ifdef DEEP_HAIR
    hair_tau = hair_march(dir, sqrt(dist2), spin);
#endif
#ifdef TROGON_LIGHT_EXTRAS
    let picture = light_picture(k);
    if (picture > 0u) {
        let color = lights[k].color_shadow.rgb * projected_image(lights[k], picture, dir, picture_pixel(world, sqrt(dist2)));
        return shade_scatter(n, v, dir, color * atten, diffuse, f0, rough, scatter, layers);
    }
#endif
    return shade_scatter(n, v, dir, lights[k].color_shadow.rgb * atten, diffuse, f0, rough, scatter, layers);
}

fn point_light(k: u32, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, spin: vec2<f32>, scatter: vec4<f32>, layers: Layers) -> vec3<f32> {
    return point_lobes(k,world,n,v,diffuse,f0,rough,spin,scatter,layers).rgb;
}

// The light cluster of a pixel at a view distance.
fn cluster_of(pos: vec2<f32>, view_dist: f32) -> u32 {
    let g = frame.cluster;
    let tile = min(vec2<u32>(pos * g.xy * frame.viewport.zw), vec2<u32>(g.xy) - vec2<u32>(1u));
    let s = log(max(view_dist, 1e-4)) * frame.cluster_z.x + frame.cluster_z.y;
    let slice = u32(clamp(s, 0.0, g.z - 1.0));
    return (slice * u32(g.y) + tile.y) * u32(g.x) + tile.x;
}

// Use the same ranked light list, projector masks, area shapes and shadow
// slots for opaque surfaces and water. Skip the grid for unlit captures.
fn clustered_lobes(initial: vec4<f32>, pixel: vec2<f32>, view_dist: f32, world: vec3<f32>,
                      n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>,
                      rough: f32, spin: vec2<f32>, scatter: vec4<f32>, layers: Layers) -> vec4<f32> {
    if frame.counts.x == 0u { return initial; }
    var color = initial;
    let cl = clusters[cluster_of(pixel, view_dist)];
    var left = select(1024u, frame.pixel_lights, frame.pixel_lights>0u);
    for (var words = cl.y; words != 0u && left>0u; words = words & (words - 1u)) {
        let word = firstTrailingBit(words);
        for (var bits = light_index[cl.x + word]; bits != 0u && left>0u; bits = bits & (bits - 1u)) {
            left--;
            let k = word * 32u + firstTrailingBit(bits);
            color = color + point_lobes(k, world, n, v, diffuse, f0, rough, spin, scatter, layers);
        }
    }
    return color;
}

fn clustered_lighting(initial: vec3<f32>, pixel: vec2<f32>, view_dist: f32, world: vec3<f32>,
                      n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>,
                      rough: f32, spin: vec2<f32>, scatter: vec4<f32>, layers: Layers) -> vec3<f32> {
    return clustered_lobes(vec4<f32>(initial,0.0),pixel,view_dist,world,n,v,diffuse,f0,rough,spin,scatter,layers).rgb;
}

// Box projection (§6 room probes): the reflected ray is intersected with
// the room's box, and the probe is sampled towards the hit point, so
// reflections line up with the room instead of sitting at infinity.
fn box_project(world: vec3<f32>, dir: vec3<f32>, p: Probe) -> vec3<f32> {
    let inv = 1.0 / dir;
    let a = (p.box_max.xyz - world) * inv;
    let b = (p.box_min_layer.xyz - world) * inv;
    let far = max(a, b);
    let t = min(min(far.x, far.y), far.z);
    return world + dir * t - p.center_intensity.xyz;
}
#include "screen_shadows.wgsl"

#include "irradiance.wgsl"
