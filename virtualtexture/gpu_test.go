package virtualtexture

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestPBRReservedSlots(t *testing.T) {
	c := fixture(t)
	for _, desc := range []gfx.MaterialDesc{
		{Shader: "custom"},
		{Features: []string{"UNLIT"}},
		{Alpha: gfx.AlphaMask},
		{Alpha: gfx.AlphaBlend},
		{Textures: gfx.MaterialTextures{BaseColor: 1}},
		{Textures: gfx.MaterialTextures{MetallicRoughness: 1}},
	} {
		// Reject invalid descriptors before uploading either texture.
		if b, err := c.BindPBR(nil, desc); err == nil || b != nil {
			t.Fatalf("accepted %+v", desc)
		}
	}
}
