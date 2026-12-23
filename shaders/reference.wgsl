// Offline GPU integrator. Traverse the scene prepared for the view, with
// the same alpha tests, hit textures, light records and shadowing.
#include "rt.wgsl"

fn ref_write(start:u32,c:vec3<f32>){
    rt_out[start]=bitcast<u32>(c.x);
    rt_out[start+1u]=bitcast<u32>(c.y);
    rt_out[start+2u]=bitcast<u32>(c.z);
}
fn ref_direction(uv:vec2<f32>)->vec3<f32>{
    let clip=vec4<f32>(uv*vec2<f32>(2.0,-2.0)+vec2<f32>(-1.0,1.0),1.0,1.0);
    let p=frame.inv_view_proj*clip;
    return normalize(p.xyz/p.w-frame.camera_pos.xyz);
}
fn ref_diffuse(n:vec3<f32>,sample_uv:vec2<f32>)->vec3<f32>{
    let angle=6.2831853*sample_uv.x;
    let tangent=normalize(cross(n,select(vec3<f32>(0.0,1.0,0.0),vec3<f32>(1.0,0.0,0.0),abs(n.y)>0.95)));
    return sqrt(sample_uv.y)*(cos(angle)*tangent+sin(angle)*cross(n,tangent))+sqrt(1.0-sample_uv.y)*n;
}
@compute @workgroup_size(8,8)
fn cs_reference(@builtin(global_invocation_id) id:vec3<u32>){
    let width=rt_out[0];
    let height=rt_out[1];
    let samples=rt_out[2];
    let limit=rt_out[3];
    let pixel=id.xy+vec2<u32>(0u,rt_out[4]);
    if (id.x>=width || id.y>=rt_out[5] || pixel.y>=height){return;}
    let at=8u+(id.y*width+id.x)*31u;
    let size=vec2<f32>(f32(width),f32(height));
    let center=ref_direction((vec2<f32>(pixel)+0.5)/size);
    let eye=frame.camera_pos.xyz;
    let first=primary_hit(eye,center,RT_FAR);
    var direct=vec3<f32>(0.0);
    var indirect=direct;
    var emissive=direct;
    var indices=0u;
    var sun=0.0;
    var layers=0u;
    var reflection=0u;
    var origin=eye;
    for(var z=0u;z<24u;z++){
        let h=raw_trace(origin,center,RT_FAR,false);
        if (!h.hit){break;}
        if(hit_coverage(h).x>0.0){layers++;}
        origin+=center*past_hit(h.t);
    }
    if (first.hit){
        let p=eye+center*first.t;
        var n=hit_normal(first);
        if(dot(n,center)>0.0){n=-n;}
        let mat=rt_instances[first.inst];
        // Primitive index is relative to this pose, independent of BVH placement.
        rt_out[at+28u]=first.tri-mat.offsets.y;
        rt_out[at+29u]=bitcast<u32>(first.uv.x);
        rt_out[at+30u]=bitcast<u32>(first.uv.y);
        let base=mat.albedo.rgb*surface_color(first).rgb*ray_map(first,7u,1u);
        let rough=mat.albedo.w*ray_map(first,9u,2u).g;
        ref_write(at+9u,n);
        ref_write(at+12u,base);
        ref_write(at+15u,p);
        rt_out[at+18u]=bitcast<u32>(-(frame.view*vec4<f32>(p,1.0)).z);
        rt_out[at+19u]=first.inst+1u;
        rt_out[at+20u]=bitcast<u32>(rough);
        ref_write(at+24u,reflected_ambient(p,n));
        if(rough<0.5){
            let d=reflected_direction(center,n);
            let next=primary_hit(p+n*0.001,d,RT_FAR);
            reflection=select(1u,2u,next.hit);
            if(next.hit && ray_history_uv(p+n*0.001+d*next.t).z>0.0){reflection=3u;}
        }
    }else{
        for(var j=9u;j<=20u;j++){rt_out[at+j]=0u;}
        ref_write(at+24u,vec3<f32>(0.0));
    }
    for(var s=0u;s<samples;s++){
        let seed=rt_out[6]+s*97u;
        var offset=hash2(pixel,seed);
        if (samples==1u){offset=vec2<f32>(0.5);}
        var d=ref_direction((vec2<f32>(pixel)+offset)/size);
        var o=eye;
        var beta=vec3<f32>(1.0);
        for(var bounce=0u;bounce<limit;bounce++){
            let h=primary_hit(o,d,RT_FAR);
            if(!h.hit){
                indirect+=beta*textureSampleLevel(rt_irradiance,rt_sampler,d,0,0.0).rgb*frame.env.x;
                break;
            }
            let pos=o+d*h.t;
            var n=hit_normal(h);
            if(dot(n,d)>0.0){n=-n;}
            let m=rt_instances[h.inst];
            let mr=ray_map(h,9u,2u);
            let metal=clamp(m.emission.w*mr.b,0.0,1.0);
            let albedo=m.albedo.rgb*surface_color(h).rgb*ray_map(h,7u,1u);
            let glow=m.emission.rgb*ray_map(h,8u,16u);
            let sample_id=seed+7u*bounce;
            o=pos+n*max(0.0003,0.00002*h.t);
            var light=vec3<f32>(0.0);
            if(dot(n,-frame.sun_dir.xyz)>0.0){
                let l=cone_dir(normalize(-frame.sun_dir.xyz),frame.soft.x*0.5,hash2(pixel,sample_id+1u));
                let vis=cloud_visibility(pos)*visibility(o,l,RT_FAR,false);
                if(bounce==0u){sun+=vis;}
                light=frame.sun_color.rgb*max(dot(n,l),0.0)*vis;
            }
            for(var k=0u;k<frame.ray_light_count;k++){
                let local=reflected_local(k,pos,n,-d);
                light+=local;
                if(bounce==0u && k<32u && any(local>vec3<f32>(0.00001))){indices|=1u<<k;}
            }
            let lit=albedo*(1.0-metal)*light*0.318309886;
            if (bounce==0u){direct+=lit;emissive+=glow;}else{indirect+=beta*(lit+glow);}
            let rnd=hash2(pixel,sample_id+2u);
            if(hash2(pixel,sample_id+3u).x<metal){
                let rough=m.albedo.w*mr.g;
                d=cone_dir(reflected_direction(d,n),rough*rough,rnd);
                if(dot(n,d)<=0.0){break;}
            }else{d=ref_diffuse(n,rnd);}
            beta*=albedo;
            if(all(beta<vec3<f32>(0.0001))){break;}
        }
    }
    let inv=1.0/f32(samples);
    ref_write(at,direct*inv);
    ref_write(at+3u,indirect*inv);
    ref_write(at+6u,emissive*inv);
    rt_out[at+21u]=bitcast<u32>(sun*inv);
    rt_out[at+22u]=indices;
    rt_out[at+23u]=layers;
    rt_out[at+27u]=reflection;
}
