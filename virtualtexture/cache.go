// Package virtualtexture pages square sRGB images through a bounded physical
// atlas. The application supplies visibility in level-zero texels. The GPU
// resolves UVs through a page table, including fallback to coarser mips.
package virtualtexture

import (
	"container/list"
	"fmt"
	"image"
	"math/bits"

	"github.com/trogonengine/core/contracts/gfx"
)

// Page identifies a tile at a mip. Each level halves both page counts.
type Page struct{ X, Y, Mip int }

// Source fills a square sRGB tile, including its one-texel border. Bounds
// are [-1,Tile+1) on both axes. Sample neighbours in the same mip for the
// border and clamp outer edges. Do not retain dst.
type Source func(p Page, dst *image.NRGBA) error

type Config struct {
	Tile  int // texels per page without the border
	Pages int // level-zero pages along each axis, a power of two
	Side  int // physical pages along each atlas axis, including the pinned root
	Read  Source
}

type slot struct {
	page  Page
	index int
}

type Cache struct {
	repeat                  bool
	cfg                     Config
	root, selected          int
	scratch                 *image.NRGBA
	atlas, table            gfx.TextureData
	live                    map[Page]*list.Element
	lru                     list.List // most recently touched first, excludes the root
	revision, atlasRevision uint64
}

// New reads the coarsest mip synchronously so that no lookup ever misses.
// Use one goroutine per cache, including calls to its GPU binding.
func New(cfg Config) (*Cache, error) {
	if cfg.Tile < 1 || cfg.Tile > 2048 || cfg.Pages < 1 || cfg.Pages > 4096 || cfg.Pages&(cfg.Pages-1) != 0 ||
		cfg.Side < 2 || cfg.Side > 256 || cfg.Side*(cfg.Tile+2) > 8192 || cfg.Read == nil {
		return nil, fmt.Errorf("virtualtexture: invalid tile, page grid, atlas size or source")
	}
	c := &Cache{cfg: cfg, root: bits.Len(uint(cfg.Pages)) - 1, live: make(map[Page]*list.Element)}
	c.scratch = image.NewNRGBA(image.Rect(-1, -1, cfg.Tile+1, cfg.Tile+1))
	root := Page{Mip: c.root}
	if err := cfg.Read(root, c.scratch); err != nil {
		return nil, fmt.Errorf("virtualtexture: root: %w", err)
	}
	c.atlas = texture("virtual.atlas", cfg.Side*(cfg.Tile+2), gfx.FormatRGBA8UnormSRGB)
	c.table = texture("virtual.pages", cfg.Pages, gfx.FormatRGBA8Unorm)
	c.store(0)
	c.rebuild()
	return c, nil
}

func texture(label string, n int, f gfx.TextureFormat) gfx.TextureData {
	return gfx.TextureData{Label: label, Width: uint32(n), Height: uint32(n), Format: f, Mips: [][]byte{make([]byte, n*n*4)}}
}

func (c *Cache) store(index int) {
	c.atlasRevision++
	stride := c.scratch.Stride
	dst := (index/c.cfg.Side*int(c.atlas.Width) + index%c.cfg.Side) * stride
	for src := 0; src < len(c.scratch.Pix); src += stride {
		copy(c.atlas.Mips[0][dst:dst+stride], c.scratch.Pix[src:src+stride])
		dst += int(c.atlas.Width) * 4
	}
}

// Paint coarsest first. A lookup always resolves in one table fetch,
// independent of how many mips are missing.
func (c *Cache) rebuild() {
	paint := func(p Page, index int) {
		span := 1 << p.Mip
		rgba := [4]byte{byte(index % c.cfg.Side), byte(index / c.cfg.Side), byte(p.Mip), 255}
		for y := p.Y * span; y < (p.Y+1)*span; y++ {
			offset := 4 * (y*c.cfg.Pages + p.X*span)
			for range span {
				copy(c.table.Mips[0][offset:offset+4], rgba[:])
				offset += 4
			}
		}
	}
	paint(Page{Mip: c.root}, 0)
	for mip := c.root - 1; mip >= c.selected; mip-- {
		for p, e := range c.live {
			if p.Mip == mip {
				paint(p, e.Value.(slot).index)
			}
		}
	}
	c.revision++
}

// Stats describes one Update. Pending excludes pages at finer levels than
// the chosen mip. Resident includes the pinned root.
type Stats struct{ Mip, Loaded, Evicted, Pending, Resident int }

// Update loads at most budget tiles for the visible rectangle. If it would
// not fit, coarsen the request until it can converge. No queued work from
// earlier views is retained. Read failures preserve the victim and earlier
// successful reads. Retry the same call to resume.
func (c *Cache) Update(visible image.Rectangle, mip, budget int) (s Stats, err error) {
	n := c.cfg.Pages * c.cfg.Tile
	if visible.Empty() || !visible.In(image.Rect(0, 0, n, n)) || mip < 0 || mip > c.root || budget < 0 {
		return s, fmt.Errorf("virtualtexture: invalid visible bounds, mip or budget")
	}
	capacity := c.cfg.Side*c.cfg.Side - 1
	var tiles image.Rectangle
	for {
		size := c.cfg.Tile << mip
		tiles = image.Rect(visible.Min.X/size, visible.Min.Y/size, (visible.Max.X-1)/size+1, (visible.Max.Y-1)/size+1)
		if tiles.Dx()*tiles.Dy() <= capacity {
			break
		}
		mip++
	}
	s.Mip = mip
	defer func() {
		s.Resident = 1 + len(c.live)
		if s.Loaded != 0 || c.selected != mip {
			c.selected = mip
			c.rebuild()
		}
	}()
	if mip == c.root {
		return s, nil
	}
	// Protect already-resident visible pages before selecting victims.
	for y := tiles.Min.Y; y < tiles.Max.Y; y++ {
		for x := tiles.Min.X; x < tiles.Max.X; x++ {
			if e := c.live[Page{x, y, mip}]; e != nil {
				c.lru.MoveToFront(e)
			} else {
				s.Pending++
			}
		}
	}
	for y := tiles.Min.Y; y < tiles.Max.Y; y++ {
		for x := tiles.Min.X; x < tiles.Max.X; x++ {
			if s.Loaded == budget {
				return s, nil
			}
			p := Page{x, y, mip}
			if c.live[p] != nil {
				continue
			}
			if err := c.cfg.Read(p, c.scratch); err != nil {
				return s, fmt.Errorf("virtualtexture: page %+v: %w", p, err)
			}
			i := len(c.live) + 1
			if i > capacity {
				victim := c.lru.Remove(c.lru.Back()).(slot)
				i = victim.index
				delete(c.live, victim.page)
				s.Evicted++
			}
			c.store(i)
			c.live[p] = c.lru.PushFront(slot{p, i})
			s.Loaded++
			s.Pending--
		}
	}
	return s, nil
}
