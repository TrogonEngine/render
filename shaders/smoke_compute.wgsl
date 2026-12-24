// Two vec4s per voxel: velocity (metres/s) and density, followed by
// temperature, divergence and pressure. Zero-valued ghost cells vent
// the domain. Each dispatch reads only the preceding pass.
struct SmokeParams {
    grid: vec4<u32>, // side, source count
    step_wind: vec4<f32>, // seconds, wind velocity
    scale: vec4<f32>, // inverse cell size
    source: array<vec4<f32>,8>, // cell-space centre and inverse radius
    rates: array<vec4<f32>,8>, // smoke, heat, updraft
};
@group(0) @binding(0) var<uniform> smoke_params: SmokeParams;
@group(0) @binding(1) var<storage,read> smoke_src: array<vec4<f32>>;
@group(0) @binding(2) var<storage,read_write> smoke_dst: array<vec4<f32>>;

fn voxel(i:u32,n:u32) -> vec3<u32> {
    return vec3<u32>(i%n,(i/n)%n,i/(n*n));
}
fn boundary(p:vec3<u32>,n:u32) -> bool {
    return any(p==vec3<u32>(0u)) || any(p>=vec3<u32>(n-1u));
}

@compute @workgroup_size(64)
fn cs_smoke_clear(@builtin(global_invocation_id) id:vec3<u32>){
    let n=smoke_params.grid.x;
    if id.x>=n*n*n {return;}
    smoke_dst[2u*id.x]=vec4<f32>(0.0);
    smoke_dst[2u*id.x+1u]=vec4<f32>(0.0);
}

@compute @workgroup_size(64)
fn cs_advect(@builtin(global_invocation_id) id:vec3<u32>){
    let n=smoke_params.grid.x;
    if id.x>=n*n*n {return;}
    let k=id.x*2u;
    let xyz=voxel(id.x,n);
    if boundary(xyz,n) {
        smoke_dst[k]=vec4<f32>(0.0);
        smoke_dst[k+1u]=vec4<f32>(0.0);
        return;
    }
    let dt=smoke_params.step_wind.x;
    let p=vec3<f32>(xyz);
    let q=clamp(p-smoke_src[k].xyz*(dt*smoke_params.scale.x),vec3<f32>(0.0),vec3<f32>(f32(n-1u)));
    let base=min(vec3<u32>(q),vec3<u32>(n-2u));
    let f=q-vec3<f32>(base);
    var field=vec4<f32>(0.0);
    var heat=0.0;
    for(var i=0u;i<8u;i++){
        let offset=vec3<u32>(i&1u,(i>>1u)&1u,i>>2u);
        let a=select(1.0-f,f,offset==vec3<u32>(1u));
        let weight=a.x*a.y*a.z;
        let v=base+offset;
        let j=2u*(v.x+n*(v.y+n*v.z));
        field+=smoke_src[j]*weight;
        heat+=smoke_src[j+1u].x*weight;
    }
    var velocity=mix(field.xyz,smoke_params.step_wind.yzw,1.0-exp(-dt*1.4));
    var smoke=field.w*exp(-dt*0.65);
    heat*=exp(-dt*2.2);
    for(var i=0u;i<smoke_params.grid.y;i++){
        let s=smoke_params.source[i];
        let d=(p-s.xyz)*s.w;
        let rate=smoke_params.rates[i].xyz*(dt*(1.0-smoothstep(0.0,1.0,dot(d,d))));
        smoke+=rate.x;
        heat+=rate.y;
        velocity.y+=rate.z;
    }
    heat=min(heat,8.0);
    smoke=min(smoke,12.0);
    velocity.y+=dt*(5.0*heat+0.35*smoke);
    smoke_dst[k]=vec4<f32>(clamp(velocity,vec3<f32>(-30.0),vec3<f32>(30.0)),smoke);
    smoke_dst[k+1u]=vec4<f32>(heat,0.0,0.0,0.0);
}

// Backward divergence and forward gradient form a six-neighbour
// Laplacian. Pressure is scaled by the cell width and time step.
@compute @workgroup_size(64)
fn cs_divergence(@builtin(global_invocation_id) id:vec3<u32>){
    let n=smoke_params.grid.x;
    if id.x>=n*n*n {return;}
    let k=id.x*2u;
    let v=smoke_src[k];
    var div=0.0;
    if !boundary(voxel(id.x,n),n) {
        div=v.x-smoke_src[k-2u].x+v.y-smoke_src[k-2u*n].y+v.z-smoke_src[k-2u*n*n].z;
    }
    smoke_dst[k]=v;
    smoke_dst[k+1u]=vec4<f32>(smoke_src[k+1u].x,div,0.0,0.0);
}

@compute @workgroup_size(64)
fn cs_pressure(@builtin(global_invocation_id) id:vec3<u32>){
    let n=smoke_params.grid.x;
    if id.x>=n*n*n {return;}
    let k=id.x*2u+1u;
    var state=smoke_src[k];
    if !boundary(voxel(id.x,n),n) {
        let x=smoke_src[k-2u].z+smoke_src[k+2u].z;
        let y=smoke_src[k-2u*n].z+smoke_src[k+2u*n].z;
        let z=smoke_src[k-2u*n*n].z+smoke_src[k+2u*n*n].z;
        state.z=(x+y+z-state.y)/6.0;
    }
    smoke_dst[k-1u]=smoke_src[k-1u];
    smoke_dst[k]=state;
}

@compute @workgroup_size(64)
fn cs_project(@builtin(global_invocation_id) id:vec3<u32>){
    let n=smoke_params.grid.x;
    if id.x>=n*n*n {return;}
    let k=id.x*2u+1u;
    let state=smoke_src[k];
    var v=smoke_src[k-1u];
    if !boundary(voxel(id.x,n),n) {
        let grad=vec3<f32>(smoke_src[k+2u].z,smoke_src[k+2u*n].z,smoke_src[k+2u*n*n].z)-state.z;
        v=vec4<f32>(v.xyz-grad,v.w);
    }
    smoke_dst[k-1u]=v;
    smoke_dst[k]=state;
}
