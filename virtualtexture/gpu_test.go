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

type tightBudget struct{ gfx.Renderer }

func (tightBudget) StreamingHeadroom() uint64 { return 0 }
func TestAtlasHeadroom(t *testing.T) {
	if b, err := fixture(t).Bind(tightBudget{}); b != nil || err != ErrAtlasBudget {
		t.Fatal("expected atomic budget rejection", err)
	}
}
