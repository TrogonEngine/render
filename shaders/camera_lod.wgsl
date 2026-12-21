// Camera records contain eye.xyz, projected pixels per metre at distance
// one, then the four columns of the view-projection matrix. Each draw
// record holds the world sphere and (scale, radius, mesh base, firstInstance).
// Animated packets add (morph spread, joint stretch, 0, 0).
// Mesh tables follow the records. Each level stores (error, count, first).
@group(0) @binding(0) var<storage, read> lod_input: array<vec4<u32>>;
@group(0) @binding(1) var<storage, read_write> lod_args: array<u32>;

fn lod_outside(p: vec4<f32>, s: vec4<f32>) -> bool {
    return dot(p.xyz, s.xyz) + p.w < -s.w * length(p.xyz);
}

@compute @workgroup_size(64)
fn cs_lod(@builtin(global_invocation_id) id: vec3<u32>) {
    let config = lod_input[0];
    if (id.x >= config.x) { return; }
    let item = config.z + config.w * id.x;
    let sphere = bitcast<vec4<f32>>(lod_input[item]);
    let data = lod_input[item + 1u];
    let scale = bitcast<f32>(data.x);
    let radius = bitcast<f32>(data.y);
    var spread = 0.0;
    var stretch = 1.0;
    if (config.w == 3u) {
        let deformation = lod_input[item + 2u];
        spread = bitcast<f32>(deformation.x);
        stretch = bitcast<f32>(deformation.y);
    }
    var level = select(0u, lod_input[data.z].w, config.y != 0u);
    var visible = false;
    // A shared index stream uses the finest level required by any eye.
    // Hardware clipping handles an instance visible to just one camera.
    for (var i = 0u; i < config.y; i++) {
        let base = 1u + 5u * i;
        let eye = bitcast<vec4<f32>>(lod_input[base]);
        let vp = mat4x4<f32>(bitcast<vec4<f32>>(lod_input[base+1u]),
                              bitcast<vec4<f32>>(lod_input[base+2u]),
                              bitcast<vec4<f32>>(lod_input[base+3u]),
                              bitcast<vec4<f32>>(lod_input[base+4u]));
        let rows = transpose(vp);
        let outside = lod_outside(rows[3]+rows[0], sphere) || lod_outside(rows[3]-rows[0], sphere) ||
                      lod_outside(rows[3]+rows[1], sphere) || lod_outside(rows[3]-rows[1], sphere) ||
                      lod_outside(rows[2], sphere) || lod_outside(rows[3]-rows[2], sphere);
        visible = visible || !outside;
        let d = max(length(sphere.xyz - eye.xyz) - radius, 0.01);
        for (var n = 1u; n <= level; n++) {
            let error = bitcast<f32>(lod_input[data.z+n].x);
            if ((error + spread) * stretch * scale / d * eye.w > 1.0) {
                level = n - 1u;
                break;
            }
        }
    }
    let selected = lod_input[data.z + level];
    let dst = id.x * 5u;
    lod_args[dst] = selected.y;
    lod_args[dst+1u] = select(0u, 1u, visible);
    lod_args[dst+2u] = selected.z;
    lod_args[dst+3u] = 0u;
    lod_args[dst+4u] = data.w;
    // The camera's rejection mask must never hide a shadow caster or a
    // reflection visible from a different point in the scene.
    let full = (config.x + id.x) * 5u;
    lod_args[full] = selected.y;
    lod_args[full+1u] = 1u;
    lod_args[full+2u] = selected.z;
    lod_args[full+3u] = 0u;
    lod_args[full+4u] = data.w;
}
