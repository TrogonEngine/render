// Offline GPU integrator. Traverse the scene prepared for the view, with
// the same alpha tests, hit textures, light records and shadowing.
#include "rt.wgsl"
#include "spectral.wgsl"
#include "reference_glass.wgsl"
#include "pupil.wgsl"
#include "path_bsdf.wgsl"

fn ref_write(start:u32,c:vec3<f32>){
    rt_out[start]=bitcast<u32>(c.x);
    rt_out[start+1u]=bitcast<u32>(c.y);
    rt_out[start+2u]=bitcast<u32>(c.z);
}
// The upper bits of the flags say where the area light table starts.
fn path_ltc(i:u32)->u32{return rt_out[(rt_out[7]>>4u)+i];}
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
    let spectral=(rt_out[7]&1u)!=0u;
    let thin_lens=(rt_out[7]&2u)!=0u;
    // Light as the real-time picture has it: raster units and GGX lobes.
    let scene=(rt_out[7]&4u)!=0u;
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
        let rough=take_surface(mat.albedo.w)*ray_map(first,9u,2u).g;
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
        if (samples==1u || (rt_out[7]&8u)!=0u){offset=vec2<f32>(0.5);}
        var d=ref_direction((vec2<f32>(pixel)+offset)/size);
        var o=eye;
        if thin_lens {
            // Keep the focal plane stationary as the ray origin moves
            // across the pupil. Centre-ray AOVs above remain unblurred.
            let aperture=hash2(pixel,seed+4531u);
            let angle=6.2831853*aperture.x;
            var axis=vec2<f32>(cos(angle),sin(angle));
            if frame.iris.w>0.0 {
                axis=pupil((vec2<f32>(pixel)+offset)/size*frame.viewport.xy,axis,angle);
            }
            let focus=frame.focus.x;
            let plane=eye+d*(focus/max(0.00001,-(frame.view*vec4<f32>(d,0.0)).z));
            let radius=2.0*frame.focus.y*focus/(frame.viewport.y*frame.proj[1].y);
            let local=axis*radius*sqrt(aperture.y);
            let camera=transpose(mat3x3<f32>(frame.view[0].xyz,frame.view[1].xyz,frame.view[2].xyz));
            o=eye+camera*vec3<f32>(local.x,-local.y,0.0);
            d=normalize(plane-o);
        }
        var beta=vec3<f32>(1.0);
        var basis=vec3<f32>(0.0);
        var nm=0.0;
        if spectral {
            // Rotate each pixel's strata independently of the bounce RNG.
            let band=(s+rt_out[6]+pixel.x*7u+pixel.y*11u)%16u;
            // Stratify refraction inside each observer band. Sampling
            // only the centre leaves gaps in a dispersed narrow beam.
            let wavelength=400.0+20.0*f32(band);
            nm=mix(max(400.0,wavelength-10.0),min(700.0,wavelength+10.0),hash2(pixel,seed+30001u).x);
            basis=spectral_basis(band);
            beta=spectral_response(band);
        }
        // Air plus at most one new medium per bounce (limit <= 12).
        var media:array<u32,13>;
        var depth=0u;
        for(var bounce=0u;bounce<limit;bounce++){
            let sample_id=seed+7u*bounce;
            let medium=media[depth];
            let h=ref_hit(o,d,pixel,sample_id+1957u,medium);
            if(!h.hit){
                let sky=textureSampleLevel(rt_irradiance,rt_sampler,d,0,0.0).rgb;
                indirect+=beta*ref_spectrum(sky,basis)*frame.env.x;
                break;
            }
            let pos=o+d*h.t;
            var n=hit_normal(h);
            let front=dot(n,d)<0.0;
            if !front {n=-n;}
            let m=rt_instances[h.inst];
            let hit_rough=take_surface(m.albedo.w);
            let mr=ray_map(h,9u,2u);
            let metal=clamp(m.emission.w*mr.b,0.0,1.0);
            let albedo=ref_spectrum(m.albedo.rgb*surface_color(h).rgb*ray_map(h,7u,1u),basis);
            let glow=ref_spectrum(m.emission.rgb*ray_map(h,8u,16u),basis);
            let g=ref_glass(h);
            let bias=max(0.00003,0.000002*h.t);
            if medium!=0u {beta*=ref_absorption(medium,h.t,basis);}
            if g!=0u {
                let thickness=ref_value(g+2u);
                let sheet=thickness>=0.0;
                let entering=front || sheet;
                // Share dielectric event samples across a wavelength set.
                // This avoids coloured speckle on neutral reflections.
                let cycle=select(s,s/16u,spectral);
                var event=hash2(pixel,rt_out[6]+cycle*97u+7u*bounce+4u);
                if bounce==0u {
                    let count=select(samples,samples/16u,spectral);
                    let shift=hash2(pixel,rt_out[6]+2645u).x;
                    event.y=fract((f32(cycle)+event.y)/f32(count)+shift);
                }
                if !entering || event.x<ref_transmission(g,mr) {
                    var incident=ref_ior(medium,nm);
                    var target_ior=ref_ior(g,nm);
                    if !entering {
                        if depth==0u {
                            // The camera can start inside a closed volume.
                            incident=target_ior;
                            beta*=ref_absorption(g,h.t,basis);
                        }
                        target_ior=ref_ior(media[max(1u,depth)-1u],nm);
                    }
                    let eta=incident/target_ior;
                    let c=clamp(-dot(n,d),0.0,1.0);
                    let f=ref_fresnel(c,eta,sheet);
                    if bounce==0u {emissive+=beta*glow;} else {indirect+=beta*glow;}
                    if event.y<f.x {
                        d=reflected_direction(d,n);
                        o=pos+n*bias;
                    } else {
                        let transmitted=normalize(eta*d+(eta*c-f.y)*n);
                        if entering {beta*=albedo;}
                        if sheet {
                            let path=thickness/max(f.y,0.00001);
                            beta*=ref_absorption(g,path,basis);
                            o=pos+transmitted*path-n*bias;
                        } else {
                            // Radiance transport across a refractive boundary.
                            beta*=eta*eta;
                            if entering {
                                depth++;
                                media[depth]=g;
                            } else if depth>0u {depth--;}
                            d=transmitted;
                            o=pos-n*bias;
                        }
                    }
                    continue;
                }
            }
            o=pos+n*max(0.0003,0.00002*h.t);
            if scene {
                let tint=m.albedo.rgb*surface_color(h).rgb*ray_map(h,7u,1u);
                let s=path_lobes(n,-d,tint*(1.0-metal),mix(vec3<f32>(0.04),tint,metal),clamp(m.albedo.w*mr.g,0.045,1.0));
                var sum=vec3<f32>(0.0);
                let toward=path_sunward();
                let day=path_reflect(s,toward,frame.sun_color.rgb);
                let day_sum=s.diffuse*day.diffuse+day.specular;
                if any(day_sum>vec3<f32>(0.0)) {
                    let l=cone_dir(toward,frame.soft.x*0.5,hash2(pixel,sample_id+1u));
                    sum+=ref_spectrum(day_sum,basis)*cloud_visibility(pos)*ref_visibility(o,l,RT_FAR,nm,basis);
                }
                for(var k=0u;k<arrayLength(&rt_lights);k++){
                    let part=path_local(k,pos,s);
                    let c=s.diffuse*part.diffuse+part.specular;
                    if !any(c>vec3<f32>(0.0)) {continue;}
                    var open=vec3<f32>(1.0);
                    if rt_lights[k].color_shadow.w>=0.0 {
                        let beam=path_light_point(k,o,hash2(pixel,sample_id+401u+k*13u))-o;
                        let extent=length(beam);
                        if extent>0.002 {open=ref_visibility(o,beam/extent,extent-0.001,nm,basis);}
                    }
                    sum+=ref_spectrum(c,basis)*open;
                }
                if (bounce==0u){direct+=beta*sum;emissive+=beta*glow;}else{indirect+=beta*(sum+glow);}
                let next=path_bounce(s,hash2(pixel,sample_id+3u).x,hash2(pixel,sample_id+2u));
                beta*=ref_spectrum(next.weight,basis);
                d=next.dir;
                if(all(abs(beta)<vec3<f32>(0.0001))){break;}
                continue;
            }
            var light=vec3<f32>(0.0);
            if(dot(n,-frame.sun_dir.xyz)>0.0 && hit_shares(frame.light_extra.y)){
                let l=cone_dir(normalize(-frame.sun_dir.xyz),frame.soft.x*0.5,hash2(pixel,sample_id+1u));
                let vis=cloud_visibility(pos)*ref_visibility(o,l,RT_FAR,nm,basis);
                if(bounce==0u){sun+=dot(vis,vec3<f32>(0.33333333));}
                light=ref_spectrum(frame.sun_color.rgb,basis)*max(dot(n,l),0.0)*vis;
            }
            if(dot(n,-frame.moon_dir.xyz)>0.0 && any(frame.moon_color.rgb>vec3<f32>(0.0)) && hit_shares(frame.light_extra.z)){
                let l=cone_dir(-frame.moon_dir.xyz,frame.moon_color.w*0.5,hash2(pixel,sample_id+4u));
                light+=ref_spectrum(frame.moon_color.rgb,basis)*max(dot(n,l),0.0)*moon_cloud_visibility(pos)*ref_visibility(o,l,RT_FAR,nm,basis);
            }
            for(var k=0u;k<frame.ray_light_count;k++){
                var local=local_target(k,pos,n,-d);
                if !any(local>vec3<f32>(0.0)) {continue;}
                local=ref_spectrum(local,basis);
                if rt_lights[k].color_shadow.w>=0.0 {
                    let start=pos+n*0.001;
                    let beam=rt_lights[k].position_range.xyz-start;
                    let extent=length(beam);
                    if extent>0.001 {
                        local*=ref_visibility(start,beam/extent,extent-0.001,nm,basis);
                    }
                }
                light+=local;
                if(bounce==0u && k<32u && any(local>vec3<f32>(0.00001))){indices|=1u<<k;}
            }
            let lit=albedo*(1.0-metal)*light*0.318309886;
            if (bounce==0u){direct+=beta*lit;emissive+=beta*glow;}else{indirect+=beta*(lit+glow);}
            let rnd=hash2(pixel,sample_id+2u);
            if(hash2(pixel,sample_id+3u).x<metal){
                let rough=hit_rough*mr.g;
                d=cone_dir(reflected_direction(d,n),rough*rough,rnd);
                if(dot(n,d)<=0.0){break;}
            }else{d=ref_diffuse(n,rnd);}
            beta*=albedo;
            if(all(abs(beta)<vec3<f32>(0.0001))){break;}
        }
    }
    if spectral {
        direct=max(direct,vec3<f32>(0.0));
        indirect=max(indirect,vec3<f32>(0.0));
        emissive=max(emissive,vec3<f32>(0.0));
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
