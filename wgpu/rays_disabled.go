//go:build !trogon_rayquery || rust || (js && wasm)

package wgpu

import (
	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

func requestRayQueries(*gw.DeviceDescriptor, gfx.Backend, *gw.Adapter) {}

type raySceneRef struct{}

func (raySceneRef) release() {}
