package scene2d

import (
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/map2d"
)

// tileWorld is a 20 by 10 map of 1 m cells whose bottom left corner is at
// world (-2, 9): two columns and a row stick out of the view's left and
// bottom, and more columns out of its right. Ground on layer 0 is blue
// and green, with an empty column; a red row on layer 1 draws over the
// sprites of layer 0; layer 2, all white, is hidden. The tileset is
// atlasTexture: tiles 0 to 3 are red, green, blue and white.
func tileWorld(t testing.TB) *map2d.Tilemap {
	t.Helper()
	m, err := map2d.New(20, 10, 1, map2d.Sheet{Tile: [2]int{2, 2}})
	if err != nil {
		t.Fatal(err)
	}
	m.AddLayer("decor")
	m.AddLayer("hidden")
	m.Layers[2].Hidden = true
	for j := range 10 {
		for i := range 20 {
			p := map2d.Point{X: i, Y: j}
			switch {
			case i == 5:
			case (i+j)%3 == 0:
				m.Set(0, p, 1)
			default:
				m.Set(0, p, 2)
			}
			if j == 4 {
				m.Set(1, p, 0)
			}
			m.Set(2, p, 3)
		}
	}
	return m
}

var (
	gray    = color.NRGBA{40, 44, 52, 255}
	yellow  = color.NRGBA{250, 200, 30, 255}
	tileRGB = [...]color.NRGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 255, 255}}
)

// expected returns the colour the scene of TestTileMap shows on pixel
// (x, y), or false where only the view's background does.
func expected(m *map2d.Tilemap, x, y int) (color.NRGBA, bool) {
	wx, wy := (float64(x)+.5)/4, (float64(y)+.5)/4
	cell := map2d.Point{X: int(math.Floor(wx + 2)), Y: int(math.Floor(9 - wy))}
	c, ok := color.NRGBA{}, false
	if wx < 12 && wy < 8 {
		c, ok = gray, true // the backdrop, layer -1
	}
	if t := m.At(0, cell); t != map2d.Empty {
		c, ok = tileRGB[t], true
	}
	if wx >= 3 && wx < 6 && wy >= 2 && wy < 6 {
		c, ok = yellow, true // layer 0, over the ground
	}
	if t := m.At(1, cell); t != map2d.Empty {
		c, ok = tileRGB[t], true // layer 1
	}
	return c, ok
}

// TestTileMap draws a tile map of three layers between sprites on the
// software backend, in two views of a frame, and checks every pixel; and
// that only the tiles in view are sent, that the tiles are built again
// only when the map changes, and that showing the map allocates nothing.
func TestTileMap(t *testing.T) {
	r := newRenderer(t)
	p, err := Register(r)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Prewarm(gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB); err != nil {
		t.Fatal(err)
	}
	tex, err := r.UploadTexture(atlasTexture())
	if err != nil {
		t.Fatal(err)
	}
	m := tileWorld(t)
	s := Scene{Width: 12, Height: 8, Camera: Camera{Scale: 4},
		Sprites: []Sprite{
			{Name: "backdrop", Rect: Rect{0, 0, 12, 8}, Layer: -1, Color: gray},
			{Name: "player", Rect: Rect{3, 2, 3, 4}, Color: yellow},
		},
		TileMaps: []TileMap{{Map: m, X: -2, Y: 9, Layers: []int32{0, 1}, Texture: tex, Size: image.Pt(4, 4)}},
	}
	sizes := [][2]int{{48, 32}, {24, 16}}
	var frame uint64
	draw := func(show bool) []*image.NRGBA {
		t.Helper()
		if show {
			p.Show(&s, nil)
		} else {
			p.Set(nil)
		}
		frame++
		pk := gfx.FramePacket{Frame: frame}
		for _, sz := range sizes {
			pk.Views = append(pk.Views, gfx.View{Width: uint32(sz[0]), Height: uint32(sz[1]), View: mgl32.Ident4(), Proj: gfx.PerspectiveReverseZ(1, 1, .1)})
		}
		if err := r.Render(&pk); err != nil {
			t.Fatal(err)
		}
		var out []*image.NRGBA
		for i, sz := range sizes {
			img := image.NewNRGBA(image.Rect(0, 0, sz[0], sz[1]))
			if err := r.ReadView(i, img.Pix); err != nil {
				t.Fatal(err)
			}
			out = append(out, img)
		}
		return out
	}
	check := func(name string) {
		t.Helper()
		under, got := draw(false), draw(true)
		for v, img := range got {
			bad := 0
			for y := range img.Rect.Dy() {
				for x := range img.Rect.Dx() {
					want, ok := expected(m, x, y)
					if !ok {
						want = under[v].NRGBAAt(x, y)
					}
					if c := img.NRGBAAt(x, y); c != want {
						if bad++; bad <= 5 {
							t.Errorf("%s, view %d: pixel %d,%d is %v, want %v", name, v, x, y, c, want)
						}
					}
				}
			}
			if bad > 0 {
				t.Errorf("%s, view %d: %d pixels differ", name, v, bad)
			}
			save(t, "tiles-"+name+"-"+string(rune('0'+v)), img)
		}
	}
	check("map")
	if len(p.draws) != 2 || p.tileBuilds != 1 {
		t.Errorf("%d draws (want 2: the hidden layer is not one), %d builds", len(p.draws), p.tileBuilds)
	}

	// Culling: the view sends the tiles of the columns and rows it shows,
	// with one more on each side, not the map.
	count := func(w, h float32) int {
		p.tileInstances(w, h)
		return len(p.data) / tileStride
	}
	inView := func(i0, i1, j0, j1 int) int {
		n := 0
		for l := range 2 {
			for j := j0; j < j1; j++ {
				for i := i0; i < i1; i++ {
					if m.At(l, map2d.Point{X: i, Y: j}) != map2d.Empty {
						n++
					}
				}
			}
		}
		return n
	}
	if got, want := count(48, 32), inView(1, 15, 0, 10); got != want || got >= m.Count(0)+m.Count(1) {
		t.Errorf("48 by 32: %d tiles sent, want %d of %d", got, want, m.Count(0)+m.Count(1))
	}
	if got, want := count(24, 16), inView(1, 9, 4, 10); got != want {
		t.Errorf("24 by 16: %d tiles sent, want %d", got, want)
	}
	s.Camera.OffsetX = 1000
	p.Show(&s, nil)
	if got := count(48, 32); got != 0 {
		t.Errorf("a map out of view sends %d tiles", got)
	}
	s.Camera = Camera{Scale: .01}
	p.Show(&s, nil)
	if got := count(48, 32); got != 0 {
		t.Errorf("a map smaller than a pixel sends %d tiles", got)
	}
	s.Camera = Camera{Scale: 4}

	// Unchanged, the map is not built again and Show allocates nothing.
	p.Show(&s, nil)
	if a := testing.AllocsPerRun(20, func() {
		p.Show(&s, nil)
		p.tileInstances(48, 32)
	}); a != 0 {
		t.Errorf("Show: %v allocations", a)
	}
	if p.tileBuilds != 1 {
		t.Errorf("built %d times", p.tileBuilds)
	}
	// A painted cell builds it once more, and shows.
	m.Set(0, map2d.Point{X: 5, Y: 6}, 0)
	m.Set(1, map2d.Point{X: 3, Y: 4}, map2d.Empty)
	p.Show(&s, nil)
	p.Show(&s, nil)
	if p.tileBuilds != 2 {
		t.Errorf("built %d times after a change", p.tileBuilds)
	}
	check("painted")
	// Showing the hidden layer covers the ground in white.
	m.Layers[2].Hidden = false
	m.Touch()
	p.Show(&s, nil)
	if len(p.draws) != 3 {
		t.Errorf("%d draws with the white layer shown", len(p.draws))
	}
	m.Layers[2].Hidden = true
	m.Touch()

	// Without its texture a map draws nothing, and a map no longer shown
	// lets go of its tiles.
	if err := r.DestroyTexture(tex); err != nil {
		t.Fatal(err)
	}
	p.Show(&s, nil)
	if len(p.draws) != 0 || len(p.tileGroups) != 1 {
		t.Errorf("%d draws, %d groups without the texture", len(p.draws), len(p.tileGroups))
	}
	s.TileMaps = nil
	p.Show(&s, nil)
	if len(p.tileCaches) != 0 || len(p.tileGroups) != 0 {
		t.Errorf("%d caches, %d groups kept", len(p.tileCaches), len(p.tileGroups))
	}
}

// Tile draws go in among the quads and particles by layer: on one layer
// the tiles first, then the sprites, then the particles.
func TestTileOrder(t *testing.T) {
	p := Pass{}
	for _, l := range []int32{-1, 0, 0, 2} {
		p.quads = append(p.quads, Quad{Layer: l})
	}
	for _, l := range []int32{0, 1, 3} {
		p.draws = append(p.draws, tileDraw{scene: l})
	}
	ps := []particle{{layer: 0}, {layer: 2}}
	p.order(ps)
	want := []run{
		{first: 0, count: 1}, {tiles: true, first: 0, count: 1}, {first: 1, count: 2}, {particles: true, first: 0, count: 1},
		{tiles: true, first: 1, count: 1}, {first: 3, count: 1}, {particles: true, first: 1, count: 1}, {tiles: true, first: 2, count: 1},
	}
	if len(p.runs) != len(want) {
		t.Fatalf("%+v", p.runs)
	}
	for i := range want {
		if p.runs[i] != want[i] {
			t.Errorf("run %d: %+v, want %+v", i, p.runs[i], want[i])
		}
	}
	p.order(nil)
	if len(p.runs) != 6 {
		t.Errorf("without particles: %+v", p.runs)
	}
}

// Sprites split by texture and normal map, on both sides of a tile draw.
func TestTileOrderWithArt(t *testing.T) {
	p := Pass{draws: []tileDraw{{scene: 1}}}
	for _, q := range []Quad{
		{Layer: 0, Art: Art{Texture: 1}}, {Layer: 0, Art: Art{Texture: 1}}, {Layer: 0, Art: Art{Texture: 2}},
		{Layer: 1, Art: Art{Texture: 2}}, {Layer: 1, Art: Art{Texture: 2, Normal: 3}}, {Layer: 2, Art: Art{Texture: 2, Normal: 3}},
	} {
		p.quads = append(p.quads, q)
	}
	p.order(nil)
	want := []run{{first: 0, count: 2}, {first: 2, count: 1}, {tiles: true, first: 0, count: 1}, {first: 3, count: 1}, {first: 4, count: 2}}
	if !slices.Equal(p.runs, want) {
		t.Errorf("%+v, want %+v", p.runs, want)
	}
}

// bigMap is a 512 by 512 map of 1 m cells: a full ground layer of random
// tiles and a sparse decoration layer, from a 16 by 16 tileset of 16 pixel
// tiles.
func bigMap(b *testing.B) *map2d.Tilemap {
	m, err := map2d.New(512, 512, 1, map2d.Sheet{Tile: [2]int{16, 16}})
	if err != nil {
		b.Fatal(err)
	}
	m.AddLayer("decor")
	r := rand.New(rand.NewPCG(1, 2))
	ground, decor := m.Edit(0), m.Edit(1)
	for i := range ground {
		ground[i] = map2d.Tile(r.IntN(256))
		if r.IntN(8) == 0 {
			decor[i] = map2d.Tile(r.IntN(256))
		}
	}
	return m
}

// BenchmarkTileMap is the CPU side of drawing a 512 by 512 map, two
// layers, in a 1920 by 1080 view: 48 pixel tiles (40 by 23 in view), the
// whole map at 2 pixels a tile, and building the map's tiles again after
// a change.
func BenchmarkTileMap(b *testing.B) {
	r := newRenderer(b)
	p, err := Register(r)
	if err != nil {
		b.Fatal(err)
	}
	defer p.Close()
	tex, err := r.UploadTexture(&gfx.TextureData{Label: "tileset", Width: 256, Height: 256, Format: gfx.FormatRGBA8Unorm,
		Mips: [][]byte{make([]byte, 256*256*4)}})
	if err != nil {
		b.Fatal(err)
	}
	m := bigMap(b)
	for _, c := range []struct {
		name  string
		scale float32
	}{{"view", 48}, {"whole", 2}} {
		b.Run(c.name, func(b *testing.B) {
			s := Scene{Camera: Camera{Scale: c.scale, OffsetX: -100 * c.scale, OffsetY: -100 * c.scale},
				TileMaps: []TileMap{{Map: m, Y: 512, Texture: tex, Size: image.Pt(256, 256)}}}
			if c.name == "whole" {
				s.Camera = Camera{Scale: c.scale}
			}
			p.Show(&s, nil)
			p.tileInstances(1920, 1080)
			b.ReportAllocs()
			for b.Loop() {
				p.Show(&s, nil)
				p.tileInstances(1920, 1080)
			}
			b.ReportMetric(float64(len(p.data)/tileStride), "tiles")
		})
	}
	b.Run("rebuild", func(b *testing.B) {
		s := Scene{Camera: Camera{Scale: 48}, TileMaps: []TileMap{{Map: m, Y: 512, Texture: tex, Size: image.Pt(256, 256)}}}
		p.Show(&s, nil)
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			m.Set(0, map2d.Point{X: i % 512, Y: i / 512 % 512}, map2d.Tile(i%256))
			m.Touch()
			p.Show(&s, nil)
		}
	})
}
