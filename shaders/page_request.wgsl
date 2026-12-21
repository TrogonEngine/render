#include "frame.wgsl"
#include "page_request_compute.wgsl"
#include "hzb_test.wgsl"

// The error in metres applies at the nearest extent of the page. Zero
// means no refinement, including pages fully behind opaque geometry.
fn page_pixels(i:u32) -> f32 {
    let bound=page_bounds[i*2u];
    let error=page_bounds[i*2u+1u].x;
    if error<=0.0 {return 0.0;}
    let scale=0.5*max(frame.viewport.x*frame.proj[0].x,frame.viewport.y*frame.proj[1].y);
    var result=0.0;
    for(var j=0u;j<arrayLength(&page_models);j+=5u){
        let model=mat4x4<f32>(page_models[j],page_models[j+1u],page_models[j+2u],page_models[j+3u]);
        let params=page_models[j+4u];
        let center=model*vec4<f32>(bound.xyz,1.0);
        let radius=bound.w*params.x+params.y;
        if outside(center.xyz,radius) || occluded(center.xyz,radius) {continue;}
        let distance_to_page=max(frame.proj[3].z,-(frame.view*center).z-radius);
        result=max(result,(error*params.x+2.0*params.y)*scale/distance_to_page);
    }
    return result;
}

@compute @workgroup_size(64)
fn cs_first(@builtin(global_invocation_id) id:vec3<u32>){
    if id.x<arrayLength(&page_requests) {page_requests[id.x]=page_pixels(id.x);}
}

// Each subsequent view runs in a separate compute pass.
@compute @workgroup_size(64)
fn cs_merge(@builtin(global_invocation_id) id:vec3<u32>){
    if id.x<arrayLength(&page_requests) {page_requests[id.x]=max(page_requests[id.x],page_pixels(id.x));}
}
