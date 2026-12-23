fn surface_hash(p: vec2<f32>) -> vec2<f32> {
    let q = fract(vec3<f32>(p.xyx) * vec3<f32>(0.1031,0.1030,0.0973));
    let h = q + dot(q, q.yzx + vec3<f32>(33.33));
    return fract((h.xx+h.yz)*h.zy);
}

fn surface_noise(p: vec2<f32>) -> f32 {
    let i = floor(p);
    let f = smoothstep(vec2<f32>(0.0),vec2<f32>(1.0),fract(p));
    return mix(mix(surface_hash(i).x,surface_hash(i+vec2<f32>(1,0)).x,f.x),
               mix(surface_hash(i+vec2<f32>(0,1)).x,surface_hash(i+vec2<f32>(1,1)).x,f.x),f.y);
}

// Blend four offset copies in a continuous lattice. Explicit derivatives
// keep mip selection independent of discontinuities in random offsets.
fn surface_random(tex: texture_2d<f32>, p: vec2<f32>) -> vec4<f32> {
    let i = floor(p);
    let f = smoothstep(vec2<f32>(0.0),vec2<f32>(1.0),fract(p));
    let x = dpdx(p);
    let y = dpdy(p);
    return mix(mix(textureSampleGrad(tex,material_sampler,p+surface_hash(i),x,y),
                   textureSampleGrad(tex,material_sampler,p+surface_hash(i+vec2<f32>(1,0)),x,y),f.x),
               mix(textureSampleGrad(tex,material_sampler,p+surface_hash(i+vec2<f32>(0,1)),x,y),
                   textureSampleGrad(tex,material_sampler,p+surface_hash(i+vec2<f32>(1,1)),x,y),f.x),f.y);
}

fn surface_weights(normal: vec3<f32>) -> vec3<f32> {
    // The vertex cofactor transform preserves scale in the normal length.
    // Remove it before taking fourth powers, especially on small props.
    let n = normal * inverseSqrt(max(dot(normal, normal), 1e-30));
    let w = n*n*n*n;
    return w / max(0.00001, w.x+w.y+w.z);
}

fn surface_normal_axis(texel: vec4<f32>,axis:u32,normal:vec3<f32>,tangent:vec4<f32>)->vec4<f32>{
    let n=normalize(normal);
    let t=normalize(tangent.xyz-n*dot(n,tangent.xyz));
    let b=cross(n,t)*tangent.w;
    let xy=texel.xy*2.0-1.0;
    var d=vec3<f32>(xy,0.0);
    if axis==0u { d=d.zyx; }
    if axis==1u { d=d.xzy; }
    let v=normalize(vec3<f32>(dot(d,t),dot(d,b),max(0.1,texel.z*2.0-1.0)));
    return vec4<f32>(v*0.5+0.5,1.0);
}

fn surface_detail(a:vec4<f32>,b:vec4<f32>,amount:f32)->vec4<f32>{
    let xy=(a.xy-0.5)+(b.xy-0.5)*amount;
    let normal=normalize(vec3<f32>(xy*2.0,max(0.05,a.z*2.0-1.0)));
    return vec4<f32>(normal*0.5+0.5,a.a);
}

// March a tangent-space ray through the packed height profile. Interpolate
// the two samples bracketing the crossing to suppress layer stepping.
fn surface_parallax(p:LitOut, uv:vec2<f32>, height:f32)->vec2<f32>{
    let n=normalize(p.normal);
    let t=normalize(p.tangent.xyz-n*dot(p.tangent.xyz,n));
    let b=cross(n,t)*p.tangent.w;
    let v=normalize(frame.camera_pos.xyz-p.world);
    let step_uv=vec2<f32>(dot(v,t),dot(v,b))*(-height/16.0)/max(0.18,dot(v,n));
    let dx=dpdx(uv);
    let dy=dpdy(uv);
    var previous=1.0;
    for(var i=0;i<=16;i++){
        let d=f32(i);
        let gap=1.0-d/16.0-textureSampleGrad(metal_rough_tex,material_sampler,uv+d*step_uv,dx,dy).r;
        if gap<=0.0 {return step_uv*max(0.0,d+gap/max(previous-gap,0.00001));}
        previous=gap;
    }
    return step_uv*16.0;
}
