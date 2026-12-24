package wgpu

import (
	"errors"
	"testing"

	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/internal/gpupolicy"
)

// gpupolicy repeats feature bits it may not import.
func TestNativeFeatureBits(t *testing.T) {
	for _, c := range []struct {
		name      string
		here, gpu gputypes.Features
		gfx       gfx.Features
	}{
		{"bindless textures", gpupolicy.BindlessTextures, gputypes.Features(gw.FeatureBindlessTextures), gfx.FeatureBindlessTextures},
		{"async compute", gpupolicy.AsyncCompute, gputypes.Features(gw.FeatureAsyncCompute), gfx.FeatureAsyncCompute},
		{"shading rates", gpupolicy.VariableRateShading, gputypes.Features(gw.FeatureVariableRateShading), gfx.FeatureVariableRateShading},
	} {
		if c.here != c.gpu {
			t.Errorf("%s: gpupolicy has %#x, gpu has %#x", c.name, uint64(c.here), uint64(c.gpu))
		}
		if gpupolicy.OptionalFeatures&c.here == 0 {
			t.Errorf("%s: never requested", c.name)
		}
		if got := fromFeatures(c.gpu); got != c.gfx {
			t.Errorf("%s: maps to %#x, want %#x", c.name, got, c.gfx)
		}
	}
}

// The adapter makes a texture array where the device has them, refuses a dead
// texture in one, and answers ErrUnsupported everywhere else.
func TestTextureArray(t *testing.T) {
	d := openTest(t)
	defer d.Close()
	desc := &gfx.BindGroupLayoutDesc{Label: "array", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageFragment, Type: gfx.BindingTexture, Count: 8}}}
	layout, err := d.CreateBindGroupLayout(desc)
	caps := d.Caps()
	if !caps.Features.Has(gfx.FeatureBindlessTextures) {
		if !errors.Is(err, gfx.ErrUnsupported) || caps.MaxBindlessTextures != 0 {
			t.Fatalf("without the feature: error %v, limit %d", err, caps.MaxBindlessTextures)
		}
		return
	}
	if err != nil || caps.MaxBindlessTextures < 1024 {
		t.Fatalf("layout: %v, limit %d", err, caps.MaxBindlessTextures)
	}
	texture, err := d.CreateTexture(&gfx.TextureDesc{Label: "t", Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureSampled | gfx.TextureCopyDst})
	if err != nil {
		t.Fatal(err)
	}
	group := func(textures ...gfx.TextureID) (gfx.BindGroupID, error) {
		return d.CreateBindGroup(&gfx.BindGroupDesc{Label: "array", Layout: layout, Arrays: []gfx.TextureArray{{Binding: 0, Textures: textures}}})
	}
	if _, err := group(texture, texture+1000); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Errorf("dead texture: %v", err)
	}
	if _, err := group(); err == nil {
		t.Error("accepted an empty array")
	}
	g, err := group(texture, texture, texture)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []gfx.Resource{g.Resource(), texture.Resource(), layout.Resource()} {
		if err := d.Release(r); err != nil {
			t.Error(err)
		}
	}
}
