# Trogon Render

Extract scenes with [scenerender](scenerender). Use [window](window) and [wgpu](wgpu) for desktop rendering or [null](null) for CPU-only builds. Run `go generate .` to refresh shader types.

Go 1.27.1 · `GOWORK=off CGO_ENABLED=0 go test -short ./...`

## Native GPU roadmap

1. Request the same [optional features](wgpu/convert.go) for windowed and headless rendering. Multi-draw culling needs both `MultiDrawIndirect` and `IndirectFirstInstance`. Otherwise [skip meshlet culling](lod.go) above 32 instances per batch.
2. Check each pass against device limits. Start with a Vulkan pipeline that accepts SPIR-V from [shader](https://github.com/TrogonEngine/shader). Keep [compute ray tracing](raytrace.go) for devices without hardware ray queries.

Run these checks from [Waterworks](https://github.com/TrogonEngine/waterworks) before and after each step. The benchmark needs a desktop.

```sh
export CGO_ENABLED=0 GOGPU_GRAPHICS_API=vulkan
GOD3_GOLDEN_BACKENDS=vulkan go test -count=1 -v ./cmd/headless -run '^TestGoldenStoreMeshletCulling$'
go run -tags dev ./cmd/game -bench=refgame.r5.find
```

The [culling test](https://github.com/TrogonEngine/waterworks/blob/main/cmd/headless/store_cull_test.go) must run without skipping, cull at least 70% of meshlets and preserve every pixel. Compare `draws_p99` and `period_p99_ns` on the same GPU, driver, preset and resolution.

[Trogon SDK](https://github.com/TrogonEngine/trogon) · No project-wide license selected.
