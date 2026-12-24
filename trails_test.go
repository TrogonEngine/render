package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// trailMap reads the map back: the height and how broken the ground is, by
// place in the packet's coordinates.
func trailMap(t testing.TB, r *Renderer) func(x, z float64) (height, broken float32) {
	t.Helper()
	m := &r.trails
	data := make([]byte, m.side*m.side*8)
	if err := r.dev.(gfx.BufferReader).ReadBuffer(r.shared.ltc, uint64(m.offset)*16, data); err != nil {
		t.Fatal(err)
	}
	words := wordsOf(data)
	cell, first, origin := m.cell(), m.first, m.origin
	return func(x, z float64) (float32, float32) {
		cx, cz := int64(math.Floor((x+origin[0])/cell)), int64(math.Floor((z+origin[2])/cell))
		if cx < first[0] || cz < first[1] || cx >= first[0]+int64(m.side) || cz >= first[1]+int64(m.side) {
			return 0, 0
		}
		n := int64(m.side - 1)
		i := 2 * ((cz&n)*int64(m.side) + cx&n)
		return math.Float32frombits(words[i]), float32(words[i+1]&0xffff) / 65535
	}
}

func trailStage(t *testing.T) (*stage, func(func(p *gfx.FramePacket))) {
	t.Helper()
	s := newStage(t, 64, 64, Config{TrailGrid: 512, DisableRayTracing: true})
	needsCompute(t, s.r)
	return s, func(fill func(p *gfx.FramePacket)) {
		t.Helper()
		s.p.TrailStamps = s.p.TrailStamps[:0]
		fill(s.p)
		s.draw()
	}
}

func TestTrailsPress(t *testing.T) {
	s, draw := trailStage(t)
	ball := gfx.TrailStamp{Serial: 1, From: mgl32.Vec3{-2, 0, 0}, To: mgl32.Vec3{2, 0, 0}, Half: mgl32.Vec2{.3}, Depth: .1, Rim: .03, Wall: 1}
	foot := gfx.TrailStamp{Serial: 2, Shape: gfx.TrailFoot, From: mgl32.Vec3{0, 0, 3}, To: mgl32.Vec3{0, 0, 3}, Heading: math.Pi / 2, Half: mgl32.Vec2{.06, .16}, Depth: .05}
	field := gfx.TrailField{Size: 12}
	draw(func(p *gfx.FramePacket) { p.Trails, p.TrailStamps = field, append(p.TrailStamps, ball, foot) })
	at := trailMap(t, s.r)
	for x := -1.8; x < 1.9; x += .1 {
		if h, b := at(x, 0); h > -.09 || h < -.11 || b < .99 {
			t.Fatalf("the furrow is %v deep and %v broken at %v", h, b, x)
		}
	}
	var rim float32
	for z := .2; z < .4; z += .02 {
		h, _ := at(0, z)
		rim = max(rim, h)
	}
	if rim < .015 || rim > .05 {
		t.Errorf("the rim is %v high", rim)
	}
	// Turned by a quarter, the foot lies along X.
	if h, _ := at(-.12, 3); h > -.03 {
		t.Errorf("the toes are %v deep", h)
	}
	if h, _ := at(0, 3.12); h < 0 {
		t.Errorf("the foot is as wide as long: %v", h)
	}
	if h, b := at(3, -3); h != 0 || b != 0 {
		t.Errorf("untouched ground is %v, %v", h, b)
	}

	// The same stamps again change nothing. The square moves with the
	// camera, and with the origin, and the tracks stay where they are.
	version := s.r.trails.version
	draw(func(p *gfx.FramePacket) { p.TrailStamps = append(p.TrailStamps, ball, foot) })
	if s.r.trails.version != version {
		t.Error("stamps were used twice")
	}
	field.Center, field.Origin = mgl32.Vec3{-94, 0, 0}, [3]float64{100, 0, 0}
	draw(func(p *gfx.FramePacket) { p.Trails = field })
	at = trailMap(t, s.r)
	if h, _ := at(-99, 0); h > -.09 {
		t.Errorf("after a move the furrow is %v deep", h)
	}
	if h, _ := at(-101, 0); h != 0 {
		t.Errorf("a track outside the square is still there: %v", h)
	}
	field.Center = mgl32.Vec3{-100, 0, 0}
	draw(func(p *gfx.FramePacket) { p.Trails = field })
	if h, _ := trailMap(t, s.r)(-101, 0); h != 0 {
		t.Errorf("a forgotten track came back: %v", h)
	}
	field.Reset++
	draw(func(p *gfx.FramePacket) { p.Trails = field })
	if h, b := trailMap(t, s.r)(-99, 0); h != 0 || b != 0 {
		t.Errorf("after a reset the ground is %v, %v", h, b)
	}
}

// Snow and wind fill a track at the same pace in every frame rate.
func TestTrailsFill(t *testing.T) {
	var got [2]float32
	for i, rate := range [2]float64{60, 7} {
		s, draw := trailStage(t)
		field := gfx.TrailField{Size: 12, Fill: .01, Level: .1}
		for k := 0; float64(k)/rate <= 3; k++ {
			draw(func(p *gfx.FramePacket) {
				field.Seconds = float64(k) / rate
				p.Trails = field
				p.TrailStamps = append(p.TrailStamps, gfx.TrailStamp{Serial: 1, Half: mgl32.Vec2{.3}, Depth: .1, Wall: 1})
			})
		}
		got[i], _ = trailMap(t, s.r)(0, 0)
		if i == 0 {
			field.Seconds = 100
			draw(func(p *gfx.FramePacket) { p.Trails = field })
			if h, b := trailMap(t, s.r)(0, 0); h != 0 || b != 0 {
				t.Errorf("in the end the ground is %v, %v", h, b)
			}
		}
	}
	if got[0] < -.065 || got[0] > -.035 || mgl32.Abs(got[0]-got[1]) > .004 {
		t.Errorf("after three seconds the track is %v and %v deep", got[0], got[1])
	}
}

// Tiles come once each, and hold every stamp that reaches them in order.
func TestTrailTiles(t *testing.T) {
	f := &trailField{side: 512, size: 12, depth: make([]float32, (512/trailBlock)*(512/trailBlock)), first: [2]int64{-256, -256}}
	var stamps []gfx.TrailStamp
	for i := range 50 {
		a := float32(i)
		stamps = append(stamps, gfx.TrailStamp{Serial: uint64(i + 1), From: mgl32.Vec3{a*.2 - 5, 0, 0}, To: mgl32.Vec3{a*.2 - 4.7, 0, a * .1}, Half: mgl32.Vec2{.2}, Depth: .1})
	}
	tiles, prints := f.bin(stamps)
	if len(prints) != 50 || tiles == 0 || tiles != len(f.order) {
		t.Fatalf("%d tiles and %d prints", tiles, len(prints))
	}
	seen := map[uint32]bool{}
	from := uint32(0)
	for i := range tiles {
		key, end := f.words[2*i], f.words[2*i+1]
		if seen[key] || end <= from {
			t.Fatalf("tile %x comes twice or is empty", key)
		}
		seen[key] = true
		list := f.words[2*tiles:][from:end]
		for k := 1; k < len(list); k++ {
			if list[k] <= list[k-1] {
				t.Fatalf("the stamps of a tile are out of order: %v", list)
			}
		}
		from = end
	}
	for _, s := range stamps {
		x, z := uint32((float64(s.To[0])+6)/f.cell()/trailTile), uint32((float64(s.To[2])+6)/f.cell()/trailTile)
		if x < 64 && z < 64 && !seen[z<<16|x] {
			t.Errorf("no tile for the stamp at %v", s.To)
		}
	}
	f.surround()
	if d := f.near(mgl32.Vec3{0, 0, 0}, .5); d != .1 {
		t.Errorf("near a track the depth is %v", d)
	}
	if d := f.near(mgl32.Vec3{-4, 0, -5}, .5); d != 0 {
		t.Errorf("far from any track the depth is %v", d)
	}
	if n, _ := f.bin(stamps); n != 0 {
		t.Error("old stamps were sorted again")
	}
}

func TestTrailRecorder(t *testing.T) {
	for _, rate := range []float64{30, 144} {
		rec := &TrailRecorder{}
		p := &gfx.FramePacket{}
		for k := range int(4 * rate) {
			at := float64(k) / rate
			// A foot that rests for half a second and moves on by a metre.
			n, f := math.Floor(at), at-math.Floor(at)
			rec.Move(&TrailSource{ID: 1, Shape: gfx.TrailFoot, At: mgl32.Vec3{0, 0, float32(n + max(0, 2*f-1))}, Half: mgl32.Vec2{.05, .15}, Depth: .1}, at)
			rec.Move(&TrailSource{ID: 2, Shape: gfx.TrailBox, At: mgl32.Vec3{5, 0, float32(at)}, Half: mgl32.Vec2{.1, .1}, Depth: .1, Up: at > 1 && at < 2}, at)
		}
		rec.Fill(p)
		p.Trails.Size = 10
		if err := checkTrails(p); err != nil {
			t.Fatal(err)
		}
		feet, end, gaps := 0, float32(0), 0
		for _, s := range p.TrailStamps {
			if s.Shape == gfx.TrailFoot {
				feet++
				continue
			}
			if s.From[2] != end {
				gaps++
			}
			end = s.To[2]
		}
		if feet != 4 || gaps != 1 || end < 3.9 {
			t.Errorf("at %v a second: %d footprints, and %d gaps in a track to %v", rate, feet, gaps, end)
		}
	}
}

func TestTrailsAreDrawn(t *testing.T) {
	draw := func(relief, field, stamps bool, level float32) []uint8 {
		s := newStage(t, 192, 128, Config{TrailGrid: 512, DisableRayTracing: true})
		needsCompute(t, s.r)
		ground := s.mesh(sheetMesh(8, 8, 8, 8))
		mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.6, .6, .6, 1}, Roughness: .9},
			Surface: &gfx.SurfaceGraph{Trail: &gfx.TrailSurface{Depth: .3, Relief: relief}}})
		if err != nil {
			t.Fatal(err)
		}
		s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.9, -.45, 0}, Color: mgl32.Vec3{2, 2, 2}, Shadows: true, ShadowDistance: 20}
		s.p.Instances = []gfx.Instance{{Mesh: ground, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4()}}
		s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 2.4, 2.4}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
		if field {
			s.p.Trails = gfx.TrailField{Size: 12}
		}
		if stamps {
			s.p.TrailStamps = []gfx.TrailStamp{{Serial: 1, Shape: gfx.TrailBox, From: mgl32.Vec3{0, level, -2}, To: mgl32.Vec3{0, level, 2}, Half: mgl32.Vec2{.3, .2}, Depth: .25, Rim: .04}}
		}
		return s.draw().Pix
	}
	differ := func(a, b []uint8) (n int) {
		for i := 0; i < len(a); i += 4 {
			if max(a[i], b[i])-min(a[i], b[i]) > 6 {
				n++
			}
		}
		return n
	}
	none := draw(true, false, false, 0)
	if n := differ(none, draw(true, true, false, 0)); n != 0 {
		t.Errorf("a field without tracks changes %d pixels", n)
	}
	flat, deep := draw(false, true, true, 0), draw(true, true, true, 0)
	if n := differ(none, flat); n < 300 {
		t.Errorf("a track changes %d pixels", n)
	}
	// The wall of the furrow throws a shadow on its floor.
	dark := func(img []uint8) (n int) {
		for i := 0; i < len(img); i += 4 {
			if img[i] < 60 {
				n++
			}
		}
		return n
	}
	if a, b := dark(flat), dark(deep); b < a+300 {
		t.Errorf("%d dark pixels with relief, %d without", b, a)
	}
	if n := differ(none, draw(true, true, true, 5)); n != 0 {
		t.Errorf("a track five metres above changes %d pixels", n)
	}
}

func TestTrailsRefuse(t *testing.T) {
	good := gfx.TrailStamp{Serial: 4, Half: mgl32.Vec2{.1, .1}, Depth: .1}
	for name, change := range map[string]func(f *gfx.TrailField, s *gfx.TrailStamp){
		"size":   func(f *gfx.TrailField, _ *gfx.TrailStamp) { f.Size = -1 },
		"nan":    func(f *gfx.TrailField, _ *gfx.TrailStamp) { f.Center[0] = float32(math.NaN()) },
		"serial": func(_ *gfx.TrailField, s *gfx.TrailStamp) { s.Serial = 0 },
		"depth":  func(_ *gfx.TrailField, s *gfx.TrailStamp) { s.Depth = 0 },
		"width":  func(_ *gfx.TrailField, s *gfx.TrailStamp) { s.Half[0] = float32(math.Inf(1)) },
		"shape":  func(_ *gfx.TrailField, s *gfx.TrailStamp) { s.Shape = 9 },
	} {
		p := &gfx.FramePacket{Trails: gfx.TrailField{Size: 10}, TrailStamps: []gfx.TrailStamp{good}}
		if err := checkTrails(p); err != nil {
			t.Fatal(err)
		}
		if change(&p.Trails, &p.TrailStamps[0]); checkTrails(p) == nil {
			t.Errorf("a wrong %s is accepted", name)
		}
	}
}
