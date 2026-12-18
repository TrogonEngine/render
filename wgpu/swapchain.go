package wgpu

import (
	"github.com/trogonengine/core/contracts/gfx"
	gw "github.com/trogonengine/gpu"
)

// Only the submission that draws into the borrowed image may consume a
// window's Vulkan acquire semaphore. Uploads, readbacks and offscreen
// previews can all submit between acquisition and the first window pass.
func (d *Device) submitBuffer(cb *gw.CommandBuffer, surface bool) (uint64, error) {
	if d.adopted && d.caps.Backend == gfx.BackendVulkan && !surface {
		return submitOffscreen(d.queue, cb)
	}
	return d.queue.Submit(cb)
}

// GPU submissions run serially on the render thread. Suppression is scoped
// to this single submit, even if the driver rejects the command buffer.
func submitOffscreen(q interface {
	SetSwapchainSuppressed(bool)
	Submit(...*gw.CommandBuffer) (uint64, error)
}, cb *gw.CommandBuffer) (uint64, error) {
	q.SetSwapchainSuppressed(true)
	defer q.SetSwapchainSuppressed(false)
	return q.Submit(cb)
}

func (d *Device) usesSurface(c gfx.ColorAttachment) bool {
	return d.surfTex != 0 && (uint64(c.Target) == d.surfTex || uint64(c.Resolve) == d.surfTex)
}
