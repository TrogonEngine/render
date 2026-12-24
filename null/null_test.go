package null

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestNullDevice(t *testing.T) {
	d := New(Config{Lag: 1})
	if c := d.Caps(); c.Backend != gfx.BackendNull || c.Limits != gfx.BaselineLimits() {
		t.Fatalf("caps = %+v", c)
	}
	tex, err := d.CreateTexture(&gfx.TextureDesc{Label: "t", Width: 4, Height: 2, Format: gfx.FormatRGBA8Unorm,
		Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc})
	if err != nil {
		t.Fatal(err)
	}
	buf, _ := d.CreateBuffer(&gfx.BufferDesc{Label: "b", Size: 16, Usage: gfx.BufferVertex})
	if err := d.WriteBuffer(buf, 8, make([]byte, 12)); err == nil {
		t.Error("overflowing write accepted")
	}
	if d.Label(buf.Resource()) != "b" {
		t.Error("label")
	}

	var l gfx.CommandList
	l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: tex}})
	l.SetVertexBuffer(0, buf, 0)
	l.Draw(3, 1, 0, 0)
	l.EndPass()
	i1, err := d.Submit(&l)
	if err != nil {
		t.Fatal(err)
	}
	i2, _ := d.Submit(&l)
	if i1 != 1 || i2 != 2 || d.Completed() != 1 {
		t.Fatalf("indices %d %d, completed %d", i1, i2, d.Completed())
	}
	if err := d.Wait(2); err != nil || d.Completed() != 2 {
		t.Fatal("Wait did not complete submission 2")
	}
	c := d.Counts()
	if c.Ops[gfx.OpDraw] != 2 || c.Ops[gfx.OpBeginPass] != 2 || c.Creates[gfx.KindBuffer] != 1 {
		t.Fatalf("counts = %+v", c)
	}

	// Validation: a draw outside a pass, and a released buffer.
	var bad gfx.CommandList
	bad.Draw(3, 1, 0, 0)
	if _, err := d.Submit(&bad); err == nil {
		t.Error("draw outside a pass accepted")
	}
	if err := d.Release(buf.Resource()); err != nil {
		t.Fatal(err)
	}
	if err := d.Release(buf.Resource()); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Errorf("double release: %v", err)
	}
	if _, err := d.Submit(&l); !errors.Is(err, gfx.ErrInvalidHandle) {
		t.Errorf("stale buffer in a command list: %v", err)
	}

	px := make([]byte, 4*2*4)
	px[0] = 9
	if err := d.ReadTexture(tex, px); err != nil || px[0] != 0 {
		t.Fatalf("ReadTexture: %v", err)
	}

	// The texture is still alive: Close reports it.
	if err := d.Close(); !errors.Is(err, gfx.ErrLeakedHandles) {
		t.Fatalf("Close = %v, want ErrLeakedHandles", err)
	}
	if _, err := d.CreateBuffer(&gfx.BufferDesc{Size: 4}); !errors.Is(err, gfx.ErrClosed) {
		t.Fatal("create after Close")
	}
}

// A real device refuses these, so tests on this one have to fail too.
func TestTextureArrays(t *testing.T) {
	array := func(count uint32) *gfx.BindGroupLayoutDesc {
		return &gfx.BindGroupLayoutDesc{Entries: []gfx.BindingLayout{{Binding: 3, Type: gfx.BindingTexture, Count: count}}}
	}
	plain := New(Config{})
	if _, err := plain.CreateBindGroupLayout(array(4)); !errors.Is(err, gfx.ErrUnsupported) || plain.Caps().MaxBindlessTextures != 0 {
		t.Errorf("without the feature: error %v, limit %d", err, plain.Caps().MaxBindlessTextures)
	}
	d := New(Config{Features: gfx.FeatureBindlessTextures})
	if _, err := d.CreateBindGroupLayout(array(d.Caps().MaxBindlessTextures + 1)); err == nil {
		t.Error("accepted an array past the limit")
	}
	layout, err := d.CreateBindGroupLayout(array(2))
	if err != nil {
		t.Fatal(err)
	}
	texture := func(usage gfx.TextureUsage) gfx.TextureID {
		id, err := d.CreateTexture(&gfx.TextureDesc{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Usage: usage})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	good, target, gone := texture(gfx.TextureSampled), texture(gfx.TextureRenderTarget), texture(gfx.TextureSampled)
	if err := d.Release(gone.Resource()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		arrays []gfx.TextureArray
		ok     bool
	}{
		{"one texture", []gfx.TextureArray{{Binding: 3, Textures: []gfx.TextureID{good}}}, true},
		{"a full array", []gfx.TextureArray{{Binding: 3, Textures: []gfx.TextureID{good, good}}}, true},
		{"no array", nil, false},
		{"an empty array", []gfx.TextureArray{{Binding: 3}}, false},
		{"another binding", []gfx.TextureArray{{Binding: 2, Textures: []gfx.TextureID{good}}}, false},
		{"too many", []gfx.TextureArray{{Binding: 3, Textures: []gfx.TextureID{good, good, good}}}, false},
		{"a render target", []gfx.TextureArray{{Binding: 3, Textures: []gfx.TextureID{good, target}}}, false},
		{"a released texture", []gfx.TextureArray{{Binding: 3, Textures: []gfx.TextureID{good, gone}}}, false},
	} {
		if _, err := d.CreateBindGroup(&gfx.BindGroupDesc{Layout: layout, Arrays: c.arrays}); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestResolveTargets(t *testing.T) {
	d := New(Config{})
	texture := func(w, samples uint32, format gfx.TextureFormat) gfx.TextureID {
		id, err := d.CreateTexture(&gfx.TextureDesc{Width: w, Height: 8, SampleCount: samples, Format: format, Usage: gfx.TextureRenderTarget})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	const color = gfx.FormatRGBA8Unorm
	src, dst := texture(8, 4, color), texture(8, 1, color)
	depth := texture(8, 4, gfx.DepthFormatDefault)
	stale := texture(8, 1, color)
	if err := d.Release(stale.Resource()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		from, to, z gfx.TextureID
		valid       bool
	}{
		{"resolve", src, dst, depth, true},
		{"missing", 0, dst, depth, false},
		{"single", dst, dst, 0, false},
		{"multisampled destination", src, texture(8, 4, color), depth, false},
		{"dimensions", src, texture(4, 1, color), depth, false},
		{"format", src, texture(8, 1, gfx.FormatRGBA16Float), depth, false},
		{"depth samples", src, dst, texture(8, 1, gfx.DepthFormatDefault), false},
		{"released", src, stale, depth, false},
	} {
		var list gfx.CommandList
		list.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: tc.from, Resolve: tc.to}, HasDepth: tc.z != 0, Depth: gfx.DepthAttachment{Target: tc.z}})
		list.EndPass()
		if _, err := d.Submit(&list); (err == nil) != tc.valid {
			t.Errorf("%s: valid=%t, got %v", tc.name, tc.valid, err)
		}
	}
}
