package render

import (
	"errors"
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// Hard limits on the render side (§15.12 edge cases): textures larger than
// the device allows, allocations the device refuses, and meshes past the
// 16-bit index range. cmd/headless draws such a mesh on the software
// backend; these run on the null device.

// mipChain returns a full RGBA8 mip chain for a w x h texture.
func mipChain(w, h uint32) [][]byte {
	var mips [][]byte
	for lvl := range gfx.MipCount(w, h) {
		mw, mh := gfx.MipSize(w, h, lvl)
		mips = append(mips, checker(mw, mh))
	}
	return mips
}

// TestUploadTextureOverDeviceLimit: a texture larger than the device's
// MaxTextureDimension2D loses its top levels until it fits, and one with
// no level that fits is refused, not handed to the device.
func TestUploadTextureOverDeviceLimit(t *testing.T) {
	lim := gfx.BaselineLimits()
	lim.MaxTextureDimension2D = 64
	r, dev := newRenderer(t, null.Config{Limits: lim}, Config{ShadowSize: 64})
	defer closeAll(t, r, dev)

	id, err := r.UploadTexture(&gfx.TextureData{Label: "huge", Width: 256, Height: 128, Format: gfx.FormatRGBA8Unorm,
		Mips: mipChain(256, 128)})
	if err != nil {
		t.Fatal(err)
	}
	// 256x128 and 128x64 are over the limit; 64x32 is the new top level.
	want := levelsBytes(mipChain(64, 32))
	if got := dev.Bytes(id.Resource()); got != want {
		t.Fatalf("device holds %d bytes, want %d (a 64x32 chain)", got, want)
	}
	if s := r.Stats().Memory; s.DroppedMips != 2 {
		t.Fatalf("memory %+v, want 2 dropped levels", s)
	}

	// One level only: nothing to drop, so it is refused.
	before := dev.Stats().Live
	_, err = r.UploadTexture(&gfx.TextureData{Label: "huge-single", Width: 128, Height: 128, Format: gfx.FormatRGBA8Unorm,
		Mips: [][]byte{checker(128, 128)}})
	if !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("a single 128x128 level on a 64-texel device: %v, want gfx.ErrUnsupported", err)
	}
	if dev.Stats().Live != before {
		t.Fatal("a refused texture left an object on the device")
	}
	// At the limit exactly, nothing is dropped.
	if _, err := r.UploadTexture(&gfx.TextureData{Label: "edge", Width: 64, Height: 64, Format: gfx.FormatRGBA8Unorm,
		Mips: mipChain(64, 64)}); err != nil {
		t.Fatal(err)
	}
	if s := r.Stats().Memory; s.DroppedMips != 2 {
		t.Fatalf("a texture at the limit dropped levels: %+v", s)
	}
}

// oomDevice is a null device whose texture allocations fail above a size,
// as a driver out of memory would.
type oomDevice struct {
	*null.Device
	maxBytes uint64
	refused  int
}

func (d *oomDevice) CreateTexture(desc *gfx.TextureDesc) (gfx.TextureID, error) {
	if desc.Tag == gfx.MemTexture && desc.Bytes() > d.maxBytes {
		d.refused++
		return 0, errors.New("oom: out of device memory")
	}
	return d.Device.CreateTexture(desc)
}

// TestUploadTextureAllocationFailureDropsMips: when the device refuses an
// allocation, the upload retries without the top level until one fits,
// with no budget set; when no level fits, the error comes back.
func TestUploadTextureAllocationFailureDropsMips(t *testing.T) {
	inner := null.New(null.Config{})
	dev := &oomDevice{Device: inner, maxBytes: math.MaxUint64}
	r, err := New(dev, Config{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, inner)
	dev.maxBytes = levelsBytes(mipChain(32, 32)) // the renderer's own textures are made
	own := r.Stats().Memory.Live[gfx.MemTexture]

	id, err := r.UploadTexture(&gfx.TextureData{Label: "big", Width: 128, Height: 128, Format: gfx.FormatRGBA8Unorm,
		Mips: mipChain(128, 128)})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := inner.Bytes(id.Resource()), levelsBytes(mipChain(32, 32)); got != want {
		t.Fatalf("device holds %d bytes, want %d (the 32x32 chain)", got, want)
	}
	if dev.refused != 2 {
		t.Fatalf("%d refused allocations, want 2 (128 and 64)", dev.refused)
	}
	s := r.Stats().Memory
	if s.DroppedMips != 2 || s.OverBudget != 0 || s.Live[gfx.MemTexture]-own != levelsBytes(mipChain(32, 32)) {
		t.Fatalf("memory %+v", s)
	}

	// A single level the device will not take cannot shrink: the upload
	// fails with the device's error.
	_, err = r.UploadTexture(&gfx.TextureData{Label: "single", Width: 64, Height: 64, Format: gfx.FormatRGBA8Unorm,
		Mips: [][]byte{checker(64, 64)}})
	if err == nil || dev.refused != 3 {
		t.Fatalf("a single level the device refuses: err %v after %d refusals", err, dev.refused)
	}
}

// TestMeshPast16BitIndices: a mesh with more than 65,535 vertices whose
// triangles use the vertices past 65,535 uploads with a 32-bit index
// buffer and draws with 32-bit indices.
func TestMeshPast16BitIndices(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	const verts = math.MaxUint16 + 1 + 3000
	m := &gfx.MeshData{Label: "big", Vertices: make([]float32, 0, 6*verts)}
	for i := range verts {
		x, y := float32(i%300)/300, float32(i/300)/300
		m.Vertices = append(m.Vertices, x, y, 0, 0, 0, 1)
	}
	for i := uint32(0); i+302 < verts; i += 7 {
		m.Indices = append(m.Indices, i, i+1, i+301)
	}
	if last := m.Indices[len(m.Indices)-1]; last <= math.MaxUint16 {
		t.Fatalf("largest index %d fits in 16 bits", last)
	}
	id, err := r.CreateMesh(m)
	if err != nil {
		t.Fatal(err)
	}
	mh, _ := r.meshes.Get(meshHandle(id))
	if got, want := dev.Bytes(mh.ibuf.Resource()), uint64(4*len(m.Indices)); got != want {
		t.Fatalf("index buffer of %d bytes, want %d (32-bit)", got, want)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(packet([]gfx.MeshID{id}, 1)); err != nil {
		t.Fatal(err)
	}
	var drew bool
	list := dev.LastSubmit()
	for i, c := range list.Cmds {
		if c.Op != gfx.OpSetIndexBuffer || c.ID != uint64(mh.ibuf) {
			continue
		}
		if c.Format != gfx.IndexUint32 {
			t.Fatalf("index buffer bound as format %d, want IndexUint32", c.Format)
		}
		for _, d := range list.Cmds[i+1:] {
			if d.Op == gfx.OpDrawIndexed && d.Count == uint32(len(m.Indices)) {
				drew = true
			}
		}
	}
	if !drew {
		t.Fatal("no indexed draw of the whole mesh after binding its index buffer")
	}
	if err := r.DestroyMesh(id); err != nil {
		t.Fatal(err)
	}
}
