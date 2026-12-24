package virtualtexture

import (
	_ "embed"
	"errors"
	"image"
	"slices"
	"strings"

	"github.com/trogonengine/core/contracts/gfx"
)

//go:embed tiles.wgsl
var shader string

// Shader is the name to list in render.Config.RigidShaders when using static batches.
const Shader = "trogon.virtualtexture"

// Register installs the unlit and PBR variants once per renderer.
func Register(r interface {
	MaterialProgram(string, string, ...string) *gfx.ShaderProgram
	RegisterShader(*gfx.ShaderProgram) error
}) error {
	features := []string{"VIRTUAL_BASE_COLOR", "NORMAL_MAP", "VIRTUAL_REPEAT", "VIRTUAL_DETAIL"}
	if m, ok := r.(interface {
		RegisterMorphMaterial(string, string, ...string) error
	}); ok {
		return m.RegisterMorphMaterial(Shader, strings.TrimPrefix(shader, "#include \"lit_vertex.wgsl\"\n"), features...)
	}
	return r.RegisterShader(r.MaterialProgram(Shader, shader, features...))
}

// ErrAtlasBudget indicates insufficient shared GPU memory for the atlases and table.
var ErrAtlasBudget = errors.New("virtualtexture: atlas and table exceed GPU headroom")

// Binding owns the GPU textures and their shared material. Call Close
// before closing the renderer.
type Binding struct {
	cache                   *Cache
	renderer                gfx.Renderer
	atlas, table, detail    gfx.TextureID
	scratch                 []byte
	material                gfx.MaterialID
	revision, atlasRevision uint64
}

// Bind creates a persistent unlit material. Register first.
func (c *Cache) Bind(r gfx.Renderer) (*Binding, error) {
	return c.bind(r, gfx.MaterialDesc{})
}

// BindPBR creates an opaque material with paged base colour. Set
// Params.BaseColor to white to preserve the original texture. The renderer
// applies independent maps in mesh UVs. FromMaterial packs optional
// normal and metallic-roughness sources together and reserves the normal
// slot. Keep any independently supplied textures alive for the binding.
func (c *Cache) BindPBR(r gfx.Renderer, d gfx.MaterialDesc) (*Binding, error) {
	if d.Shader != "" || len(d.Features) != 0 || d.Alpha != gfx.AlphaOpaque {
		return nil, errors.New("virtualtexture: expected an opaque built-in PBR material")
	}
	if d.Textures.BaseColor != 0 || d.Textures.MetallicRoughness != 0 {
		return nil, errors.New("virtualtexture: base color and metallic-roughness slots are reserved for the atlas and page table")
	}
	d.Features = []string{"VIRTUAL_BASE_COLOR"}
	return c.bind(r, d)
}

func (c *Cache) bind(r gfx.Renderer, d gfx.MaterialDesc) (*Binding, error) {
	if dev, ok := r.(interface{ StreamingHeadroom() uint64 }); ok {
		size := len(c.atlas.Mips[0]) + len(c.table.Mips[0])
		if c.detailScratch != nil {
			size += len(c.detail.Mips[0])
		}
		if uint64(size) > dev.StreamingHeadroom() {
			return nil, ErrAtlasBudget
		}
	}
	b := &Binding{cache: c, renderer: r, revision: c.revision, atlasRevision: c.atlasRevision}
	var err error
	if b.atlas, err = r.UploadTexture(&c.atlas); err != nil {
		return nil, err
	}
	if b.table, err = r.UploadTexture(&c.table); err != nil {
		return nil, errors.Join(err, b.Close())
	}
	if c.detailScratch != nil {
		if d.Textures.Normal != 0 {
			return nil, errors.Join(errors.New("virtualtexture: normal slot reserved for packed detail"), b.Close())
		}
		if b.detail, err = r.UploadTexture(&c.detail); err != nil {
			return nil, errors.Join(err, b.Close())
		}
		d.Features = append(d.Features, "VIRTUAL_DETAIL")
		d.Textures.Normal = b.detail
	}
	if c.repeat {
		d.Features = append(d.Features, "VIRTUAL_REPEAT")
	}
	d.Shader = Shader
	if d.Label == "" {
		d.Label = Shader
	}
	// Both variants are opaque, leaving the cutoff uniform free for
	// the physical tile size. NormalScale remains available to PBR.
	d.Params.AlphaCutoff = float32(c.cfg.Tile)
	d.Textures.BaseColor, d.Textures.MetallicRoughness = b.atlas, b.table
	b.material, err = r.CreateMaterial(&d)
	if err != nil {
		return nil, errors.Join(err, b.Close())
	}
	return b, nil
}

// Material is the stable handle for the instance, including after Sync.
func (b *Binding) Material() gfx.MaterialID { return b.material }

type regionWriter interface {
	WriteTextureRegion(gfx.TextureID, uint32, uint32, uint32, uint32, []byte) error
}

// Each binding has its own watermark. A failed write leaves every changed
// slot eligible for retry, even if several updates precede the next Sync.
func (b *Binding) upload(d gfx.Device, id gfx.TextureID, data []byte) error {
	w, ok := d.(regionWriter)
	if !ok {
		return d.WriteTexture(id, 0, 0, data)
	}
	c := b.cache
	n := c.cfg.Tile + 2
	for i, rev := range c.slotRevision {
		if rev <= b.atlasRevision {
			continue
		}
		x, y := (i%c.cfg.Side)*n, (i/c.cfg.Side)*n
		if err := b.writeRegion(w, id, data, int(c.atlas.Width), image.Rect(x, y, x+n, y+n)); err != nil {
			return err
		}
	}
	return nil
}

func (b *Binding) writeRegion(w regionWriter, id gfx.TextureID, data []byte, width int, r image.Rectangle) error {
	stride := 4 * r.Dx()
	size := stride * r.Dy()
	start := 4 * (r.Min.Y*width + r.Min.X)
	var src []byte
	if r.Dy() == 1 || r.Dx() == width {
		src = data[start : start+size]
	} else {
		b.scratch = slices.Grow(b.scratch[:0], size)[:size]
		for row := range r.Dy() {
			off := start + row*width*4
			copy(b.scratch[row*stride:], data[off:off+stride])
		}
		src = b.scratch
	}
	return w.WriteTextureRegion(id, uint32(r.Min.X), uint32(r.Min.Y), uint32(r.Dx()), uint32(r.Dy()), src)
}

// Merge adjacent edits only when their union is a rectangle. In particular,
// eviction at one edge must not cause a transfer across the entire table.
func mergeEdits(rects []image.Rectangle, r image.Rectangle) []image.Rectangle {
	area := func(a image.Rectangle) int { return a.Dx() * a.Dy() }
	for i := 0; i < len(rects); {
		a := rects[i]
		union := a.Union(r)
		if area(union) == area(a)+area(r)-area(a.Intersect(r)) {
			r = union
			rects[i] = rects[len(rects)-1]
			rects = rects[:len(rects)-1]
			i = 0
		} else {
			i++
		}
	}
	return append(rects, r)
}

func (b *Binding) uploadTable(d gfx.Device) error {
	c := b.cache
	data := c.table.Mips[0]
	w, ok := d.(regionWriter)
	// A slow binding can miss the bounded edit history. A complete
	// snapshot also caps the number of writes for fragmented changes.
	if !ok || c.revision-b.revision > uint64(len(c.changes)) {
		return d.WriteTexture(b.table, 0, 0, data)
	}
	var buf [len(c.changes)]image.Rectangle
	edits := buf[:0]
	for rev := b.revision; rev < c.revision; rev++ {
		edits = mergeEdits(edits, c.changes[rev%uint64(len(c.changes))])
	}
	words := 0
	for _, r := range edits {
		words += r.Dx() * r.Dy()
	}
	if len(edits) > 16 || words*2 >= c.cfg.Pages*c.cfg.Pages {
		return d.WriteTexture(b.table, 0, 0, data)
	}
	for _, r := range edits {
		if err := b.writeRegion(w, b.table, data, c.cfg.Pages, r); err != nil {
			return err
		}
	}
	return nil
}

// Sync publishes all atlas data before the indirection table.
func (b *Binding) Sync() error {
	if b.renderer == nil {
		return gfx.ErrClosed
	}
	if b.revision == b.cache.revision {
		return nil
	}
	d := b.renderer.Device()
	if b.atlasRevision != b.cache.atlasRevision {
		if err := b.upload(d, b.atlas, b.cache.atlas.Mips[0]); err != nil {
			return err
		}
		if b.detail != 0 {
			if err := b.upload(d, b.detail, b.cache.detail.Mips[0]); err != nil {
				return err
			}
		}
		b.atlasRevision = b.cache.atlasRevision
	}
	if err := b.uploadTable(d); err != nil {
		return err
	}
	b.revision = b.cache.revision
	return nil
}

func (b *Binding) Close() error {
	var err error
	if b.material != 0 {
		err = b.renderer.DestroyMaterial(b.material)
	}
	if b.detail != 0 {
		err = errors.Join(err, b.renderer.DestroyTexture(b.detail))
	}
	if b.table != 0 {
		err = errors.Join(err, b.renderer.DestroyTexture(b.table))
	}
	if b.atlas != 0 {
		err = errors.Join(err, b.renderer.DestroyTexture(b.atlas))
	}
	*b = Binding{}
	return err
}
