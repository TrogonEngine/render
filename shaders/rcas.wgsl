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

// WGSL port of AMD FidelityFX FSR 1.0 RCAS. One stop of attenuation,
// with the optional local noise suppression enabled.
fn rcas(e:vec3<f32>,b:vec3<f32>,d:vec3<f32>,f:vec3<f32>,h:vec3<f32>) -> vec3<f32> {
    let lo=min(min(b,d),min(f,h));
    let hi=max(max(b,d),max(f,h));
    let eps=vec3<f32>(1e-6);
    let min_hit=min(lo,e)/max(4.0*hi,eps);
    let max_hit=(1.0-max(hi,e))/max(4.0*(1.0-lo),eps);
    let limits=max(-min_hit,-max_hit);
    let luma=vec3<f32>(0.5,1.0,0.5);
    let y=vec4<f32>(dot(b,luma),dot(d,luma),dot(f,luma),dot(h,luma));
    let mid=dot(e,luma);
    let low=min(mid,min(min(y.x,y.y),min(y.z,y.w)));
    let high=max(mid,max(max(y.x,y.y),max(y.z,y.w)));
    let noise=min(1.0,abs(dot(y,vec4<f32>(0.25))-mid)/max(high-low,1e-6));
    let lobe=clamp(max(max(limits.r,limits.g),limits.b),-0.1875,0.0)*0.5*(1.0-0.5*noise);
    return clamp((lobe*(b+d+f+h)+e)/(4.0*lobe+1.0),vec3<f32>(0.0),vec3<f32>(1.0));
}
