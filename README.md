# Trogon Render

Draw 2D and 3D scenes in Go, in a window or offscreen, using the GPU or software rendering.

[Rendering guide](https://trogonengine.github.io/docs/render/getting-started/) · [Interactive lighting examples](https://trogonengine.github.io/docs/tutorials/headless/) · [Camera effects](docs/post-processing.md) · [Dynamic resolution](docs/dynamic-resolution.md)

## Install

Use Go 1.27 or later. Run this command inside your Go module.

```sh
go get github.com/trogonengine/render@latest
```

For a checkout with pinned dependencies, follow the [standalone build instructions](standalone/README.md).

## Try it

From the repository root, run the [sprite demo](cmd/scene2d) and drag a tile over the 3D scene with the left mouse button.

```sh
go run ./cmd/scene2d -integer -3d
```

[All modules](https://trogonengine.github.io/docs/modules/) · [Changelog](https://trogonengine.github.io/docs/changelogs/render/)
