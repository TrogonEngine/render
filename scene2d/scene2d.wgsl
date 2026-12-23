// 2D overlay quads (trogon.scene2d): one instance per quad, a clip-space
// rectangle (left, top, right, bottom), an sRGB colour, the rectangle in
// pixels and its relief. Feature key: LINEAR_OUT decodes the colour for
// outputs that encode sRGB themselves. light2d.wgsl comes before this file.

@group(1) @binding(0) var sprite: texture_2d<f32>;
@group(1) @binding(1) var sprite_sampler: sampler;
@group(2) @binding(0) var normals: texture_2d<f32>;
@group(2) @binding(1) var normal_sampler: sampler;
struct QuadOut {
    @location(3) uv: vec2<f32>,
    @location(4) @interpolate(flat) spin: vec4<f32>,
    @location(5) @interpolate(flat) tile: vec4<f32>,
    @builtin(position) clip: vec4<f32>,
    @location(0) color: vec4<f32>,
    @location(1) @interpolate(flat) pixels: vec4<f32>,
    @location(2) @interpolate(flat) relief: vec4<f32>, // light, bevel, height, shine
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) rect: vec4<f32>,
           @location(1) color: vec4<f32>, @location(2) pixels: vec4<f32>,
           @location(3) relief: vec4<f32>,@location(4) tile:vec4<f32>, @location(5) spin:vec4<f32>) -> QuadOut {
    var p = rect.xy;
    if (i == 1u || i == 4u || i == 5u) { p.x = rect.z; }
    if (i == 2u || i == 3u || i == 5u) { p.y = rect.w; }
    var out: QuadOut;
    out.uv=(p-rect.xy)/(rect.zw-rect.xy);
    out.tile=tile;
    out.spin=spin;
    let center=(rect.xy+rect.zw)*0.5;
    let v=(p-center)*vec2<f32>(spin.z,1.0);
    out.clip=vec4<f32>(center+vec2<f32>((v.x*spin.x+v.y*spin.y)/spin.z,v.y*spin.x-v.x*spin.y),0.0,1.0);
    out.color = color;
    out.pixels = pixels;
    out.relief = relief;
    return out;
}

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
    let inset=min(in.tile.zw*0.5,vec2<f32>(0.5)/vec2<f32>(textureDimensions(sprite)));
    let uv=in.tile.xy+clamp(in.tile.zw*in.uv,inset,in.tile.zw-inset);
    let texel=textureSampleLevel(sprite,sprite_sampler,uv,0.0);
    let map=textureSampleLevel(normals,normal_sampler,uv,0.0);
    var rgb=l2_linear(in.color.rgb)*texel.rgb;
    let alpha=in.color.a*texel.a;
    if (in.relief.x > 0.0) {
        let p=in.clip.xy;
        let size=in.pixels.zw-in.pixels.xy;
        let bevel=max(in.relief.y,1e-3);
        let a=clamp(1.0-in.uv*size/bevel,vec2<f32>(0.0),vec2<f32>(1.0));
        let b=clamp(1.0-(1.0-in.uv)*size/bevel,vec2<f32>(0.0),vec2<f32>(1.0));
        let rot=mat2x2<f32>(in.spin.xy,vec2<f32>(-in.spin.y,in.spin.x));
        let ns=select(vec3<f32>(b-a,1.0),map.xyz*2.0-1.0,in.spin.w>0.5);
        let n=normalize(vec3<f32>(rot*ns.xy,ns.z));
        let off=select(vec2<f32>(0.0),vec2<f32>(0.5),b>vec2<f32>(0.0))-select(vec2<f32>(0.0),vec2<f32>(0.5),a>vec2<f32>(0.0))+(b-a)*bevel;
        let light=l2_lit(vec3<f32>(p+rot*off,in.relief.z),n,0.0,in.relief.w);
        rgb=rgb*mix(vec3<f32>(1.0),light.rgb,in.relief.x)+vec3<f32>(light.w);
    }
    let grade=lighting.grade;
    rgb*=exp2(grade.x);
    rgb=mix(vec3<f32>(dot(rgb,vec3<f32>(0.2126,0.7152,0.0722))),rgb,1.0+grade.z);
    rgb=max(vec3<f32>(0.0),(rgb-0.5)*(1.0+grade.y)+0.5);
    if in.relief.x>0.0 {return vec4<f32>(l2_shown(rgb),alpha);}
#ifdef LINEAR_OUT
    return vec4<f32>(rgb,alpha);
#else
    let shown=select(1.055*pow(rgb,vec3<f32>(1.0/2.4))-0.055,rgb*12.92,rgb<=vec3<f32>(0.0031308));
    return vec4<f32>(shown,alpha);
#endif
}
