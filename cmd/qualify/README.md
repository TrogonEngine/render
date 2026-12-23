# Native graphics checks

Run `go run ./cmd/qualify` from the renderer checkout, or use a matching
offline bundle below. Use a physical GPU with its native driver. The suite
selects Vulkan on Linux, DirectX 12 on Windows and Metal on macOS.

The suite compares WGSL and translated SPIR-V output, checks bit counts
and captures frame timings. It also exercises automatic GI and reads back
probe history, particle simulation and indirect draws, light masks and
ranked lights, and a deterministic multi-bounce reference image.
The cluster test compares pixels across CPU and GPU binning for a 90°
spot half-angle and checks that changing the inner angle changes the image.
The textured GI check compares GPU coefficients against the CPU after
texture reloads, changes in transparency and UV wrapping across both axes.

Streaming checks read back the color atlas, detail atlas and page table
after partial writes. They also exercise depth feedback for geometry and
virtual materials, animated submesh partitioning and page instances.
A skinned mesh with a morph target moves between near and distant views.
A second test reads back the viewport edge when a combined pose brings
a strip of an otherwise hidden texture into view.

The suite also checks GI visibility, refraction with and
without 4× MSAA, transparent shadows and motion, ocean reflections,
animated graph decals, 2D lights and offline animation motion vectors.
Additional pixel checks cover the ninth shadowed fog light, a rough metal
reflector, two frosted panes, skin diffusion, iris depth, strand highlights,
and separate motion and depth histories for up to four transparent layers
over an opaque object. The overflow tests check how the rear layer handles
extra geometry and interleaved particles. The probe tests include indirect
sky lighting and a thin off-axis wall.

Each of the seven executables must report the same physical adapter.
On devices with timestamp queries the suite checks that adaptive
resolution accounts for probe time. Otherwise it checks that automatic
scaling stays disabled. Missing tests, skips, software adapters and
known virtual drivers fail qualification.

## Offline bundles

Use Go 1.27.1, Bash and zip. The [standalone checkout](../../standalone/README.md)
can be prepared with `bash standalone/prepare.sh` before disconnecting.

```sh
export GOWORK=off GOPROXY=off
bash cmd/qualify/bundle.sh linux /tmp/trogon-checks
bash cmd/qualify/bundle.sh windows /tmp/trogon-checks
bash cmd/qualify/bundle.sh darwin /tmp/trogon-checks
```

Extract the archive to a writable directory on a Linux x64 or Windows x64
computer or an Apple silicon Mac. Keep the seven test executables beside the launcher.
Run `./qualify.exe` in PowerShell or `./qualify` in Terminal. The bundle
requires no Go installation or network connection.

Keep the generated `qualify-*` directory with its log and the `wgsl.png`
and `spirv.png` comparison images. Record the OS build and driver version
alongside it, since some adapters report only an API or feature level.
A successful build alone provides no hardware evidence.
