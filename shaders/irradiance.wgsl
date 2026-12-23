// Preserve a smooth transition across small cells. A fixed 3% fade
// otherwise collapses to less than a pixel on dense indoor grids.
// Cap the receiver fade at 12% of a cell or 3 cm in fine grids.
fn gi_visibility_scale(cell: vec3<f32>) -> vec3<f32> {
    return max(max(cell,vec3<f32>(0.001)),min(cell*4.0,vec3<f32>(1.0)));
}

// The four blocker planes use the encoding in dynamicgi.packPlane.
fn gi_wall_weight(wall: f32, delta: vec3<f32>, receiver: vec3<f32>, cell: vec3<f32>, radius: f32) -> f32 {
    let bits = bitcast<u32>(wall)-0x00800000u;
    let distance = f32(bits>>20u)*(radius/1023.0);
    let e = vec2<f32>(f32(bits&1023u),f32((bits>>10u)&1023u))*(2.0/1023.0)-1.0;
    var n = vec3<f32>(e,1.0-abs(e.x)-abs(e.y));
    if (n.z<0.0) {
        let signXY = select(vec2<f32>(-1.0),vec2<f32>(1.0),e>=vec2<f32>(0.0));
        n = vec3<f32>((1.0-abs(e.yx))*signXY,n.z);
    }
    n = normalize(n);
    let thickness = length(gi_visibility_scale(cell)*n);
    let offset = dot(delta,n);
    let actual = dot(receiver,n);
    let crossed = smoothstep(0.003,0.045,(offset-distance)/thickness);
    let leak = smoothstep(0.0,0.03,(actual-distance)/thickness);
    return 1.0-max(crossed,leak*smoothstep(0.0,0.1,(actual-offset)/thickness));
}

// How much of an irradiance volume's light screen or ray occlusion lets
// through. The probes already hold the room's own occlusion. Darkening it
// again draws wide bands along every corner, so only tight creases, too
// small for the probes, keep most of their shade.
fn gi_occlusion(screen: f32) -> f32 {
    let shut = 1.0 - screen;
    return 1.0 - shut * shut * shut;
}

// The share of the light around a solid that reaches the surfaces it hides.
const GI_SOLID: f32 = 0.3;
// The weight of visible probes below which buried ones start to stand in.
const GI_FADE: f32 = 0.15;

// E(n)/pi from the irradiance volume at p: its probes' coefficients
// interpolated trilinearly (clamped to the box), evaluated at n.
fn gi_irradiance(p: vec3<f32>, n: vec3<f32>) -> vec3<f32> {
    let light = gi_lookup(p,n,1.0);
    if (light.w>=1.0) { return light.rgb; }
    // The step off the surface went into something close by, as under a
    // ball. Look again from the surface itself.
    return mix(gi_lookup(p,n,0.0).rgb,light.rgb,light.w);
}

// The light at p, sampled lift times the usual step off the surface, and how
// far to trust it: less than one where only buried probes had any to give.
fn gi_lookup(p: vec3<f32>, n: vec3<f32>, lift: f32) -> vec4<f32> {
    let res = vec3<i32>(frame.gi_res.xyz);
    let ext = frame.gi_max.xyz - frame.gi_min.xyz;
    let top = vec3<f32>(max(res - vec3<i32>(1), vec3<i32>(0)));
    let cell = ext/max(top,vec3<f32>(1.0));
    let radius = length(cell);
    // Sample on the lit side. Probes behind a curved receiver can sit
    // inside the object and see none of the surrounding illumination.
    // Dense indoor grids need clearance around a curved receiver.
    // Aim for 25 cm along the normal, keeping the usual 45% offset
    // on coarse grids and never advancing more than 70% of a cell.
    let bias = clamp(0.25/max(length(cell*n),0.001),0.45,0.70);
    let samplePos = select(p,p+n*cell*(bias*lift),frame.gi_res.w!=0u);
    let g = clamp((samplePos - frame.gi_min.xyz) / max(ext, vec3<f32>(1e-6)) * top, vec3<f32>(0.0), top);
    let i0 = min(vec3<i32>(floor(g)), max(res - vec3<i32>(2), vec3<i32>(0)));
    let f = g - vec3<f32>(i0);
    let i1 = min(i0 + vec3<i32>(1), res - vec3<i32>(1));
    // The basis at n, applied probe by probe: the sum is that of the
    // interpolated coefficients, with fewer values held.
    let basis = vec4<f32>(0.282095, 0.488603 * n.yzx);
    var sum = vec3<f32>(0.0);
    var total = 0.0;
    var visibleWeight = 0.0;
    var solid = vec3<f32>(0.0);
    var solidWeight = 0.0;
    var covered = 0.0;
    for (var corner = 0; corner < 8; corner = corner + 1) {
        let bit = vec3<i32>(corner & 1, (corner >> 1u) & 1, (corner >> 2u) & 1);
        let at = select(i0, i1, bit == vec3<i32>(1));
        let wv = select(vec3<f32>(1.0) - f, f, bit == vec3<i32>(1));
        let k = u32(at.x + res.x * (at.y + res.y * at.z)) * 3u;
        let c = vec3<f32>(dot(gi_probes[k], basis), dot(gi_probes[k + 1u], basis), dot(gi_probes[k + 2u], basis));
        let tri = wv.x * wv.y * wv.z;
        var visibility = 1.0;
        if (frame.gi_res.w != 0u) {
            let hist = u32(res.x*res.y*res.z)*3u+k;
            let pos = gi_probes[hist];
            let neg = gi_probes[hist+1u];
            if (pos.w>0.0) {
                let location = select(vec3<f32>(at),vec3<f32>(0.5),res==vec3<i32>(1));
                let origin = frame.gi_min.xyz+location*cell;
                let delta = samplePos - origin;
                let receiver = p - origin;
                var own = 0.0;
                if (fract(pos.w)>0.25) {
                    // On its own solid's surface such a probe is right.
                    // On another's, that solid is in the way.
                    solid += c*tri;
                    solidWeight += tri;
                    own = smoothstep(-0.05,0.05,dot(receiver,n)/radius);
                    covered += tri*(1.0-own);
                    // Not on something past the object's own surface.
                    let past = max(receiver-pos.xyz,-receiver-neg.xyz)/cell;
                    own *= step(0.5,fract(pos.w))*(1.0-smoothstep(0.1,0.5,max(past.x,max(past.y,past.z))));
                }
                // Test both ends of the bias segment. An offset alone
                // can step through a thin blocker into the lit room.
                let unit = gi_visibility_scale(cell);
                let beyond = max(delta-pos.xyz,-delta-neg.xyz)/unit;
                let crossed = smoothstep(0.005,0.065,max(beyond.x,max(beyond.y,beyond.z)));
                // Measure the bias along the receiver's original side even
                // when it passes the probe. Fade the correction at grazing
                // angles to avoid tracing the receiver's own silhouette.
                let side = select(neg.xyz,pos.xyz,receiver>=vec3<f32>(0.0));
                let along = select(delta-receiver,receiver-delta,receiver>=vec3<f32>(0.0));
                let leak = smoothstep(vec3<f32>(0.0),vec3<f32>(0.03),(abs(receiver)-side)/unit)
                         * smoothstep(vec3<f32>(0.0),vec3<f32>(0.1),along/unit);
                visibility *= 1.0-max(crossed,max(leak.x,max(leak.y,leak.z)));
                // A diagonal wall can cut a cell before any single
                // coordinate of the receiver exceeds the axial reach.
                let walls = gi_probes[hist+2u];
                // Keep component reads static for the native shader reader.
                if (walls.x!=0.0) {
                    visibility *= gi_wall_weight(walls.x,delta,receiver,cell,radius);
                    if (walls.y!=0.0) { visibility *= gi_wall_weight(walls.y,delta,receiver,cell,radius); }
                    if (walls.z!=0.0) { visibility *= gi_wall_weight(walls.z,delta,receiver,cell,radius); }
                    if (walls.w!=0.0) { visibility *= gi_wall_weight(walls.w,delta,receiver,cell,radius); }
                }
                visibility = max(visibility,own);
            }
        }
        let weight = tri * visibility;
        sum += c * weight;
        total += weight;
        visibleWeight += weight * visibility;
    }
    var trust = 1.0;
    if (frame.gi_res.w != 0u) {
        // At the edge of a cell a fully visible corner can carry a tiny
        // trilinear weight. Dimming it as if it were occluded produces
        // dark pinholes on curved receivers. Use the contributing probes'
        // weighted mean visibility for the 10% fade. Keep a 1% support
        // floor so a vanishing corner cannot light the next cell.
        let support = max(total,0.01);
        let meanVisibility = visibleWeight/support;
        let seen = min(1.0,meanVisibility/0.1);
        // Under a ball or against a plinth every probe can be hidden.
        // Those inside the solid hold the light around it. Let some
        // through instead of drawing a black patch in the grid's shape.
        // Fade to it by the weight of the visible probes too, or the last
        // of a hidden cell's light leaves a dark outline.
        let shown = seen*min(1.0,total/GI_FADE);
        let share = smoothstep(0.0,0.002,solidWeight);
        let inv = 1.0/max(solidWeight,1e-4);
        let around = solid*(inv*mix(1.0,GI_SOLID,min(1.0,2.0*covered*inv)));
        sum = mix(sum*(seen/support),mix(around,sum/max(total,1e-4),shown),share);
        trust = mix(1.0,shown,share);
    }
    return vec4<f32>(max(vec3<f32>(0.0), sum),trust);
}
