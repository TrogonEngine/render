// FidelityFX Super Resolution Sample
//
// Copyright (c) 2021 Advanced Micro Devices, Inc. All rights reserved.
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files(the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and / or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions :
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

// WGSL port of AMD FidelityFX FSR 1.0 EASU. Individual loads keep all
// twelve taps inside the drawn portion of a padded render target.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"

@vertex fn vs_main(@builtin(vertex_index) i:u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

fn easu_pixel(p:vec2<i32>) -> vec4<f32> {
    let q=clamp(p,vec2<i32>(0),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
    let c=textureLoad(hdr,q,0).rgb;
    return vec4<f32>(c,dot(c,vec3<f32>(0.5,1.0,0.5)));
}

fn easu_gradient(a:f32,b:f32,c:f32,d:f32,e:f32) -> vec3<f32> {
    let left=vec2<f32>(b,a);
    let right=vec2<f32>(d,e);
    let g=right-left;
    let span=max(abs(right-c),abs(left-c));
    let strength=min(abs(g)/max(span,vec2<f32>(1e-6)),vec2<f32>(1.0));
    return vec3<f32>(g,dot(strength,strength));
}

fn easu_weight(delta:vec2<f32>,dir:vec2<f32>,scale:vec2<f32>,lob:f32) -> f32 {
    let v=scale*vec2<f32>(dot(delta,dir),dot(delta,vec2<f32>(-dir.y,dir.x)));
    let d=min(dot(v,v),1.0/lob);
    let a=lob*d-1.0;
    let b=0.4*d-1.0;
    return a*a*(1.5625*b*b-0.5625);
}

@fragment fn fs_main(@builtin(position) pos:vec4<f32>) -> @location(0) vec4<f32> {
    let sample_pos=pos.xy*frame.output_size.zw*frame.viewport.xy-0.5;
    let origin=vec2<i32>(floor(sample_pos));
    let f=fract(sample_pos);
    // Surround the closest four texels with their horizontal and vertical neighbours.
    //   0 1
    // 2 3 4 5
    // 6 7 8 9
    //  10 11
    var pixels:array<vec4<f32>,12>;
    var offsets:array<vec2<i32>,12>;
    for(var i=0;i<12;i=i+1) {
        let j=select(i+2,i+1,i<2);
        let q=select(j,j+1,i>=10);
        offsets[i]=vec2<i32>(q%4-1,q/4-1);
        pixels[i]=easu_pixel(origin+offsets[i]);
    }
    let a=easu_gradient(pixels[0].w,pixels[2].w,pixels[3].w,pixels[4].w,pixels[7].w);
    let b=easu_gradient(pixels[1].w,pixels[3].w,pixels[4].w,pixels[5].w,pixels[8].w);
    let c=easu_gradient(pixels[3].w,pixels[6].w,pixels[7].w,pixels[8].w,pixels[10].w);
    let d=easu_gradient(pixels[4].w,pixels[7].w,pixels[8].w,pixels[9].w,pixels[11].w);
    let g=mix(mix(a,b,f.x),mix(c,d,f.x),f.y);
    var dir=vec2<f32>(1.0,0.0);
    if dot(g.xy,g.xy)>0.000030517578125 {dir=normalize(g.xy);}
    let strength=0.25*g.z*g.z;
    let stretch=1.0/max(abs(dir.x),abs(dir.y));
    let scale=vec2<f32>(1.0+(stretch-1.0)*strength,1.0-0.5*strength);
    let lob=0.5-0.29*strength;
    var accum=vec4<f32>(0.0);
    for(var i=0;i<12;i=i+1) {
        let w=easu_weight(vec2<f32>(offsets[i])-f,dir,scale,lob);
        accum+=vec4<f32>(pixels[i].rgb,1.0)*w;
    }
    let lo=min(min(pixels[3],pixels[4]),min(pixels[7],pixels[8]));
    let hi=max(max(pixels[3],pixels[4]),max(pixels[7],pixels[8]));
    let color=clamp(accum.rgb/max(accum.a,1e-6),lo.rgb,hi.rgb);
    let linear=color*color;
    return vec4<f32>(linear,sqrt(dot(linear,vec3<f32>(0.2126,0.7152,0.0722))));
}
