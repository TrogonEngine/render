// Bind group 1 of the ray-tracing resolve passes: the trace's results.
@group(1) @binding(0) var<storage, read> rt_result: array<u32>;
// The view's depth, to filter the results without crossing edges.
@group(1) @binding(1) var rt_resolve_depth: texture_depth_2d;
