# Standalone renderer build

The renderer pins published Go revisions of core, GPU and platform.
With Go 1.27.1, build directly from the module manifest without a workspace.

```sh
GOWORK=off CGO_ENABLED=0 go build -mod=readonly ./...
```

## Offline checkout

Run `bash standalone/prepare.sh` once while the required modules are
available in your Go module cache or on the network. It creates a standard
Go vendor tree when one is absent. If the checkout already includes
`vendor/`, it compares the generated tree and preserves any local edits.
No patches to dependencies are required. A prepared checkout builds offline.

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go build -mod=vendor ./...
```

## Compute coverage

Vulkan, DX12 and Metal share compute paths for automatic GI, GPU emitters,
light clustering, stream feedback and offline reference tracing. They can
also evaluate poses, deform probe triangles, cull instances and sort
transparent meshes and billboards with compute shaders. Unsupported devices keep
packet lighting and CPU clusters. Explicit GPU emitters and reference
captures report `gfx.ErrUnsupported` when the required capabilities are
missing. Reference capture needs storage readback. Native ray queries are
optional and have their own device requirements.

```sh
export GOWORK=off CGO_ENABLED=0
go test -count=1 -run '^Test(DesktopCompute.*|DesktopPageFeedback|AdaptiveDesktopInstances|AdaptiveInstanceLimits|PosePlaybackBackends|DeformationFeatureKeys|BuiltinShaderTargets|DXILTargets|ProbeShaderTargets|PhysicalAdapter|CheckAdapters)$' . ./dynamicgi ./cmd/qualify
go test -count=1 -short -timeout=30m ./...
```

The command-recording and shader translation checks run without a GPU.
Use the [native qualification suite](../cmd/qualify/README.md) on each
target for device results.
