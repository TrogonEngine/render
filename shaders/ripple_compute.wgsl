// Two time levels of a damped, linear wave equation on a fixed XZ patch.
// One 60 Hz update reads a field and writes the other field in full.
struct RippleParams {
    dimensions: vec4<u32>,  // field side in samples, impact count
    origin: vec4<f32>,      // local lower XZ, samples/metre, Courant number squared
    impacts: array<vec4<f32>, 64>, // grid XZ, inverse radius squared, displacement
};
@group(0) @binding(0) var<uniform> ripple_params: RippleParams;
@group(0) @binding(1) var<storage,read> ripple_src: array<vec2<f32>>;
@group(0) @binding(2) var<storage,read_write> ripple_dst: array<vec2<f32>>;
@group(0) @binding(3) var<storage,read_write> ripple_mesh: array<f32>;

@compute @workgroup_size(8,8)
fn cs_ripple_clear(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = ripple_params.dimensions.x;
    if (id.x < n && id.y < n) {
        ripple_dst[id.y*n+id.x] = vec2<f32>(0.0);
    }
}

@compute @workgroup_size(8,8)
fn cs_propagate(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = ripple_params.dimensions.x;
    if (id.x >= n || id.y >= n) { return; }
    let i = id.y*n + id.x;
    let edge = min(min(id.x,id.y), n-1u-max(id.x,id.y));
    if (edge == 0u) {
        ripple_dst[i] = vec2<f32>(0.0);
        return;
    }
    let old = ripple_src[i];
    let lap = ripple_src[i-1u].x + ripple_src[i+1u].x +
              ripple_src[i-n].x + ripple_src[i+n].x - 4.0*old.x;
    // A damping band at the edge lets outward waves lose energy.
    let damp = mix(0.54, 0.975, smoothstep(0.0, 8.0, f32(edge)));
    let y = old.x + damp*(old.x - old.y) + ripple_params.origin.w*lap;
    ripple_dst[i] = vec2<f32>(clamp(y,-0.2,0.2), old.x);
}

@compute @workgroup_size(8,8)
fn cs_impact(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = ripple_params.dimensions.x;
    if (id.x >= n || id.y >= n) { return; }
    let i = id.y*n + id.x;
    var height = 0.0;
    for (var j=0u; j<ripple_params.dimensions.y; j++) {
        let hit = ripple_params.impacts[j];
        let delta = vec2<f32>(id.xy) - hit.xy;
        let k = max(0.0, 1.0-dot(delta,delta)*hit.z);
        height += hit.w*k*k;
    }
    let edge = min(min(id.x,id.y), n-1u-max(id.x,id.y));
    // Apply the displacement to both time levels to preserve velocity.
    let shifted = ripple_src[i] + vec2<f32>(height*smoothstep(0.0,3.0,f32(edge)));
    ripple_dst[i] = clamp(shifted, vec2<f32>(-0.2), vec2<f32>(0.2));
}

@compute @workgroup_size(64)
fn cs_ripple_mesh(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= arrayLength(&ripple_mesh)/12u) { return; }
    let k = id.x*12u;
    let n = ripple_params.dimensions.x;
    let corner = ripple_params.origin;
    let pos = vec2<f32>(ripple_mesh[k],ripple_mesh[k+2u]);
    let uv = (pos - corner.xy)*corner.z;
    if (any(uv < vec2<f32>(0.0)) || any(uv >= vec2<f32>(f32(n-1u)))) { return; }
    let i = u32(uv.y)*n + u32(uv.x);
    let f = fract(uv);
    let a = ripple_src[i].x;
    let b = ripple_src[i+1u].x;
    let c = ripple_src[i+n].x;
    let d = ripple_src[i+n+1u].x;
    let wet = smoothstep(0.0, 0.35, ripple_mesh[k+6u]);
    let h = mix(mix(a,b,f.x),mix(c,d,f.x),f.y);
    let slope = vec2<f32>(mix(b-a,d-c,f.y), mix(c-a,d-b,f.x))*corner.z;
    let ny = ripple_mesh[k+4u];
    ripple_mesh[k+1u] += h*wet;
    ripple_mesh[k+3u] -= slope.x*ny*wet;
    ripple_mesh[k+5u] -= slope.y*ny*wet;
}
