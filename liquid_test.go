package render

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func TestLiquidConfig(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	box := LiquidConfig{Min: mgl32.Vec3{-1, -1, -1}, Max: mgl32.Vec3{1, 1, 1}}
	if _, err := r.NewLiquid(box); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*LiquidConfig){
		"empty box":  func(c *LiquidConfig) { c.Max = c.Min },
		"huge box":   func(c *LiquidConfig) { c.Max = mgl32.Vec3{100, 100, 100} },
		"spacing":    func(c *LiquidConfig) { c.Spacing = float32(math.NaN()) },
		"particles":  func(c *LiquidConfig) { c.Particles = 1 << 20 },
		"viscosity":  func(c *LiquidConfig) { c.Viscosity = 2 },
		"look":       func(c *LiquidConfig) { c.Look.Scatter = -1 },
		"field size": func(c *LiquidConfig) { c.Field = &LiquidField{Cell: 1, Size: [3]int{2, 2, 2}} },
	} {
		c := box
		change(&c)
		if _, err := r.NewLiquid(c); err == nil || errors.Is(err, gfx.ErrUnsupported) {
			t.Error(name, err)
		}
	}
}

func TestLiquidField(t *testing.T) {
	f, err := NewLiquidGround(mgl32.Vec3{0, -1, 0}, mgl32.Vec3{2, 1, 1}, .5, func(x, z float32) float32 { return x })
	if err != nil || f.Size != [3]int{5, 5, 3} || f.validate() != nil {
		t.Fatal(f, err)
	}
	// Half a metre above a slope of 45 degrees.
	if d := f.Distance[2+5*(2+1)+5*0]; mgl32.Abs(d-(.5-1)/math.Sqrt2) > 1e-5 {
		t.Fatal(d)
	}
	if _, err := NewLiquidField(mgl32.Vec3{}, mgl32.Vec3{1, 1, 1}, 0, nil); err == nil {
		t.Fatal("a cell of nothing")
	}
}

// A source pours what its opening and speed say, whatever the ticks are.
func TestLiquidSourceRate(t *testing.T) {
	for _, dt := range []float32{1. / 30, 1. / 60, 1. / 144} {
		l := Liquid{cfg: LiquidConfig{Spacing: .05}}
		n := 0
		step := LiquidStep{Seconds: dt, Sources: []LiquidSource{{Velocity: mgl32.Vec3{0, -2, 0}, Radius: .2}}}
		for range int(2/dt + .5) {
			if err := l.pour(&step, 1<<20); err != nil {
				t.Fatal(err)
			}
			n += len(l.added) / 32
		}
		want := math.Pi * .2 * .2 * 4 / (.05 * .05 * .05)
		if math.Abs(float64(n)-want) > .06*want {
			t.Error(dt, n, want)
		}
	}
}

// liquidStage is a stage whose liquids can be read back.
func liquidStage(t *testing.T, cfg Config) *stage {
	s := volumeStage(t, cfg)
	dev := s.r.dev
	s.r.dev = readableStorage{dev}
	return s
}

func (s *stage) liquid(cfg LiquidConfig) *Liquid {
	s.t.Helper()
	l, err := s.r.NewLiquid(cfg)
	if err != nil {
		s.t.Fatal(err)
	}
	return l
}

func (s *stage) run(l *Liquid, first, then LiquidStep, ticks int) []mgl32.Vec4 {
	s.t.Helper()
	first.Seconds, then.Seconds = 1./60, 1./60
	for i := range ticks {
		step := &then
		if i == 0 {
			step = &first
		}
		if err := l.Step(*step); err != nil {
			s.t.Fatal(err)
		}
	}
	return l.particles(s.t)
}

// particles returns where the live particles are; w is the foam.
func (l *Liquid) particles(t testing.TB) (all []mgl32.Vec4) {
	t.Helper()
	if l.used == 0 {
		return nil
	}
	data := make([]byte, l.used*16)
	if err := l.r.dev.(readableStorage).Device.(gfx.BufferReader).ReadBuffer(l.place, 0, data); err != nil {
		t.Fatal(err)
	}
	return l.particlesIn(t, data)
}

func (l *Liquid) particlesIn(t testing.TB, data []byte) (all []mgl32.Vec4) {
	t.Helper()
	for i := 0; i < len(data); i += 16 {
		var v mgl32.Vec4
		for k := range v {
			v[k] = math.Float32frombits(binary.LittleEndian.Uint32(data[i+k*4:]))
		}
		if !finite(v[:]...) {
			t.Fatal("not a number", v)
		}
		if v[3] >= 0 {
			v[3] -= float32(math.Floor(float64(v[3])))
			all = append(all, v)
		}
	}
	return all
}

// top is the height below which 98 % of the particles are.
func top(all []mgl32.Vec4) float32 {
	h := make([]float32, len(all))
	for i, p := range all {
		h[i] = p[1]
	}
	slices.Sort(h)
	return h[len(h)*98/100]
}

// A block that falls becomes a pool as high as its volume says, level, and
// at rest, with every particle still there.
func TestVulkanLiquidPool(t *testing.T) {
	s := liquidStage(t, Config{})
	l := s.liquid(LiquidConfig{Min: mgl32.Vec3{-1, 0, -.5}, Max: mgl32.Vec3{1, 2, .5}})
	const deep = .5
	start := LiquidStep{Reset: true, Blocks: []LiquidBlock{{Min: mgl32.Vec3{-1, 0, -.5}, Max: mgl32.Vec3{0, 2 * deep, .5}}}}
	early := s.run(l, start, LiquidStep{}, 1)
	if want := 20 * 20 * 20; len(early) != want {
		t.Fatal("poured", len(early), want)
	}
	moving := s.run(l, LiquidStep{}, LiquidStep{}, 40)
	// It sloshes from side to side as long as waves of that length take in
	// water of that depth: 2 pi / sqrt(g k tanh(k h)), 1.98 s.
	var turns []int
	side := float32(-1)
	for i := range 48 {
		var x float32
		for _, p := range s.run(l, LiquidStep{}, LiquidStep{}, 10) {
			x += p[0]
		}
		if x*side < 0 {
			turns, side = append(turns, i*10), x
		}
	}
	if n := len(turns); n < 4 {
		t.Error("does not slosh", turns)
	} else if period := float64(turns[n-1]-turns[0]) / float64(n-1) * 2 / 60; math.Abs(period-1.98) > .2 {
		t.Error("period", period, turns)
	}
	still := s.run(l, LiquidStep{}, LiquidStep{}, 1000)
	if len(still) != len(early) {
		t.Fatal("lost some", len(still))
	}
	var foam, calm, drift float32
	for _, p := range moving {
		foam += p[3]
	}
	var left, right []mgl32.Vec4
	for _, p := range still {
		calm += p[3]
		if min(p[0]+1, 1-p[0], p[1], p[2]+.5, .5-p[2]) < .02 || p[1] > 1 {
			t.Fatal("outside", p)
		}
		if p[0] < -.5 {
			left = append(left, p)
		} else if p[0] > .5 {
			right = append(right, p)
		}
	}
	if h := top(still); !within(h, deep, .07) {
		t.Error("height", h)
	}
	if a, b := top(left), top(right); !within(a, b, .06) {
		t.Error("not level", a, b)
	}
	if foam < 20 || calm > .05*foam {
		t.Error("foam while it falls, and at rest", foam, calm)
	}
	// Particles change places in the buffer, so the test is on their mean.
	next := s.run(l, LiquidStep{}, LiquidStep{}, 1)
	for i := range next {
		drift += next[i][1] - still[i][1]
	}
	if drift = mgl32.Abs(drift) / float32(len(next)); drift > .001 {
		t.Error("still moving", drift)
	}
}

// Liquid stays out of solids, even those that move, and drains take it.
func TestVulkanLiquidSolids(t *testing.T) {
	s := liquidStage(t, Config{})
	ground, err := NewLiquidGround(mgl32.Vec3{-1, -.2, -1}, mgl32.Vec3{1, 1, 1}, .1, func(x, z float32) float32 { return .15 + .15*x })
	if err != nil {
		t.Fatal(err)
	}
	l := s.liquid(LiquidConfig{Min: mgl32.Vec3{-1, -.2, -1}, Max: mgl32.Vec3{1, 1.6, 1}, Particles: 20000, Field: ground})
	turned := mgl32.QuatRotate(.6, mgl32.Vec3{0, 1, 0})
	shapes := []LiquidShape{
		{Type: LiquidSphere, Center: mgl32.Vec3{-.5, .3, -.5}, Radius: .3},
		{Type: LiquidBox, Center: mgl32.Vec3{.4, .4, .4}, Half: mgl32.Vec3{.3, .3, .1}, Rotation: turned},
		{Type: LiquidCapsule, Center: mgl32.Vec3{-.6, .4, .6}, End: mgl32.Vec3{0, .6, .5}, Radius: .15},
	}
	block := []LiquidBlock{{Min: mgl32.Vec3{-1, .7, -1}, Max: mgl32.Vec3{1, 1.3, 1}}}
	all := s.run(l, LiquidStep{Reset: true, Blocks: block, Shapes: shapes}, LiquidStep{Shapes: shapes}, 150)
	if len(all) < 15000 {
		t.Fatal(len(all))
	}
	const skin = .015 // of the .025 it keeps
	for _, q := range all {
		p := q.Vec3()
		if d := p.Sub(shapes[0].Center).Len() - .3; d < skin {
			t.Fatal("in the sphere", p, d)
		}
		in := turned.Inverse().Rotate(p.Sub(shapes[1].Center))
		if mgl32.Abs(in[0]) < .3+skin && mgl32.Abs(in[1]) < .3+skin && mgl32.Abs(in[2]) < .1+skin {
			t.Fatal("in the box", in)
		}
		a := shapes[2].End.Sub(shapes[2].Center)
		k := min(1, max(0, p.Sub(shapes[2].Center).Dot(a)/a.Dot(a)))
		if d := p.Sub(shapes[2].Center.Add(a.Mul(k))).Len() - .15; d < skin {
			t.Fatal("in the capsule", p, d)
		}
		if p[1] < .15+.15*p[0]+skin {
			t.Fatal("under the ground", p)
		}
	}
	drain := []LiquidShape{{Type: LiquidBox, Center: mgl32.Vec3{-1, 0, 0}, Half: mgl32.Vec3{.3, 1, 1}, Drain: true}}
	if left := s.run(l, LiquidStep{Shapes: drain}, LiquidStep{Shapes: drain}, 400); len(left) > len(all)/20 {
		t.Fatal("does not drain", len(left), len(all))
	}
	// A plate that moves pushes the liquid ahead of it.
	l = s.liquid(LiquidConfig{Min: mgl32.Vec3{-1, 0, -.3}, Max: mgl32.Vec3{1, 1, .3}, Particles: 8000})
	s.run(l, LiquidStep{Reset: true, Blocks: []LiquidBlock{{Min: mgl32.Vec3{-1, 0, -.3}, Max: mgl32.Vec3{1, .2, .3}}}}, LiquidStep{}, 60)
	for i := range 60 {
		x := -1 + float32(i)/60
		all = s.run(l, LiquidStep{Shapes: []LiquidShape{{Type: LiquidBox, Center: mgl32.Vec3{x - .2, .5, 0}, Half: mgl32.Vec3{.2, .5, .3}, Velocity: mgl32.Vec3{1, 0, 0}}}}, LiquidStep{}, 1)
	}
	for _, p := range all {
		if p[0] < -.02 {
			t.Fatal("behind the plate", p)
		}
	}
}

// Light through a tank follows Beer's law over its depth, and the surface
// sorts with what is before and behind it, with every kind of antialiasing.
func TestVulkanLiquidDrawn(t *testing.T) {
	for _, aa := range []AntiAliasing{AAOff, AAMSAA4x, AATemporal} {
		s := liquidStage(t, Config{AntiAliasing: aa})
		s.p.Environment.Intensity = .00001
		cube := s.mesh(testscene.CubeMesh())
		white := s.unlit(mgl32.Vec4{1, 1, 1, 1})
		put := func(m gfx.MaterialID, z, half float32) gfx.Instance {
			return gfx.Instance{Mesh: cube, Material: m, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, z).Mul4(mgl32.Scale3D(half, half, .05))}
		}
		pane, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "pane", Features: []string{"UNLIT"}, Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, .5}, Roughness: 1}})
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances = []gfx.Instance{put(white, -12, 30)}
		l := s.liquid(LiquidConfig{Min: mgl32.Vec3{-1, -1, -6}, Max: mgl32.Vec3{1, 1, -5}, Particles: 40000,
			Look: gfx.Liquid{Absorption: mgl32.Vec3{2, .5, .01}}})
		look := func() mgl32.Vec3 {
			s.p.Liquids = s.p.Liquids[:0]
			l.Append(s.p)
			return around(s.settle(12), 32*64+32, 64, 2)
		}
		if got := look(); len(s.p.Liquids) != 0 || !within(got[0], 1, .01) {
			t.Fatal("an empty liquid", got)
		}
		s.run(l, LiquidStep{Reset: true, Blocks: []LiquidBlock{{Min: mgl32.Vec3{-1, -1, -6}, Max: mgl32.Vec3{1, 1, -5}}}}, LiquidStep{}, 60)
		got := look()
		for c, a := range []float64{2, .5, .01} {
			if want := float32(.98 * math.Exp(-a)); !within(got[c], want, .06) {
				t.Error(aa, "channel", c, got[c], want)
			}
		}
		if s.r.stats.Liquids.Drawn != 1 || s.r.stats.Liquids.Bytes != l.size {
			t.Error(s.r.stats.Liquids)
		}
		wall := s.p.Instances[0]
		s.p.Instances = []gfx.Instance{wall, put(pane, -4, 1)}
		if front := look(); !within(front[0], .5+.5*got[0], .03) || !within(front[1], .5*got[1], .03) {
			t.Error(aa, "a pane in front", front, got)
		}
		s.p.Instances[1] = put(pane, -8, 1)
		if back := look(); !within(back[0], got[0], .03) || !within(back[1], got[1], .03) {
			t.Error(aa, "a pane behind shows in front", back, got)
		}
		s.p.Instances[1] = put(white, -4, 1)
		if hid := look(); !within(hid[0], 1, .01) {
			t.Error(aa, "seen through a solid", hid)
		}
		if err := l.Close(); err != nil || s.r.liquids.bytes != 0 {
			t.Fatal("leak", err, s.r.liquids.bytes)
		}
		if err := l.Step(LiquidStep{Seconds: .01}); !errors.Is(err, gfx.ErrClosed) {
			t.Fatal(err)
		}
	}
}

func TestVulkanLiquidInMirror(t *testing.T) {
	s := liquidStage(t, Config{AntiAliasing: AAOff})
	s.p.Environment.Intensity = .00001
	white := s.unlit(mgl32.Vec4{1, 1, 1, 1})
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: white, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(0, 0, 9).Mul4(mgl32.Scale3D(30, 30, .1))}}
	s.p.Portals = []gfx.Portal{{Transform: mgl32.Translate3D(0, 0, -3), Size: mgl32.Vec2{4, 4}}}
	clear := s.settle(3)[32*64+32]
	l := s.liquid(LiquidConfig{Min: mgl32.Vec3{-1, -1, 2}, Max: mgl32.Vec3{1, 1, 3}, Particles: 40000, Look: gfx.Liquid{Absorption: mgl32.Vec3{3, .01, .01}}})
	s.run(l, LiquidStep{Reset: true, Blocks: []LiquidBlock{{Min: mgl32.Vec3{-1, -1, 2}, Max: mgl32.Vec3{1, 1, 3}}}}, LiquidStep{}, 30)
	l.Append(s.p)
	if got := s.settle(3)[32*64+32]; clear[0] < .8 || got[0] > .3 || got[1] < .7 {
		t.Fatal(clear, got)
	}
}

func TestVulkanLiquidBudget(t *testing.T) {
	s := liquidStage(t, Config{VolumeMemory: 24 << 20})
	cfg := LiquidConfig{Min: mgl32.Vec3{-1, -1, -6}, Max: mgl32.Vec3{1, 1, -5}}
	var made []*Liquid
	for {
		l, err := s.r.NewLiquid(cfg)
		if err != nil {
			break
		}
		s.run(l, LiquidStep{Reset: true, Blocks: []LiquidBlock{{Min: mgl32.Vec3{0, 0, -6}, Max: mgl32.Vec3{.2, .2, -5}}}}, LiquidStep{}, 1)
		l.Append(s.p)
		made = append(made, l)
	}
	if len(made) != 6 || s.r.liquids.bytes > 24<<20 {
		t.Fatal(len(made), s.r.liquids.bytes)
	}
	s.settle(1)
	if q := s.r.stats.Liquids; q.Drawn != gfx.MaxLiquids || q.Overflow != 2 {
		t.Fatal(q)
	}
	// More than it holds: the rest is lost, and nothing else happens.
	if all := s.run(made[0], LiquidStep{Blocks: []LiquidBlock{{Min: cfg.Min, Max: cfg.Max}, {Min: cfg.Min, Max: cfg.Max}}}, LiquidStep{}, 3); len(all) != 32768 {
		t.Fatal(len(all))
	}
}
