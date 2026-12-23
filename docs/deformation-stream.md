# Custom vertex motion

Use a deformation stream to move one mesh in object space and share its
updated positions with raster draws, shadow maps, automatic GI and rays.
For example, this effect raises a patch of terrain in proportion to local
height. Pass the resulting mesh handle to every instance of the patch.

```go
effect := render.Deformation{
    MaxDisplacement: 2,
    Vertex: func(i uint32, p, n mgl32.Vec3, c mgl32.Vec4) (mgl32.Vec3, mgl32.Vec3) {
        p[1] += c[0] * min(1, max(0, p[1]))
        return p, n
    },
    WGSL: `
fn deform_vertex(i: u32, p: vec3<f32>, n: vec3<f32>, c: vec4<f32>) -> DeformedVertex {
    let rise = c.x * clamp(p.y, 0.0, 1.0);
    return DeformedVertex(p + vec3<f32>(0.0, rise, 0.0), n);
}
`,
}
stream, err := renderer.NewDeformationStream(restMesh, effect)
if err != nil {
    return err
}
defer stream.Close()

instance.Mesh = stream.Mesh()

// On the render thread, before rendering a changed frame.
if err := stream.Update(revision, mgl32.Vec4{rise}); err != nil {
    return err
}
```

Keep the stream alive until the last frame using it. The source mesh can
be recycled immediately after construction. All instances use the same
local deformation. Use separate streams for independently moving copies.
The renderer applies instance transforms and any built-in wind afterward.
Apply displacement only in the stream so the material does not move the
same vertices a second time.

## Input contract

Use a rigid triangle mesh with fixed topology. Both vertex formats and
multiple submeshes are supported. UVs and tangents are preserved. Supply
an updated normal in both implementations when the effect tilts the
surface. Skins, morph targets, meshlets and LODs use other renderer paths.

Both functions receive the original position and normal, the zero-based
vertex index and four finite controls. The Go function must be pure. It
may run later than the GPU program, including after a device fallback.
The renderer expands culling bounds by the maximum displacement. Vertices
outside that bound or with invalid normals keep their original pose.

## Cost and fallback

On Vulkan, DirectX 12 and Metal, a changed revision or control value
uploads 32 bytes and dispatches one compute pass on capable devices.
Each group covers 64 vertices. The rest and output buffers each need
48 bytes per vertex and must fit in separate storage bindings. A third
binding supplies the controls as a uniform. Repeating both values leaves
the mesh, view and ray caches alone. Failed submissions leave the previous
publication in place so the same update can be retried.

`stream.GPU()` reports the selected path. Omit WGSL for a CPU-only effect.
If the workgroups, dispatch count or bindings exceed the device limits,
the renderer runs the Go function and uploads the result. The mesh must
still fit in a vertex buffer.

Automatic GI can consume the output buffer directly. Its triangle pass
needs seven storage bindings and a 160-byte wind uniform in the same
group. If that pass or the GPU tree builder is unavailable, automatic GI
can use host geometry while the GPU still updates the raster mesh and
traces probes. Portable rays and host GI share a lazy evaluation of the
Go function once per revision. Rendering requires no vertex readback.
Native ray queries remain a separate Vulkan feature.

## Checking a backend

Run the cases for the backend available on the host. For example, on
macOS use

```sh
GOD3_GFX_BACKEND=metal go test -count=1 -v -run '^TestMetal(DeformationStream|DeformStreams|WindDeformation)$' . ./dynamicgi
```

For Windows select `dx12` and `TestDX12`. For Linux select `vulkan` and
`TestVulkan`. The tests report the selected adapter. They compare the
vertex and triangle buffers with the Go implementations and read back
probe lighting as an emissive cube moves around a fixed probe.
