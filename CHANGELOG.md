# Changelog

## v0.2.0 - 2026-12-24

### Added

- feat(render): material table, async liquids, shading rates and windows without focus ([#93](https://github.com/TrogonEngine/render/pull/93))
- feat(render): graphics round: light, rays, materials, sky, water, ground and camera ([#91](https://github.com/TrogonEngine/render/pull/91))
- feat: virtual textures, splats, surface graphs, ocean and rain, AgX and pixel GI ([#88](https://github.com/TrogonEngine/render/pull/88))
- feat(scene2d): draw tile maps ([#89](https://github.com/TrogonEngine/render/pull/89))
- feat(render): bring desktop compute, layered transparency and P0 lighting into one tested build ([#83](https://github.com/TrogonEngine/render/pull/83))

### Fixed

- fix: report sane currents on steep beds and keep blended bumps rough ([#90](https://github.com/TrogonEngine/render/pull/90))

### Changed

- Probe lighting fixes, per-pixel indirect light, AgX and desktop compute ([#86](https://github.com/TrogonEngine/render/pull/86))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.1...v0.2.0)

## v0.1.1 - 2026-12-23

### Fixed

- fix(ci): reject version downgrades and start checks for generated PRs ([#80](https://github.com/TrogonEngine/render/pull/80))

### Dependencies

- deps: use published graphics modules for standalone renderer builds ([#82](https://github.com/TrogonEngine/render/pull/82))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0...v0.1.1)

## v0.1.0 - 2026-12-21

### Added

- feat: integrate GPU rendering, material layers and temporal upscaling ([#79](https://github.com/TrogonEngine/render/pull/79))

### Fixed

- fix(render): preserve transparent layers and stabilize Vulkan joint rotations ([#76](https://github.com/TrogonEngine/render/pull/76))

### Performance

- perf(render): retain ray placements, custom geometry and transparent draws ([#75](https://github.com/TrogonEngine/render/pull/75))
- perf(render): retain scene edits and extend GPU animation, GI and transparency ([#74](https://github.com/TrogonEngine/render/pull/74))
- perf: retain temporal scenes and move animated GI, LOD and transparency work to Vulkan ([#70](https://github.com/TrogonEngine/render/pull/70))

### Changed

- build(render): build and verify the optional Vulkan FSR 3 provider ([#78](https://github.com/TrogonEngine/render/pull/78))
- Upload ETC2 and ASTC textures, decoding where the device can't sample them ([#68](https://github.com/TrogonEngine/render/pull/68))
- Page textures for meshes with a second UV set or vertex colours ([#66](https://github.com/TrogonEngine/render/pull/66))
- Pass OS file drags and drops through the window ([#71](https://github.com/TrogonEngine/render/pull/71))
- Draw textured, flipbook and soft particles, and area lights ([#73](https://github.com/TrogonEngine/render/pull/73))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.10...v0.1.0)

## v0.1.0-alpha.10 - 2026-12-20

### Changed

- Track sparse scene edits, share GPU poses and refit moving ray geometry ([#69](https://github.com/TrogonEngine/render/pull/69))
- Bin lights on Vulkan, reuse animated geometry and shadows, and reduce GI leaks ([#65](https://github.com/TrogonEngine/render/pull/65))
- Automate mesh GI, filter probe lighting and refit GPU trees ([#64](https://github.com/TrogonEngine/render/pull/64))
- Trace animated and transparent meshes, update GI probes and stream scene assets ([#63](https://github.com/TrogonEngine/render/pull/63))
- Blend PBR decals, support custom morph materials and reclaim scene uploads ([#62](https://github.com/TrogonEngine/render/pull/62))
- Reduce joint upload copies and accelerate ray tracing bounds and BVH packing ([#61](https://github.com/TrogonEngine/render/pull/61))
- Stream mesh uploads and guard device recovery and UI rendering ([#60](https://github.com/TrogonEngine/render/pull/60))
- Stage geometry uploads and reuse sorted draw ranges ([#59](https://github.com/TrogonEngine/render/pull/59))
- Reduce streamed mesh uploads and BVH construction costs ([#57](https://github.com/TrogonEngine/render/pull/57))
- Reduce instance packing work for moving forests ([#55](https://github.com/TrogonEngine/render/pull/55))
- Wait for offscreen warmup and pace browser ray builds on main ([#53](https://github.com/TrogonEngine/render/pull/53))
- Prevent unused ray builds and timer stalls in browser games ([#51](https://github.com/TrogonEngine/render/pull/51))
- Connect Trogon Render to the GitHub Pages guides ([#48](https://github.com/TrogonEngine/render/pull/48))
- Smooth soft shadows and speed up forest and skinned instance preparation ([#47](https://github.com/TrogonEngine/render/pull/47))
- Reduce CPU cost of preparing animated shadow casters ([#46](https://github.com/TrogonEngine/render/pull/46))
- Smooth indoor shadows and reuse frustum calculations across render passes ([#44](https://github.com/TrogonEngine/render/pull/44))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.9...v0.1.0-alpha.10)

## v0.1.0-alpha.9 - 2026-12-18

### Changed

- Share built-in shader modules and add dynamic resolution ([#39](https://github.com/TrogonEngine/render/pull/39))
- Draw screen UI layers through a dedicated render pass ([#40](https://github.com/TrogonEngine/render/pull/40))
- Let Studio intercept window close requests and read maximize state ([#36](https://github.com/TrogonEngine/render/pull/36))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.8...v0.1.0-alpha.9)

## v0.1.0-alpha.8 - 2026-12-16

### Added

- feat(scenerender): choose which camera draws ([#35](https://github.com/TrogonEngine/render/pull/35))
- feat: pose about a thousand characters a frame, with levels of detail ([#34](https://github.com/TrogonEngine/render/pull/34))
- feat: morph targets in every mesh pass ([#29](https://github.com/TrogonEngine/render/pull/29))
- feat: fog, projected decals, auto exposure and depth of field ([#27](https://github.com/TrogonEngine/render/pull/27))

### Fixed

- fix(window): lock the pointer on X11 at every scale ([#31](https://github.com/TrogonEngine/render/pull/31))

### Changed

- Move to the platform with KeyEvent callbacks ([#30](https://github.com/TrogonEngine/render/pull/30))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.7...v0.1.0-alpha.8)

## v0.1.0-alpha.7 - 2026-12-16

### Breaking changes

- fix!: name particle shaders by a pointer-free identifier ([#25](https://github.com/TrogonEngine/render/pull/25))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.6...v0.1.0-alpha.7)

## v0.1.0-alpha.6 - 2026-12-16

### Breaking changes

- refactor(worldui)!: show the screens of any UI, without gameui ([#21](https://github.com/TrogonEngine/render/pull/21))

### Added

- feat: lit and custom particles, and 3D light in 2D scenes ([#24](https://github.com/TrogonEngine/render/pull/24))
- feat(window): lend the window's frame to a GPU overlay ([#22](https://github.com/TrogonEngine/render/pull/22))
- feat: run-time video settings, displays, frame pacing and a faster lit pass ([#20](https://github.com/TrogonEngine/render/pull/20))
- feat: a surface HUD may change its size ([#23](https://github.com/TrogonEngine/render/pull/23))
- feat(window): pass the application ID to the window ([#18](https://github.com/TrogonEngine/render/pull/18))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.5...v0.1.0-alpha.6)

## v0.1.0-alpha.5 - 2026-12-14

### Changed

- Pin goffi b20c249, shader 7d50e35, gpu d54f583, platform d0c41e9 ([#16](https://github.com/TrogonEngine/render/pull/16))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.4...v0.1.0-alpha.5)

## v0.1.0-alpha.4 - 2026-12-14

### Changed

- Pin the forks at their synced heads ([#15](https://github.com/TrogonEngine/render/pull/15))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.3...v0.1.0-alpha.4)

## v0.1.0-alpha.3 - 2026-12-14

### Added

- feat(scene2d): add a 2D sprite scene beside the 3D renderer ([#13](https://github.com/TrogonEngine/render/pull/13))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.2...v0.1.0-alpha.3)

## v0.1.0-alpha.2 - 2026-12-14

### Added

- feat(worldui): draw interactive game UI panels in world space ([#14](https://github.com/TrogonEngine/render/pull/14))

[Full comparison](https://github.com/TrogonEngine/render/compare/v0.1.0-alpha.1...v0.1.0-alpha.2)

## v0.1.0-alpha.1 - 2026-12-13

- Extract scenes and render them on desktop GPUs or a CPU-only backend.
