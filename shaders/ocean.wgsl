#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"
#include "screen_shadows.wgsl"
#include "foliage.wgsl"

struct OceanOut {
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) world: vec3<f32>,
    @location(1) normal: vec3<f32>,
    @location(2) water: vec4<f32>,
    @location(3) flow: vec3<f32>,
};

@vertex fn vs_main(v: VSIn) -> OceanOut {
    var o: OceanOut;
    let world = world_position(v);
    o.clip = frame.view_proj*world;
    o.world = world.xyz;
    o.normal = v.normal;
    o.water = vec4<f32>(v.uv.x + v.pos.y, v.uv.y, v.tangent.x, v.pos.y);
    // Advect detail with the same water parcel as the geometric wave.
    let wind = material.base_color.xy;
    let across = vec2<f32>(-wind.y, wind.x);
    let local = vec2<f32>(dot(v.tangent.yz,wind),dot(v.tangent.yz,across));
    o.flow = vec3<f32>(local + v.color.xy, v.color.z);
    return o;
}

@fragment fn fs_main(v: OceanOut) -> @location(0) vec4<f32> {
    let p = v.flow.xy / 256.0;
    let t = v.flow.z / 256.0;
    let eye = frame.camera_pos.xyz - v.world;
    let d = length(eye);
    let view = normalize(eye);
    let light = -frame.sun_dir.xyz;
    let wind = material.base_color.xy;
    let across = vec2<f32>(-wind.y,wind.x);

    // Four directional bands. Integer frequencies maintain periodicity
    // across origin shifts. The sampler filters out subpixel wavelengths.
    // At glancing angles avoid blurring horizontal wave detail by the
    // entire projected length of one pixel along the view direction.
    let dx = length(dpdx(p));
    let dy = length(dpdy(p));
    let footprint = max(sqrt(dx*dy),0.34*max(dx,dy));
    let lod = log2(max(0.00001,footprint)*f32(textureDimensions(normal_tex).x));
    let a = textureSampleLevel(normal_tex,material_sampler,p*9.0-vec2<f32>(17.0,2.0)*t,lod+2.6);
    let b = textureSampleLevel(normal_tex,material_sampler,p*21.0+p.yx*vec2<f32>(9.0,-9.0)-vec2<f32>(29.0,-4.0)*t,lod+3.9);
    let c = textureSampleLevel(normal_tex,material_sampler,p*59.0+p.yx*vec2<f32>(-31.0,31.0)-vec2<f32>(43.0,6.0)*t,lod+5.4);
    let mid = b.xy-0.5;
    let fine = c.xy-0.5;
    let chop = textureSampleLevel(normal_tex,material_sampler,p*3.0-vec2<f32>(9.0,1.0)*t,lod+0.65);
    let slopes = (chop.xy-0.5)*0.26+(a.xy-0.5)*0.41 + (mid*0.92+mid.yx*vec2<f32>(-0.39,0.39))*0.32
                 + (fine*0.89+fine.yx*vec2<f32>(0.465,-0.465))*0.21;
    let depth = max(0.0,v.water.x);
    let crest = v.water.y;
    let strength = sqrt(material.base_color.z)*(0.67+0.33*smoothstep(0.0,1.2,depth));
    let ripple = (wind*slopes.x+across*slopes.y)*strength;
    let n = normalize(normalize(v.normal)+vec3<f32>(ripple.x,0.0,ripple.y));
    let facing = clamp(dot(n,view),0.0,1.0);
    let sky = reflected_direction(-view,n);
    let sun = clamp(dot(sky,light),0.0,1.0);
    let grazing = pow(1.0-facing,5.0);
    let fresnel = 0.021+(0.83-0.48*smoothstep(42.0,210.0,d))*grazing;
    let horizon = mix(vec3<f32>(0.24,0.45,0.66),vec3<f32>(0.77,0.68,0.54),pow(sun,38.0));
    let reflected = mix(horizon,vec3<f32>(0.045,0.22,0.50),smoothstep(0.0,0.73,sky.y));

    // Light returning from the seabed loses red wavelengths first.
    let throughput = exp(-vec3<f32>(2.8,1.30,0.85)*depth);
    let body = vec3<f32>(0.0015,0.023,0.062)+throughput*vec3<f32>(0.053,0.405,0.29);
    let back = clamp(dot(view,-light),0.0,1.0);
    let transmission = smoothstep(0.01,0.42,crest)*smoothstep(-0.25,0.85,v.water.w);
    let scatter = vec3<f32>(0.003,0.19,0.13)*transmission*(0.32+back*back);
    let illum = 0.47+0.38*max(0.0,dot(n,light))+0.23*n.y+crest*0.39;
    // Receive the same cascades as land. Only direct light disappears
    // in shadow. The surface still reflects the surrounding sky.
    let direct = canopy_sun(v.world,normalize(v.normal));
    let diffuse = 0.22+0.78*direct;
    var color = mix((body*illum + scatter)*diffuse,reflected,fresnel);
    // Widen the sun lobe where the finest wind waves fall below a pixel.
    let blur = smoothstep(23.0,145.0,d);
    let glitter = pow(sun,mix(1700.0,175.0,blur))*mix(12.0,0.85,blur);
    let warm = frame.sun_color.rgb*vec3<f32>(1.0,0.79,0.49);
    color += direct*warm*(glitter+0.31*pow(sun,62.0))*(0.36+0.64*grazing);

    // A cellular sheet tears apart behind the moving compression front.
    let warp = (chop.xy-0.5)*0.22 + (a.xy-0.5)*0.095+(b.xy-0.5)*0.041;
    let froth = textureSampleLevel(normal_tex,material_sampler,p*vec2<f32>(36.0,21.0)-vec2<f32>(9.0,1.0)*t+warp,lod+5.1);
    let bubbles = textureSampleLevel(normal_tex,material_sampler,p*vec2<f32>(121.0,87.0)-vec2<f32>(23.0,-3.0)*t+warp*2.0,lod+6.8);
    let grain = 0.55*froth.w+0.27*bubbles.w+0.18*c.w;
    let lace = clamp(0.63*froth.z+0.56*bubbles.z+0.20*c.z,0.0,1.0);
    let spray = dot(a.xy-0.5, vec2<f32>(0.22,0.18));
    let front = smoothstep(0.25,0.38,crest+0.15*(grain-0.45)+spray);
    let trail = smoothstep(0.17,0.36,v.water.z+0.11*(grain-0.44)-spray);
    let breaker = front*(0.54+0.48*lace)+trail*(0.065+0.79*lace);
    // The leading edge follows the beach contour. The swash behind
    // it forms broken parallel ribbons as the water recedes.
    let runup = depth+0.13*(grain-0.48)+0.052*(b.w-0.5)+0.055*mid.x;
    let shore = 1.0-smoothstep(0.0,0.17,runup);
    let shallow = 1.0-smoothstep(0.15,0.86,runup);
    let pulse = sin(18.0*runup+6.2831853*67.0*t+3.1*chop.x+1.4*a.y);
    // Expose the seabed between broken fronts. Keep the foam coverage
    // bounded when both the incoming sheet and the undertow overlap.
    let channels = smoothstep(0.32,0.78,0.48*chop.w+0.32*a.w+0.20*grain);
    let bands = smoothstep(0.13,0.94,pulse);
    let wash = shallow*(0.025+0.54*lace+bands*(0.16+0.32*lace))*(0.32+0.68*channels);
    let fringe = shore*(0.12+0.53*lace+0.15*channels);
    let foam = clamp(max(breaker,fringe+(1.0-fringe)*wash),0.0,1.0);
    let white = vec3<f32>(0.69,0.87,0.93)*(0.72+0.28*grain)+warm*(0.12+0.8*max(0.0,dot(n,light)));
    color = mix(color, white*diffuse, foam);
    color = mix(color, horizon, smoothstep(120.0,1050.0,d));
    return vec4<f32>(max(color,vec3<f32>(0.0)),1.0);
}
