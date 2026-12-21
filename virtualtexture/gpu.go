package virtualtexture

import (
	_ "embed"
	"errors"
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
	features := []string{"VIRTUAL_BASE_COLOR", "NORMAL_MAP", "VIRTUAL_REPEAT"}
	if m, ok := r.(interface {
		RegisterMorphMaterial(string, string, ...string) error
	}); ok {
		return m.RegisterMorphMaterial(Shader, strings.TrimPrefix(shader, "#include \"lit_vertex.wgsl\"\n"), features...)
	}
	return r.RegisterShader(r.MaterialProgram(Shader, shader, features...))
}

// ErrAtlasBudget indicates insufficient shared GPU memory for both textures.
var ErrAtlasBudget = errors.New("virtualtexture: atlas and table exceed GPU headroom")

// Binding owns both GPU textures and their shared material. Call Close
// before closing the renderer.
type Binding struct {
	cache                   *Cache
	renderer                gfx.Renderer
	atlas, table            gfx.TextureID
	material                gfx.MaterialID
	revision, atlasRevision uint64
}

// Bind creates a persistent unlit material. Register first.
func (c *Cache) Bind(r gfx.Renderer) (*Binding, error) {
	return c.bind(r, gfx.MaterialDesc{})
}

// BindPBR creates an opaque material with paged base colour. Set
// Params.BaseColor to white to preserve the original texture. The renderer
// applies normal, occlusion and emission maps in the original mesh UVs.
// The caller owns those maps and must keep them alive for the binding.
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
		if uint64(len(c.atlas.Mips[0])+len(c.table.Mips[0])) > dev.StreamingHeadroom() {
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

// Sync publishes changed residency before the next Render. Device writes
// are whole levels. If either write fails, retry before drawing this binding.
func (b *Binding) Sync() error {
	if b.renderer == nil {
		return gfx.ErrClosed
	}
	if b.revision == b.cache.revision {
		return nil
	}
	d := b.renderer.Device()
	if b.atlasRevision != b.cache.atlasRevision {
		if err := d.WriteTexture(b.atlas, 0, 0, b.cache.atlas.Mips[0]); err != nil {
			return err
		}
		b.atlasRevision = b.cache.atlasRevision
	}
	if err := d.WriteTexture(b.table, 0, 0, b.cache.table.Mips[0]); err != nil {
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
	if b.table != 0 {
		err = errors.Join(err, b.renderer.DestroyTexture(b.table))
	}
	if b.atlas != 0 {
		err = errors.Join(err, b.renderer.DestroyTexture(b.atlas))
	}
	*b = Binding{}
	return err
}
