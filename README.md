# Trogon Render

Draw 2D and 3D scenes in Go, in a window or offscreen, using the GPU or software rendering.

[Rendering guide](https://trogonengine.github.io/docs/render/getting-started/) · [Interactive lighting examples](https://trogonengine.github.io/docs/tutorials/headless/) · [Camera effects](docs/post-processing.md) · [Camera looks](docs/camera-looks.md) · [Dynamic resolution](docs/dynamic-resolution.md) · [High-end rendering](docs/high-end-rendering.md)

## Install

Use Go 1.27 or later. Run this command inside your Go module.

```sh
go get github.com/trogonengine/render@latest
```

Build the checkout with `GOWORK=off CGO_ENABLED=0 go build -mod=readonly ./...`.
See the [standalone build](standalone/README.md) for offline preparation
and the [physical GPU tests](cmd/qualify/README.md) for device checks.

## Try it

From the repository root, run the [sprite demo](cmd/scene2d) and drag a tile over the 3D scene with the left mouse button.

```sh
go run ./cmd/scene2d -integer -3d
```

See the [graphics workflow](docs/graphics.md) for materials, lighting, characters and 2D sprites. The [local simulation guide](docs/simulation.md) covers storm cells, water flow, caustics and GPU fire and smoke. [Volumes](docs/volumes.md) draws OpenVDB files and your own grids. [Liquids](docs/liquids.md) splash, pour and fill pools. See [mirror sampling](docs/lighting.md#sampling-lights-in-mirrors) for many-light reflections. [Physical sky and weather](docs/sky.md) covers the atmosphere of a planet and what happens in it. [Crowds, cloth, tracks and grass](docs/ground.md) covers what moves with characters and the wind. [Many materials in one draw](docs/material-table.md) speeds up scenes with hundreds of materials. [Shading rates](docs/shading-rate.md) shade less where nobody can see it.

[All modules](https://trogonengine.github.io/docs/modules/) · [Changelog](https://trogonengine.github.io/docs/changelogs/render/)
