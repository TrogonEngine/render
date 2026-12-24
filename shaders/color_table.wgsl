// 3D colour tables, on display-referred Rec. 709 with the sRGB curve, 0 to 1.

fn table_entry(i: u32) -> vec3<f32> {
    let e = look_tables[i];
    return vec3<f32>(unpack2x16float(e.x), unpack2x16float(e.y).x);
}

fn table_curve(k: u32, c: vec3<f32>) -> vec3<f32> {
    let n = look.table_at[k].w;
    if (n == 0u) { return c; }
    let at = clamp((c - look.curve_min[k].xyz) * look.curve_scale[k].xyz, vec3<f32>(0.0), vec3<f32>(1.0)) * f32(n - 1u);
    let cell = min(vec3<u32>(at), vec3<u32>(n - 2u));
    let f = at - vec3<f32>(cell);
    let first = look.table_at[k].z;
    return vec3<f32>(
        mix(table_entry(first + cell.x).x, table_entry(first + cell.x + 1u).x, f.x),
        mix(table_entry(first + cell.y).y, table_entry(first + cell.y + 1u).y, f.y),
        mix(table_entry(first + cell.z).z, table_entry(first + cell.z + 1u).z, f.z));
}

// The six tetrahedra around the diagonal from black to white, as in Kasson,
// Nin, Plouffe and Hafner, "Performing color space conversions with
// three-dimensional linear interpolation" (1995). A grey only ever mixes greys.
fn table_cube(k: u32, c: vec3<f32>) -> vec3<f32> {
    let n = look.table_at[k].y;
    if (n == 0u) { return c; }
    let at = clamp((c - look.table_min[k].xyz) * look.table_scale[k].xyz, vec3<f32>(0.0), vec3<f32>(1.0)) * f32(n - 1u);
    let cell = min(vec3<u32>(at), vec3<u32>(n - 2u));
    let f = at - vec3<f32>(cell);
    let step = vec3<u32>(1u, n, n * n);
    let base = look.table_at[k].x + cell.x + cell.y * n + cell.z * n * n;
    // One step along the axis with the largest fraction, then all but the
    // one with the least.
    let x_y = f.x >= f.y;
    let y_z = f.y >= f.z;
    let x_z = f.x >= f.z;
    let most = select(select(step.z, step.y, y_z), select(step.z, step.x, x_z), x_y);
    let least = select(select(step.x, step.z, x_z), select(step.y, step.z, y_z), x_y);
    let hi = max(f.x, max(f.y, f.z));
    let lo = min(f.x, min(f.y, f.z));
    let mid = f.x + f.y + f.z - hi - lo;
    return table_entry(base) * (1.0 - hi) + table_entry(base + most) * (hi - mid)
         + table_entry(base + step.x + step.y + step.z - least) * (mid - lo) + table_entry(base + step.x + step.y + step.z) * lo;
}

fn from_srgb(c: vec3<f32>) -> vec3<f32> {
    return select(pow((c + 0.055) / 1.055, vec3<f32>(2.4)), c / 12.92, c <= vec3<f32>(0.04045));
}

// table_look is what the view's tables make of a linear colour, 0 to 1.
fn table_look(rgb: vec3<f32>) -> vec3<f32> {
    let c = srgb(clamp(rgb, vec3<f32>(0.0), vec3<f32>(1.0)));
    var sum = vec3<f32>(0.0);
    var left = 1.0;
    for (var k = 0u; k < look.info.x; k = k + 1u) {
        let w = look.table_min[k].w;
        sum += w * clamp(table_cube(k, table_curve(k, c)), vec3<f32>(0.0), vec3<f32>(1.0));
        left -= w;
    }
    return from_srgb(sum + max(left, 0.0) * c);
}

// table_highlight gives light above paper white the hue and the saturation
// that the tables give to the same colour at full strength.
fn table_highlight(rgb: vec3<f32>) -> vec3<f32> {
    let peak = max(rgb.r, max(rgb.g, rgb.b));
    if (peak <= 0.0) { return rgb; }
    return peak * table_look(rgb / peak);
}
