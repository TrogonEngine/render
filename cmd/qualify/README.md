# Native graphics checks

Run `go run ./cmd/qualify` from the renderer checkout. The command selects
Vulkan on Linux, DirectX 12 on Windows or Metal on macOS. It checks device
selection, built-in shader output and compute results. A skipped or missing
test fails the run.

To prepare binaries for a machine without Go, run the commands below from
a trusted checkout with Go, Bash and zip installed.

```sh
bash cmd/qualify/bundle.sh windows /tmp/trogon-checks
bash cmd/qualify/bundle.sh darwin /tmp/trogon-checks
```

Unpack the matching archive on a Windows x64 or Apple silicon machine.
Run `qualify.exe` or `./qualify` beside the two test executables. Keep the
resulting log with the GPU model, driver and tested revision. Building the
archive alone does not verify the device.
