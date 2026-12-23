package scene2d

import (
	"cmp"
	_ "embed"
	"encoding/binary"
	"image"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/map2d"
)

// TileShaderName is the program that draws tile maps.
const TileShaderName = "trogon.scene2d.tiles"

//go:embed tile2d.wgsl
var tileWGSL string

// tileStride is one tile: its clip-space rectangle and its part of the
// tileset.
const tileStride = 32

// tileChunk is the side, in cells, of the squares a map is culled by.
const tileChunk = 16

// TileMap is a [map2d.Tilemap] drawn in the scene from its tileset
// texture. Each shown layer of the map is one draw, of the tiles the view
// shows. The pass keeps the map's tiles and builds them again only when
// the map's revision, its texture size or its tileset changes.
//
// Tiles are not hit by [Scene.Hit] and take no [Lighting].
type TileMap struct {
	Map *map2d.Tilemap
	// X and Y are where the map's bottom left corner is, in world units
	// with Y down: row 0 lies just above Y and later rows higher up, as
	// the map's Y is up. Unit is how many world units a metre of the
	// map's cells is; zero means 1.
	X, Y, Unit float32
	// Layer is the scene layer the map draws on: over the sprites of lower
	// layers and under those of its own and higher ones. Layers, when it
	// has an entry for a map layer, puts that one on another scene layer,
	// as a foreground over the player.
	Layer  int32
	Layers []int32
	// Texture is the tileset, Size its width and height in pixels. A
	// texture the renderer does not have draws nothing.
	Texture gfx.TextureID
	Size    image.Point
}

// tileCell is a tile of a map layer: its cell and its part of the tileset.
type tileCell struct {
	x, y uint16
	uv   [4]float32
}

type tileKey struct {
	m    *map2d.Tilemap
	size image.Point
}

// tileCache is what a map's tiles are, for one texture size.
type tileCache struct {
	built      bool
	rev        uint64
	sheet      map2d.Sheet
	w, h, cols int // cells across and up, chunks across
	layers     []tileLayer
	uv         [][4]float32 // of each tile of the sheet
	used       bool         // by the last Show
}

// tileLayer is a map layer's tiles, chunk by chunk, row by row in a chunk.
type tileLayer struct {
	cells []tileCell
	start []int32 // the first cell of each chunk, and the end
}

// tileDraw is a shown layer of a map: one draw.
type tileDraw struct {
	cache   *tileCache
	layer   int   // the map's
	scene   int32 // the scene's
	texture gfx.TextureID
	group   gfx.BindGroupID
	cam     Camera
	x, y    float32 // the map's corner, world units
	cell    float32 // a cell's side, world units
	// The instances in the view being drawn.
	first, count int
}

func tileKeyOf(out gfx.TextureFormat) gfx.PipelineKey {
	k := Key(out)
	k.Shader = TileShaderName
	return k
}

func (p *Pass) registerTiles() error {
	return p.r.RegisterShader(&gfx.ShaderProgram{
		Name: TileShaderName, WGSL: tileWGSL, Features: []string{"LINEAR_OUT"},
		VertexEntry: "vs_main", FragmentEntry: "fs_main", BindGroupLayouts: []gfx.BindGroupLayoutID{p.layout, p.looks},
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: tileStride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x4, Location: 0},
			{Format: gfx.VertexFloat32x4, Offset: 16, Location: 1},
		}}}},
	})
}

// placeTiles lists the draws of the scene's maps, by scene layer, and lets
// go of the tiles and textures of maps no longer shown.
func (p *Pass) placeTiles(s *Scene) {
	p.draws = p.draws[:0]
	for i := range s.TileMaps {
		tm := &s.TileMaps[i]
		m := tm.Map
		if m == nil || tm.Texture == 0 || m.Check() != nil {
			continue
		}
		group := p.groupIn(&p.tileGroups, p.nearest, tm.Texture)
		if group == 0 {
			continue
		}
		c := p.tileCache(tm)
		cell := m.Cell * orOne(tm.Unit)
		for l := range m.Layers {
			if m.Layers[l].Hidden || len(c.layers[l].cells) == 0 {
				continue
			}
			scene := tm.Layer
			if l < len(tm.Layers) {
				scene = tm.Layers[l]
			}
			p.draws = append(p.draws, tileDraw{cache: c, layer: l, scene: scene, texture: tm.Texture, group: group,
				cam: s.Camera, x: tm.X, y: tm.Y, cell: cell})
		}
	}
	slices.SortStableFunc(p.draws, func(a, b tileDraw) int { return cmp.Compare(a.scene, b.scene) })
	for k, c := range p.tileCaches {
		if !c.used {
			delete(p.tileCaches, k)
			continue
		}
		c.used = false
	}
	p.dropIn(p.tileGroups)
}

// tileCache returns the tiles of a map, built again if it changed.
func (p *Pass) tileCache(tm *TileMap) *tileCache {
	m, key := tm.Map, tileKey{tm.Map, tm.Size}
	c := p.tileCaches[key]
	if c == nil {
		c = &tileCache{}
		if p.tileCaches == nil {
			p.tileCaches = make(map[tileKey]*tileCache)
		}
		p.tileCaches[key] = c
	}
	c.used = true
	if !c.built || c.rev != m.Rev() || c.sheet != m.Sheet || c.w != m.Width || c.h != m.Height || len(c.layers) != len(m.Layers) {
		c.build(m, tm.Size)
		p.tileBuilds++
	}
	return c
}

func (c *tileCache) build(m *map2d.Tilemap, size image.Point) {
	c.built, c.rev, c.sheet, c.w, c.h = true, m.Rev(), m.Sheet, m.Width, m.Height
	c.cols = (m.Width + tileChunk - 1) / tileChunk
	rows := (m.Height + tileChunk - 1) / tileChunk
	cols, sheetRows := m.Sheet.Grid(size)
	c.uv = c.uv[:0]
	sx, sy := 1/float32(size.X), 1/float32(size.Y)
	for t := range cols * sheetRows {
		r, _ := m.Sheet.Rect(map2d.Tile(t), size)
		c.uv = append(c.uv, [4]float32{float32(r.Min.X) * sx, float32(r.Min.Y) * sy, float32(r.Max.X) * sx, float32(r.Max.Y) * sy})
	}
	if n := len(m.Layers); cap(c.layers) >= n {
		c.layers = c.layers[:n]
	} else {
		c.layers = append(c.layers[:cap(c.layers)], make([]tileLayer, n-cap(c.layers))...)
	}
	for l := range c.layers {
		tl := &c.layers[l]
		tl.cells, tl.start = tl.cells[:0], tl.start[:0]
		for cy := range rows {
			for cx := range c.cols {
				tl.start = append(tl.start, int32(len(tl.cells)))
				for y := cy * tileChunk; y < min((cy+1)*tileChunk, m.Height); y++ {
					row := m.Row(l, y)
					for x := cx * tileChunk; x < min((cx+1)*tileChunk, m.Width); x++ {
						if t := row[x]; t >= 0 && int(t) < len(c.uv) {
							tl.cells = append(tl.cells, tileCell{uint16(x), uint16(y), c.uv[t]})
						}
					}
				}
			}
		}
		tl.start = append(tl.start, int32(len(tl.cells)))
	}
}

// tileInstances writes to p.data the tiles of every draw that a w by h
// view shows, and sets each draw's first and count.
func (p *Pass) tileInstances(w, h float32) {
	p.data = p.data[:0]
	n := 0
	for k := range p.draws {
		d := &p.draws[k]
		d.first, d.count = n, 0
		c, cam := d.cache, d.cam
		step := cam.Scale * d.cell
		if !(step > 0) || !finite(step) {
			continue
		}
		// Columns and rows the view sees, and one more each side that
		// rounding may bring in.
		ox, oy := cam.OffsetX+d.x*cam.Scale, cam.OffsetY+d.y*cam.Scale
		if !finite(ox) || !finite(oy) {
			continue
		}
		i0, i1 := span(-ox/step, (w-ox)/step, c.w)
		j0, j1 := span((oy-h)/step, oy/step, c.h)
		if i0 >= i1 || j0 >= j1 {
			continue
		}
		// The edges in clip space, rounded to pixels as sprites are.
		p.edgeX, p.edgeY = p.edgeX[:0], p.edgeY[:0]
		for i := i0; i <= i1; i++ {
			px := cam.snap(cam.OffsetX + (d.x+float32(i)*d.cell)*cam.Scale)
			p.edgeX = append(p.edgeX, 2*float32(px)/w-1)
		}
		for j := j0; j <= j1; j++ {
			py := cam.snap(cam.OffsetY + (d.y-float32(j)*d.cell)*cam.Scale)
			p.edgeY = append(p.edgeY, 1-2*float32(py)/h)
		}
		ex, ey := p.edgeX, p.edgeY
		tl := &c.layers[d.layer]
		for cy := j0 / tileChunk; cy <= (j1-1)/tileChunk; cy++ {
			for cx := i0 / tileChunk; cx <= (i1-1)/tileChunk; cx++ {
				ci := cy*c.cols + cx
				cells := tl.cells[tl.start[ci]:tl.start[ci+1]]
				inside := cx*tileChunk >= i0 && (cx+1)*tileChunk <= i1 && cy*tileChunk >= j0 && (cy+1)*tileChunk <= j1
				p.data = slices.Grow(p.data, len(cells)*tileStride)
				for _, t := range cells {
					x, y := int(t.x)-i0, int(t.y)-j0
					if !inside && (x < 0 || x >= i1-i0 || y < 0 || y >= j1-j0) {
						continue
					}
					l, r, b, top := ex[x], ex[x+1], ey[y], ey[y+1]
					if l == r || b == top {
						continue // under a pixel: nothing shows
					}
					o := len(p.data)
					p.data = p.data[:o+tileStride]
					q := p.data[o : o+tileStride]
					for k, v := range [8]float32{l, top, r, b, t.uv[0], t.uv[1], t.uv[2], t.uv[3]} {
						binary.LittleEndian.PutUint32(q[4*k:], math.Float32bits(v))
					}
					n++
				}
			}
		}
		d.count = n - d.first
	}
}

// span returns the cells from lo to hi, one more each side, within 0 to n.
func span(lo, hi float32, n int) (int, int) {
	a := math.Floor(float64(lo)) - 1
	b := math.Ceil(float64(hi)) + 1
	return int(max(0, min(a, float64(n)))), int(max(0, min(b, float64(n))))
}

func finite(v float32) bool { return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }
