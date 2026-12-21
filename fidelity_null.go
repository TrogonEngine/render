//go:build nullbackend

package render

import "github.com/trogonengine/core/contracts/gfx"

// A static headless build never loads a Vulkan provider.
type fidelityProvider struct{ views map[int]*fidelityView }
type fidelityView struct{ images []gfx.TextureID }

func (*Renderer) SetFSR3(string, bool) error { return gfx.ErrUnsupported }
func (*fidelityProvider) close() error       { return nil }
func (*fidelityProvider) prepare(*gfx.PassContext, *viewTargets) (*fidelityView, error) {
	return nil, gfx.ErrUnsupported
}
