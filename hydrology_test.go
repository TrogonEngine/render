package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestCatchmentRunoff(t *testing.T) {
	if err := new(Catchment).Step(.1, Forecast{}, nil, 0); err == nil {
		t.Fatal("accepted an uninitialized grid")
	}
	const n = 12
	grid := make([]WaterCell, n*n)
	for i := range grid {
		grid[i] = WaterCell{Bed: float32(n-i%n) * .04, Exposure: 1}
	}
	grid[0].Exposure = 0
	h, err := NewCatchment(mgl32.Vec2{}, .25, n, grid)
	if err != nil {
		t.Fatal(err)
	}
	storms := []Storm{{Radius: .45, Center: mgl32.Vec2{.25, 0}, Snow: 1}}
	if err = h.Step(1, Forecast{}, storms, 0); err != nil {
		t.Fatal(err)
	}
	if h.cells[0].Snow != 0 || h.cells[1].Snow < .00099 || h.cells[6].Snow != 0 {
		t.Fatal("snow footprint")
	}
	if err = h.Step(1, Forecast{Temperature: 60}, nil, 0); err != nil || h.cells[1].Snow > 0 || h.cells[1].Wetness <= 0 {
		t.Fatal("melt", err, h.cells[1])
	}
	if err = h.Pour(1, 5, .5); err != nil {
		t.Fatal(err)
	}
	saved := h.Snapshot()
	other, err := NewCatchment(h.Min, h.spacing, n, saved)
	if err != nil {
		t.Fatal(err)
	}
	var before, after float64
	for _, c := range saved {
		before += float64(c.Depth)
	}
	var peak, runoff float32
	for range 40 {
		for _, g := range []*Catchment{h, other} {
			if err = g.Step(.05, Forecast{}, nil, 0); err != nil {
				t.Fatal(err)
			}
		}
		for _, c := range h.cells {
			peak = max(peak, c.Foam)
		}
	}
	for i, c := range h.cells {
		if !finite(c.Depth, c.Foam, c.Wetness) || c.Depth < 0 || c.Foam > 1 {
			t.Fatal("unstable", i, c)
		}
		after += float64(c.Depth)
		if i%n > 4 {
			runoff += c.Depth
		}
	}
	if math.Abs(after-before) > 1e-5 || runoff < .1 || peak <= 0 || !slices.Equal(h.cells, other.cells) {
		t.Fatal(before, after, runoff, peak)
	}
	if err = h.Step(.1, Forecast{}, []Storm{{Radius: -1}}, 0); err == nil || !slices.Equal(h.cells, other.cells) {
		t.Fatal("invalid input changed state")
	}
}

func TestRefractedCaustics(t *testing.T) {
	const n = 17
	grid := make([]WaterCell, n*n)
	for i := range grid {
		grid[i].Depth = 1
	}
	h, _ := NewCatchment(mgl32.Vec2{}, .125, n, grid)
	sun := mgl32.Vec3{0, -1, 0}
	a := h.Caustics(nil, sun)
	if a[100] < .80 || a[100] > .84 || slices.Max(a) != slices.Min(a) {
		t.Fatal("flat field", a[100])
	}
	for i := range grid {
		dx, dz := i%n-8, i/n-8
		grid[i].Depth += .16 * float32(math.Exp(-float64(dx*dx+dz*dz)/5))
	}
	h, _ = NewCatchment(h.Min, .125, n, grid)
	b := h.Caustics(nil, sun)
	if b[8*n+8] < 1.4 || slices.Min(b) > .75 {
		t.Fatal("missing focus", b[8*n+8], slices.Min(b))
	}
	oblique := mgl32.Vec3{.4, -1, -.32}
	before := h.Caustics(nil, oblique)
	h.Min = mgl32.Vec2{250000, -250000}
	if !slices.Equal(before, h.Caustics(nil, oblique)) {
		t.Fatal("caustics moved on origin shift")
	}
	h.Min = mgl32.Vec2{}
	if slices.Max(h.Caustics(b, sun.Mul(-1))) != 0 {
		t.Fatal("nighttime focus")
	}
	f := OceanFrame{Water: h}
	if mgl32.Abs(f.Surface(1, 1)-1.16) > .001 {
		t.Fatal("ocean ignored flow")
	}
}

func TestStormPrecipitation(t *testing.T) {
	r := RainField{Min: mgl32.Vec3{-3, 0, -3}, Max: mgl32.Vec3{3, 5, 3}, Count: 3000}
	storms := []Storm{{Center: mgl32.Vec2{1, 0}, Radius: 1, Rain: 1}, {Center: mgl32.Vec2{-1, 0}, Radius: 1, Snow: 1}}
	var p gfx.FramePacket
	if err := r.AppendStorms(&p, nil, storms); err != nil {
		t.Fatal(err)
	}
	var drops, flakes int
	for _, b := range p.Billboards {
		x, z := b.Position[0], b.Position[2]
		if b.HalfSize[0] > .02 {
			flakes++
			x++
		} else {
			drops++
			x--
		}
		if x*x+z*z > 1.0001 {
			t.Fatal("outside storm", b)
		}
	}
	if min(drops, flakes) == 0 {
		t.Fatal("missing precipitation")
	}
}

func TestCatchmentOcean(t *testing.T) {
	s := newStage(t, 64, 64, Config{GroundGrid: 16, AntiAliasing: AAOff})
	o, err := s.r.NewOcean(OceanConfig{Grid: 64, Radius: 64, Workers: 3, Amplitude: .001})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	p := s.p
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.6, -.8, 0}, Color: mgl32.Vec3{1, 1, 1}}
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	grid := make([]WaterCell, 16*16)
	for i := range grid {
		grid[i] = WaterCell{Bed: -.75, Depth: 1}
	}
	field := func() *Catchment {
		t.Helper()
		h, err := NewCatchment(mgl32.Vec2{-3.75, -3.75}, .5, 16, grid)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.r.SetLocalWeather(h, nil, p.Sun.Direction); err != nil {
			t.Fatal(err)
		}
		return h
	}
	f := OceanFrame{Water: field()}
	if err := o.Append(p, f); err != nil {
		t.Fatal(err)
	}
	if y, ok := o.HeightAt(0, 0); !ok || mgl32.Abs(y-.25) > .005 {
		t.Fatal("mesh height", y, ok)
	}
	a := s.draw()
	// Keep the geometry and lighting fixed. Only the left half has foam.
	for i := range grid {
		if i%16 < 8 {
			grid[i].Foam = 1
		}
	}
	field()
	b := s.draw()
	var change int
	for y := 12; y < 52; y++ {
		for x := 8; x < 24; x++ {
			change += int(b.NRGBAAt(x, y).R) - int(a.NRGBAAt(x, y).R)
			if a.NRGBAAt(x+32, y) != b.NRGBAAt(x+32, y) {
				t.Fatal("foam leaked into clear water", x+32, y)
			}
		}
	}
	if change < 40*16*12 {
		t.Fatal("missing foam", change)
	}
}

func TestCatchmentProjector(t *testing.T) {
	// The ground allocation is larger than a projector map. Updating it
	// must preserve the last map and must not create a second one.
	const n = 65
	mask := new(Projector)
	for i := range mask.Pixels {
		if i%256 < 128 {
			mask.Pixels[i] = 255
		}
	}
	s := newStage(t, 64, 64, Config{GroundGrid: n, Projectors: []*Projector{mask}, AntiAliasing: AAOff})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 6, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.QuadMesh()), Transform: mgl32.Scale3D(12, 1, 12), Color: mgl32.Vec4{1, 1, 1, 1}}}
	p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{0, 4, 0}, Direction: mgl32.Vec3{0, -1, 0}, Intensity: 18, Range: 12, Color: mgl32.Vec3{1, 1, 1}, Inner: .65, Outer: .78}}
	unmasked := s.draw()
	p.Lights[0].Projector = 1
	projected := s.draw()
	h, err := NewCatchment(mgl32.Vec2{20, 20}, 1, n, make([]WaterCell, n*n))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.r.SetLocalWeather(h, nil, p.Sun.Direction); err != nil {
		t.Fatal(err)
	}
	if slices.Equal(projected.Pix, unmasked.Pix) || !slices.Equal(projected.Pix, s.draw().Pix) {
		t.Fatal("lost projected light")
	}
	p.Lights[0].Projector = 2
	if !slices.Equal(unmasked.Pix, s.draw().Pix) {
		t.Fatal("missing projector read ground columns")
	}
}

func TestCatchmentPixels(t *testing.T) {
	s := newStage(t, 96, 96, Config{GroundGrid: 16, AntiAliasing: AAOff})
	p := s.p
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Color: mgl32.Vec4{.04, .03, .02, 1}, Transform: mgl32.Translate3D(0, -.1, -4).Mul4(mgl32.Scale3D(4, .1, 4))}}
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, -4}, mgl32.Vec3{0, 0, -4}, mgl32.Vec3{0, 0, -1})
	a := s.draw()
	grid := make([]WaterCell, 256)
	for i := range grid {
		if i%16 < 8 {
			grid[i].Snow = .02
		}
	}
	h, _ := NewCatchment(mgl32.Vec2{-3.75, -7.75}, .5, 16, grid)
	if err := s.r.SetLocalWeather(h, nil, p.Sun.Direction); err != nil {
		t.Fatal(err)
	}
	b := s.draw()
	if int(b.NRGBAAt(30, 48).R) < int(a.NRGBAAt(30, 48).R)+45 || a.NRGBAAt(68, 48) != b.NRGBAAt(68, 48) {
		t.Fatal("snow coverage", a.NRGBAAt(30, 48), b.NRGBAAt(30, 48), b.NRGBAAt(68, 48))
	}
	if err := s.r.SetLocalWeather(nil, nil, p.Sun.Direction); err != nil || !slices.Equal(a.Pix, s.draw().Pix) {
		t.Fatal("stale surface", err)
	}

	// Only the light ray goes through the overhead bank. A moving
	// storm must move its shadow without changing the clear side.
	p.Environment.Clouds = gfx.CloudLayer{BaseHeight: 12, Thickness: 6, Scale: 3, Coverage: .01, Density: 1, ShadowStrength: 1}
	cloud := func(x float32) (uint8, uint8) {
		if err := s.r.SetLocalWeather(nil, []Storm{{Center: mgl32.Vec2{x, -4}, Radius: 1.6, Cover: 1}}, p.Sun.Direction); err != nil {
			t.Fatal(err)
		}
		img := s.draw()
		return img.NRGBAAt(26, 48).R, img.NRGBAAt(70, 48).R
	}
	darkL, litR := cloud(-1.25)
	litL, darkR := cloud(1.25)
	if int(litL)-int(darkL) < 15 || int(litR)-int(darkR) < 15 {
		t.Fatal("storm shadow did not move", darkL, litR, litL, darkR)
	}
}
