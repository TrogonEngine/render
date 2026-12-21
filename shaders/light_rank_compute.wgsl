// A single workgroup owns the ordering. Keys compare by score and then
// by packet index, so two equally bright lights never contend for a slot.
@group(0) @binding(0) var<storage,read> candidates: array<vec4<f32>>;
@group(0) @binding(1) var<storage,read_write> retained: array<atomic<u32>>;
@group(0) @binding(2) var<storage,read_write> lighting: array<vec4<f32>>;
@group(0) @binding(3) var<storage,read_write> volumes: array<vec4<u32>>;

var<workgroup> scores: array<f32,2048>;
var<workgroup> order: array<u32,2048>;

@compute @workgroup_size(128)
fn cs_rank(@builtin(local_invocation_index) lane:u32) {
    let params = candidates[0];
    let count = u32(params.x);
    let budget = u32(params.y);
    let eye = candidates[1];
    let grid = candidates[2];
    // The three trailing words form the indirect dispatch for binning.
    // Lighting-only edits leave it at zero unless a slot changes owner.
    if lane==0u {
        atomicStore(&retained[2048],select(0u,u32(grid.z),grid.w>0.0));
        atomicStore(&retained[2049],1u);
        atomicStore(&retained[2050],1u);
    }
    if budget==0u && lane==0u {
        volumes[2]=bitcast<vec4<u32>>(vec4<f32>(0.0,0.0,0.0,params.z));
        volumes[3]=vec4<u32>(0u,0u,0u,u32(grid.x));
        volumes[4]=vec4<u32>(0u,0u,0u,u32(grid.y));
    }
    for (var i=lane;i<2048u;i+=128u) {
        var score = -1.0;
        if i<count {
            let start = 3u+9u*i;
            let power = candidates[start+6u].z;
            let offset = candidates[start].xyz-eye.xyz;
            let distance_to_eye = length(offset);
            score = power/(1.0+distance_to_eye*distance_to_eye);
            let previous=atomicLoad(&retained[i]);
            if previous>0u && previous<=u32(params.w) {score*=eye.w;}
        }
        order[i]=i;
        scores[i]=score;
    }
    workgroupBarrier();
    for (var step=2u;step<=2048u;step*=2u) {
        for (var gap=step/2u;gap>0u;gap/=2u) {
            for (var j=lane;j<1024u;j+=128u) {
                let a = j+(j/gap)*gap;
                let b = a+gap;
                let sa = scores[a];
                let sb = scores[b];
                let ia = order[a];
                let ib = order[b];
                let ahead = sa>sb || (sa==sb && ia<ib);
                if ahead != ((a&step)==0u) {
                    scores[a]=sb;
                    scores[b]=sa;
                    order[a]=ib;
                    order[b]=ia;
                }
            }
            workgroupBarrier();
        }
    }
    storageBarrier();
    for (var i=lane;i<2048u;i+=128u) {
        let index = order[i];
        let slot=select(0u,i+1u,i<budget);
        if grid.w==0.0 && atomicLoad(&retained[index])!=slot {
            atomicStore(&retained[2048],u32(grid.z));
        }
        atomicStore(&retained[index],slot);
        if i>=budget {continue;}
        let start = 3u+9u*index;
        for (var j=0u;j<4u;j++) {lighting[4u*i+j]=candidates[start+j];}
        let dst = 5u*i;
        volumes[dst]=bitcast<vec4<u32>>(candidates[start+4u]);
        volumes[dst+1u]=bitcast<vec4<u32>>(candidates[start+5u]);
        volumes[dst+2u]=bitcast<vec4<u32>>(vec4<f32>(candidates[start+6u].xy,params.yz));
        volumes[dst+3u]=vec4<u32>(vec3<u32>(candidates[start+7u].xyz),u32(grid.x));
        volumes[dst+4u]=vec4<u32>(vec3<u32>(candidates[start+8u].xyz),u32(grid.y));
    }
}
