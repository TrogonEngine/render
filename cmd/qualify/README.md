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

Animation checks read back joint matrices and deformed triangles. They
exercise clip playback, shadows, procedural poses, repeated palettes and
current and previous poses with automatic GI both enabled and disabled.
The suite also exercises the host tree fallback, live vertex effects
and wind, including the lighting change as an emissive mesh moves.

Camera checks compare GPU visibility and transparent order with CPU
results. Mixed meshes and billboards cover the path that binds each
sorted vertex offset with first instance zero, including on Vulkan
hardware where the test masks indirect first instance support.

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

The room test moves a lamp between two colored walls, then blocks the
light. It checks the color reflected onto a white sphere, the shadow
transition and light leakage. Mesh tests cover cutouts, blended surfaces
and glass. A diagonal partition, a corner and an alcove exercise probe
visibility inside one cell.

Each of the eight test executables must report the same physical adapter.
On devices with timestamp queries the suite checks that adaptive
resolution accounts for probe time. Otherwise it checks that automatic
scaling stays disabled. Missing tests, skips, software adapters and
known virtual drivers fail qualification.

## Offline bundles

Use Go 1.27.1, Bash, zip and either sha256sum or shasum. The [standalone checkout](../../standalone/README.md)
can be prepared with `bash standalone/prepare.sh` before disconnecting.

```sh
export GOWORK=off GOPROXY=off
bash cmd/qualify/bundle.sh linux /tmp/trogon-checks
bash cmd/qualify/bundle.sh windows /tmp/trogon-checks
bash cmd/qualify/bundle.sh darwin /tmp/trogon-checks
```

Extract the archive to a writable directory on a Linux x64 or Windows x64
computer or an Apple silicon Mac. Keep the eight test executables beside the launcher.
Run `./qualify.exe` in PowerShell or `./qualify` in Terminal. The bundle
requires no Go installation or network connection. The launcher checks the
set of test executables before running them so that extracting multiple
revisions in the same directory cannot silently mix test versions.

A successful run ends with `Qualification passed`. Keep the entire
`qualify-*` directory. It contains `qualify.log`, `wgsl.png`, `spirv.png`,
`room-left.png`, `room-right.png` and `room-blocked.png`. Record the OS
build and driver version alongside it. Some adapters report only the API
or feature level.

## Check results from another computer

Use the launcher for your own system from the same revision. For example,
after copying a Windows or Mac result directory to Linux, run

```sh
./qualify -verify windows ./qualify-windows-1234
./qualify -verify darwin ./qualify-darwin-5678
```

Replace the example paths with the directories printed by the native runs.
The checker only reads the log and five PNG files. It checks the target
platform, revision, adapter identity, individual passes and capture
checksums. It does not run any returned executables or require a GPU.
This catches incomplete or mixed results. It cannot authenticate the
origin of a report. Qualification still requires running on the target
hardware.

Build the three archives from one checkout. If building from an exported
tree without Git metadata, set `TROGON_REVISION` to the source commit
before running `bundle.sh` so that offline verification can match it.
