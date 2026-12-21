#include "types.wgsl"
struct EmitterData {
    source: vec4<f32>,       // position, age in seconds
    spread: vec4<f32>,       // half extents, lifetime
    velocity: vec4<f32>,     // velocity, restitution
    jitter: vec4<f32>,       // velocity jitter, trail time
    gravity: vec4<f32>,      // acceleration, field size
    size: vec4<f32>,
    tint: vec4<f32>,
    look: vec4<f32>,
    control: vec4<u32>,      // seed, count, flags, index count
    shading: vec4<u32>,      // particle shading, look slot, first index, reserved
    budget: vec4<f32>,       // distance, significance
    field: array<vec4<f32>, 8>,
};
@group(0) @binding(0) var<uniform> fx_frame: Frame;
@group(0) @binding(1) var fx_depth: texture_depth_2d;
@group(0) @binding(2) var<storage,read> fx_sources: array<EmitterData>;
@group(0) @binding(3) var<storage,read_write> fx_vertices: array<u32>;
@group(0) @binding(4) var<storage,read_write> fx_args: array<u32>;

// Each workgroup simulates one emitter. Reconstruct paths from the
// event clock, so scrubbing needs neither checkpoints nor host particles.
var<workgroup> fx_keys: array<vec2<f32>,256>;
var<workgroup> fx_position: array<vec4<f32>,256>;
var<workgroup> fx_axis: array<vec4<f32>,256>;
var<workgroup> fx_pixels: atomic<u32>;
var<workgroup> fx_contacts: atomic<u32>;

fn fx_rand(n:u32) -> f32 {
    var h = n ^ (n >> 16u);
    h *= 0x7feb352du;
    h ^= h >> 15u;
    h *= 0x846ca68bu;
    return f32((h ^ (h >> 16u)) >> 8u) / 8388608.0 - 1.0;
}
fn fx_random(n:u32) -> vec3<f32> {
    return vec3<f32>(fx_rand(n),fx_rand(n+1u),fx_rand(n+2u));
}
fn fx_field(i:u32, uvw:vec3<f32>) -> vec3<f32> {
    let t=clamp(uvw,vec3<f32>(0.0),vec3<f32>(1.0));
    let a=mix(fx_sources[i].field[0],fx_sources[i].field[1],t.x);
    let b=mix(fx_sources[i].field[2],fx_sources[i].field[3],t.x);
    let c=mix(fx_sources[i].field[4],fx_sources[i].field[5],t.x);
    let d=mix(fx_sources[i].field[6],fx_sources[i].field[7],t.x);
    return mix(mix(a,b,t.y),mix(c,d,t.y),t.z).xyz;
}

fn fx_path(i:u32, start:vec3<f32>, velocity:vec3<f32>, t:f32) -> vec3<f32>{
    let g=fx_sources[i].gravity;
    var accel=g.xyz;
    if (g.w>0.0) {
        let mid=start + velocity*(0.5*t) + g.xyz*(0.125*t*t);
        accel+=fx_field(i,(mid-fx_sources[i].source.xyz)/g.w + vec3<f32>(0.5));
    }
    return start + velocity*t + accel*(0.5*t*t);
}
fn fx_write(at:u32,x:f32){fx_vertices[at]=bitcast<u32>(x);}
fn fx_vec(at:u32,x:vec3<f32>){
    fx_write(at,x.x);fx_write(at+1u,x.y);fx_write(at+2u,x.z);
}

@compute @workgroup_size(256)
fn cs_effects(@builtin(local_invocation_index) lane:u32,@builtin(workgroup_id) group:vec3<u32>){
    let i=group.x;
    let control=fx_sources[i].control;
    let source=fx_sources[i].source;
    let budget=fx_sources[i].budget;
    let life=fx_sources[i].spread.w;
    let flags=control.z;
    let ribbon=(flags&4u)!=0u;
    let burst=(flags&1u)!=0u;
    let seed=control.x+select(lane*7u,0u,ribbon);
    let initial=source.xyz + fx_sources[i].spread.xyz*fx_random(seed+1u);
    let velocity=fx_sources[i].velocity.xyz + fx_sources[i].jitter.xyz*fx_random(seed+4u);
    var ratio=budget.y;
    if (budget.x>0.0) {
        ratio*=clamp(2.0-2.0*distance(source.xyz,fx_frame.camera_pos.xyz)/budget.x,0.0,1.0);
    }
    let count=u32(ceil(ratio*f32(control.y)));
    let dt=life/f32(max(count,1u));
    var age=source.w;
    if (!burst) { age=fract(source.w/life + 0.5*fx_rand(seed)+0.5)*life; }
    if (ribbon) { age=dt*f32(lane+1u); }
    if (lane==0u){atomicStore(&fx_pixels,0u);atomicStore(&fx_contacts,0u);}
    workgroupBarrier();
    var key=vec2<f32>(1e30,f32(lane));
    if (lane<count && source.w>=0.0 && (!burst || source.w<life)){
        var pos=fx_path(i,initial,velocity,age);
        let trail=select(fx_sources[i].jitter.w,dt,ribbon);
        var axis=vec3<f32>(0.0);
        if (trail>0.0){
            axis=pos-fx_path(i,initial,velocity,max(0.0,age-trail));
            pos-=axis*0.5;
        }
        var clip=fx_frame.view_proj*vec4<f32>(pos,1.0);
        if ((flags&2u)!=0u && clip.w>0.0 && all(abs(clip.xy)<vec2<f32>(clip.w))) {
            let xy=clip.xy/clip.w;
            let pixel=vec2<i32>((xy*vec2<f32>(0.5,-0.5)+vec2<f32>(0.5))*fx_frame.viewport.xy);
            let depth=textureLoad(fx_depth,pixel,0);
            let old=fx_frame.view_proj*vec4<f32>(initial,1.0);
            if(depth>clip.z/clip.w && old.w>0.0 && old.z/old.w>=depth){
                let hit=fx_frame.inv_view_proj*vec4<f32>(xy,depth,1.0);
                let plane=hit.xyz/hit.w;
                let normal=normalize(fx_frame.camera_pos.xyz-plane);
                pos+=normal*(0.005+max(0.0,dot(plane-pos,normal))*(1.0+fx_sources[i].velocity.w));
                clip=fx_frame.view_proj*vec4<f32>(pos,1.0);
                atomicAdd(&fx_contacts,1u);
            }
        }
        var size=mix(fx_sources[i].size.xy,fx_sources[i].size.zw,age/life);
        if (trail>0.0){size.y=0.5*length(axis);}
        let extent=length(size)*abs(vec2<f32>(fx_frame.proj[0].x,fx_frame.proj[1].y));
        if (clip.w>0.0 && clip.z>=0.0 && clip.z<=clip.w && all(abs(clip.xy)<=vec2<f32>(clip.w)+extent)){
            key.x=(fx_frame.view*vec4<f32>(pos,1.0)).z;
            fx_position[lane]=vec4<f32>(pos,age);
            fx_axis[lane]=vec4<f32>(axis,fx_rand(seed)*0.5+0.5);
            let pixel_size=min(fx_frame.viewport.xy,size*abs(vec2<f32>(fx_frame.proj[0].x,fx_frame.proj[1].y))*fx_frame.viewport.xy/clip.w);
            atomicAdd(&fx_pixels,u32(min(pixel_size.x*pixel_size.y,16777215.0)));
        }
    }
    fx_keys[lane]=key;
    workgroupBarrier();
    // Each compare-exchange has one writer for both elements.
    for(var width=2u;width<=256u;width*=2u){
        for(var stride=width/2u;stride>0u;stride/=2u){
            let other=lane^stride;
            if(lane<other){
                let a=fx_keys[lane];let b=fx_keys[other];
                let less=b.x<a.x || (b.x==a.x && b.y<a.y);
                if(less==((lane&width)==0u)){fx_keys[lane]=b;fx_keys[other]=a;}
            }
            workgroupBarrier();
        }
    }
    let sorted=fx_keys[lane];
    let args=i*8u;
    if(lane==0u){
        var visible=0u;
        for(var j=0u;j<256u;j++){if(fx_keys[j].x>=1e30){break;} visible++;}
        fx_args[args]=select(6u,control.w,control.w!=0u);
        fx_args[args+1u]=visible;
        fx_args[args+2u]=fx_sources[i].shading.z;
        fx_args[args+3u]=0u;
        fx_args[args+4u]=0u;
        fx_args[args+5u]=atomicLoad(&fx_pixels);
        fx_args[args+6u]=atomicLoad(&fx_contacts);
        fx_args[args+7u]=count;
    }
    if(sorted.x>=1e30){return;}
    let index=u32(sorted.y);
    let point=fx_position[index];
    let tangent=fx_axis[index];
    let u=point.w/life;
    let at=(i*256u+lane)*25u;
    let tint=fx_sources[i].tint;
    let size=mix(fx_sources[i].size.xy,fx_sources[i].size.zw,u);
    var opacity=tint.w*(1.0-u);
    if (ribbon){opacity=tint.w;}
    if (control.w!=0u){
        for(var j=0u;j<25u;j++){fx_vertices[at+j]=0u;}
        fx_write(at,size.x);fx_write(at+5u,size.y);fx_write(at+10u,size.x);
        fx_vec(at+12u,point.xyz);fx_write(at+15u,1.0);
        fx_vec(at+16u,tint.xyz);fx_write(at+19u,opacity);
    }else{
        fx_vec(at,point.xyz);
        fx_write(at+3u,size.x);
        let length_axis=length(tangent.xyz);
        fx_write(at+4u,select(size.y,length_axis*0.5,length_axis>1e-6));
        fx_vec(at+5u,tint.xyz);fx_write(at+8u,opacity);
        fx_vec(at+9u,vec3<f32>(0.0));fx_vec(at+12u,tangent.xyz/max(length_axis,1e-6));
        let params=fx_sources[i].look;
        fx_vec(at+15u,params.xyz);fx_write(at+18u,params.w);
        fx_write(at+19u,u);fx_write(at+20u,point.w);fx_write(at+21u,tangent.w);
        fx_write(at+22u,0.0);
        fx_vertices[at+23u]=fx_sources[i].shading.x;
        fx_vertices[at+24u]=fx_sources[i].shading.y;
    }
}
