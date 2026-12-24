fn smoke_sample(q:vec3<f32>,n:u32) -> vec2<f32> {
    let p=clamp(q,vec3<f32>(0.0),vec3<f32>(f32(n-1u)));
    let base=min(vec3<u32>(p),vec3<u32>(n-2u));
    let f=p-vec3<f32>(base);
    var result=vec2<f32>(0.0);
    for(var i=0u;i<8u;i++){
        let offset=vec3<u32>(i&1u,(i>>1u)&1u,i>>2u);
        let v=base+offset;
        let a=select(1.0-f,f,offset==vec3<u32>(1u));
        let j=2u*(v.x+n*(v.y+n*v.z));
        result+=vec2<f32>(smoke_volume[j].w,smoke_volume[j+1u].x)*(a.x*a.y*a.z);
    }
    return result;
}

// Front-to-back integration clipped against both the simulation box
// and the nearest opaque fragment, including a camera inside the box.
fn smoke_ray(uv:vec2<f32>) -> vec4<f32> {
    let box=frame.smoke_box;
    let clear=vec4<f32>(0.0,0.0,0.0,1.0);
    let clip=lens_clip(uv,max(lens_depth(uv),1e-7));
    let end=frame.inv_view_proj*clip;
    let origin=frame.camera_pos.xyz;
    let delta=end.xyz/max(end.w,1e-8)-origin;
    let dir=normalize(delta);
    let inv=1.0/select(dir,vec3<f32>(1e-7),abs(dir)<vec3<f32>(1e-7));
    let lo=(box.xyz-origin)*inv;
    let hi=(box.xyz+box.w-origin)*inv;
    let a=min(lo,hi);
    let b=max(lo,hi);
    let start=max(0.0,max(a.x,max(a.y,a.z)));
    let stop=min(length(delta),min(b.x,min(b.y,b.z)));
    if stop<=start {return clear;}
    let n=frame.smoke_side;
    let scale=f32(n-1u)/box.w;
    let steps=min(96.0,ceil((stop-start)*scale*1.5));
    let stride=(stop-start)/steps;
    var thru=1.0;
    var color=vec3<f32>(0.0);
    for(var j=0;j<i32(steps);j++){
        let p=origin+dir*(start+(f32(j)+0.5)*stride);
        let s=smoke_sample((p-box.xyz)*scale,n);
        let extinction=s.x*2.4+s.y*0.65;
        let through=exp(-stride*extinction);
        let flame=vec3<f32>(1.0,0.12+0.55*smoothstep(0.2,2.0,s.y),0.02+0.35*smoothstep(1.0,3.0,s.y));
        let emit=flame*s.y*s.y*3.0;
        let scatter=s.x*(vec3<f32>(0.09)+frame.sun_color.rgb*0.07);
        color+=thru*(1.0-through)*(emit+scatter)/max(0.0001,extinction);
        thru*=through;
        if thru<0.005 {break;}
    }
    return vec4<f32>(color,thru);
}
